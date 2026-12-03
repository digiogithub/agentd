package daemon_test

import (
	"crypto/ecdsa"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/hub"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayserver"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

// TestTeamWithRealHub runs the real agentd-hub (internal/hub) behind an
// in-process relay: bootstrap join link -> pending -> genesis proposed by the
// member's app (test device key) -> online admin, then a device_add.
func TestTeamWithRealHub(t *testing.T) {
	ts := httptest.NewServer(relayserver.New(relayserver.Config{Open: true, ConnectPerMinute: 10000}).Handler())
	t.Cleanup(ts.Close)
	hubDir := filepath.Join(t.TempDir(), "hub")
	ini, err := hub.Init(hub.InitOptions{Dir: hubDir, Team: "acme", RelayURL: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	hs, err := hub.Open(hub.Config{Dir: hubDir, MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := hs.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hs.Close() })
	deadline := time.Now().Add(5 * time.Second)
	for hs.LinkState() != "online" {
		if time.Now().After(deadline) {
			t.Fatal("hub never online")
		}
		time.Sleep(10 * time.Millisecond)
	}

	e := startTeamDaemon(t, nil)
	c := e.dial(t)
	res, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: ini.Invite.String(), User: "ana", Display: "Ana"})
	if err != nil || res.State != proto.TeamPending {
		t.Fatalf("join %+v %v", res, err)
	}
	waitTeam(t, c, "pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending && s.RosterVersion == 0 })

	// The daemon's relay X25519 key is what the genesis lists as ana's host.
	rd, _ := config.RelayDir()
	kb, err := os.ReadFile(filepath.Join(rd, "host_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	var hk relaywire.HostKey
	if err := json.Unmarshal(kb, &hk); err != nil {
		t.Fatal(err)
	}
	admin := testDeviceKey(t, "ana-desktop")
	body := team.RosterBody{Team: "acme", Version: 1, Name: "Acme", Members: []team.Member{{User: "ana", Display: "Ana",
		Role: team.RoleAdmin, Hosts: []team.Host{{Key: team.EncodeB64(hk.DH.Public), Label: "box"}},
		Devices: []team.Device{deviceEntry(t, admin, "ana-desktop", true)}}}}
	raw, _ := json.Marshal(body)
	st := team.RosterStatement{Team: "acme", Version: 1, Prev: team.GenesisPrev, Body: team.HashHex(raw), IssuedAt: team.FormatTime(time.Now())}
	sig, err := team.SignStatement(admin, st)
	if err != nil {
		t.Fatal(err)
	}
	g := team.RosterUpdate{Statement: team.SignedRoster{RosterStatement: st, Signature: sig}, Body: team.EncodeB64(raw)}
	pr, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g), Body: g.Body})
	if err != nil || pr.Version != 1 {
		t.Fatalf("propose genesis %+v %v", pr, err)
	}
	s := waitTeam(t, c, "online admin", func(s proto.TeamStatus) bool {
		return s.State == proto.TeamOnline && s.RosterVersion == 1 && s.Role == team.RoleAdmin
	})
	if s.Members != 1 || s.User != "ana" {
		t.Fatalf("status %+v", s)
	}
	if lk, _ := config.LoadTeamLink("acme"); lk.Genesis != hashOf(t, g) {
		t.Fatalf("genesis not recorded: %+v", lk)
	}

	phone := deviceEntry(t, testDeviceKey(t, "ana-phone"), "Pixel", false)
	da, err := c.TeamDeviceAdd(proto.TeamDeviceAddArgs{Pub: phone.Pub, Name: "Pixel", HW: true, Level: team.LevelTEE})
	if err != nil || da.KID != phone.KID || da.State != "pending" {
		t.Fatalf("device_add %+v %v", da, err)
	}
	pend, err := c.TeamPending("")
	if err != nil || len(pend.Devices) != 1 || pend.Devices[0].KID != phone.KID || pend.Devices[0].User != "ana" {
		t.Fatalf("pending %+v %v", pend, err)
	}
	inv, err := c.TeamInvite(proto.TeamInviteArgs{Role: "member", TTL: "5m"})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := team.ParseInvite(inv.Link); err != nil || p.Genesis != hashOf(t, g) {
		t.Fatalf("invite %+v %v", inv, err)
	}
}

// startRealHub runs a relay and the real hub for team acme; it returns the hub
// bootstrap invite link.
func startRealHub(t *testing.T) string {
	t.Helper()
	ts := httptest.NewServer(relayserver.New(relayserver.Config{Open: true, ConnectPerMinute: 10000}).Handler())
	t.Cleanup(ts.Close)
	hubDir := filepath.Join(t.TempDir(), "hub")
	ini, err := hub.Init(hub.InitOptions{Dir: hubDir, Team: "acme", RelayURL: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	hs, err := hub.Open(hub.Config{Dir: hubDir, MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := hs.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hs.Close() })
	testutil.WaitFor(t, 5*time.Second, func() bool { return hs.LinkState() == "online" }, "hub online", nil)
	return ini.Invite.String()
}

// startChannelDaemon starts a daemon whose team and relay state live in its
// own state dir (two daemons share the test process environment), with a
// fast delivery loop.
func startChannelDaemon(t *testing.T) *env {
	t.Helper()
	return startServer(t, config.Default(), func(s *daemon.Server) {
		s.TeamMinBackoff, s.TeamMaxBackoff = 20*time.Millisecond, 100*time.Millisecond
		s.TeamRoot, _ = config.TeamRootDir()
		s.RelayDir, _ = config.RelayDir()
		if os.Getenv("AGENTD_TEST_TEAMLOG") != "" {
			s.Log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
		}
		l := s.NewDeliveryLoop(nil)
		l.Interval = 50 * time.Millisecond
		s.Delivery = l
	})
}

func hostKeyOf(t *testing.T, e *env) string {
	t.Helper()
	kb, err := os.ReadFile(filepath.Join(e.srv.RelayDir, "host_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	var hk relaywire.HostKey
	if err := json.Unmarshal(kb, &hk); err != nil {
		t.Fatal(err)
	}
	return team.EncodeB64(hk.DH.Public)
}

func signRoster(t *testing.T, admin *ecdsa.PrivateKey, body team.RosterBody, prev string) team.RosterUpdate {
	t.Helper()
	raw, _ := json.Marshal(body)
	st := team.RosterStatement{Team: body.Team, Version: body.Version, Prev: prev, Body: team.HashHex(raw), IssuedAt: team.FormatTime(time.Now())}
	sig, err := team.SignStatement(admin, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.RosterUpdate{Statement: team.SignedRoster{RosterStatement: st, Signature: sig}, Body: team.EncodeB64(raw)}
}

func catSession(t *testing.T, c *client.Client, name string) {
	t.Helper()
	if _, err := c.Run(proto.RunArgs{Name: name, Cmd: []string{"sh", "-c", "echo ready; exec cat"}, Cwd: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
}

func waitInbox(t *testing.T, c *client.Client, as, want string) proto.Message {
	t.Helper()
	var got proto.Message
	testutil.WaitFor(t, 10*time.Second, func() bool {
		ms, err := c.Inbox(as, true)
		if err != nil {
			return false
		}
		for _, m := range ms {
			if strings.Contains(m.Body, want) {
				got = m
				return true
			}
		}
		return false
	}, as+" inbox should hold "+want, nil)
	return got
}

// TestTeamChannelsTwoDaemons: two daemons (users ana and beto) linked to the
// real hub exchange channel messages between joined cat sessions.
func TestTeamChannelsTwoDaemons(t *testing.T) {
	bootstrap := startRealHub(t)
	a := startChannelDaemon(t)
	ca := a.dial(t)
	if _, err := ca.TeamJoinLink(proto.TeamJoinLinkArgs{Link: bootstrap, User: "ana", Display: "Ana"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "ana pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	keyA := hostKeyOf(t, a)
	admin := testDeviceKey(t, "ana-desktop")
	ana := team.Member{User: "ana", Display: "Ana", Role: team.RoleAdmin, Hosts: []team.Host{{Key: keyA, Label: "box-a"}},
		Devices: []team.Device{deviceEntry(t, admin, "ana-desktop", true)}}
	body := team.RosterBody{Team: "acme", Version: 1, Name: "Acme", Members: []team.Member{ana},
		Channels: []team.Channel{{Name: "backend"}, {Name: "ice", Frozen: true}}}
	g := signRoster(t, admin, body, team.GenesisPrev)
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g), Body: g.Body}); err != nil {
		t.Fatal(err)
	}
	sa := waitTeam(t, ca, "ana online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 1 })
	if sa.HostKey != keyA || sa.HostLabel == "" {
		t.Fatalf("team_status host_key/host_label: %+v (want key %s)", sa, keyA)
	}
	inv, err := ca.TeamInvite(proto.TeamInviteArgs{Role: "member", TTL: "5m"})
	if err != nil {
		t.Fatal(err)
	}

	b := startChannelDaemon(t)
	cb := b.dial(t)
	if _, err := cb.TeamJoinLink(proto.TeamJoinLinkArgs{Link: inv.Link, User: "beto", Display: "Beto"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, cb, "beto pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	body.Version = 2
	body.Members = append(body.Members, team.Member{User: "beto", Display: "Beto", Role: team.RoleMember,
		Hosts: []team.Host{{Key: hostKeyOf(t, b), Label: "box-b"}}, Areas: []string{"db"}})
	g2 := signRoster(t, admin, body, hashOf(t, g))
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g2), Body: g2.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, cb, "beto online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })
	waitTeam(t, ca, "ana at v2", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })

	for _, n := range []string{"api", "lone", "rev", "icy"} {
		catSession(t, ca, n)
	}
	for _, n := range []string{"db", "quiet"} {
		catSession(t, cb, n)
	}
	join := func(c *client.Client, name, delivery, outbound string) {
		t.Helper()
		r, err := c.TeamJoin(proto.TeamJoinArgs{Name: name, TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"#backend"},
			Caps: []string{"post", "direct"}, Delivery: delivery, Outbound: outbound}})
		if err != nil || r.Team != "acme" || len(r.Channels) != 1 || r.Channels[0] != "backend" {
			t.Fatalf("join %s: %+v %v", name, r, err)
		}
	}
	join(ca, "api", "all", "")
	join(ca, "rev", "mentions", "review")
	join(cb, "db", "all", "")
	join(cb, "quiet", "mentions", "")
	if si := findSession(t, cb, "db"); si.Team == nil || si.Team.Team != "acme" || si.Team.Channels[0] != "backend" {
		t.Fatalf("SessionInfo.team %+v", si.Team)
	}
	// The join briefing reaches the session's own mailbox.
	waitInbox(t, cb, "db", "Team briefing: your owner @beto")

	// A -> B on the channel: db gets the team notice injected.
	api := dialAsSrv(t, a.sock, a.srv, "api")
	sent, err := api.Send(proto.SendArgs{To: "team:acme/#backend", Body: "hello from api"})
	if err != nil || sent.TeamState != "pending" {
		t.Fatalf("team send %+v %v", sent, err)
	}
	waitDump(t, cb, "db", "[agentd team #")
	waitDump(t, cb, "db", "hello from api")
	in := waitInbox(t, cb, "db", "hello from api")
	if in.Origin != "team:acme/ana/api" || in.Channel != "backend" {
		t.Fatalf("inbound %+v", in)
	}
	// Mentions mode: stored as delivered, never typed in.
	q := waitInbox(t, cb, "quiet", "hello from api")
	if q.State != "delivered" {
		t.Fatalf("quiet copy state %q", q.State)
	}
	if d, _ := cb.Dump(proto.DumpArgs{Name: "quiet"}); strings.Contains(d, "hello from api") {
		t.Fatalf("mentions mode injected: %q", d)
	}

	// The reply goes back through B's outbox to api.
	db := dialAsSrv(t, b.sock, b.srv, "db")
	if _, err := db.Reply(in.ID, "pong from db"); err != nil {
		t.Fatal(err)
	}
	waitDump(t, ca, "api", "pong from db")
	back := waitInbox(t, ca, "api", "pong from db")
	if back.Origin != "team:acme/beto/db" || back.ReplyTo == nil || *back.ReplyTo != sent.ID {
		t.Fatalf("reply %+v (want reply_to %d)", back, sent.ID)
	}

	// A session that never joined is refused.
	lone := dialAsSrv(t, a.sock, a.srv, "lone")
	if _, err := lone.Send(proto.SendArgs{To: "team:acme/#backend", Body: "x"}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("non-joined send: %v", err)
	}
	// The secret filter blocks a token-looking body.
	if _, err := api.Send(proto.SendArgs{To: "team:acme/#backend", Body: "key ghp_" + strings.Repeat("a1B2", 9)}); client.ErrorCode(err) != proto.CodeForbidden ||
		!strings.Contains(err.Error(), "secret") {
		t.Fatalf("secret send: %v", err)
	}

	// Outbound review holds the message until the owner approves it.
	rev := dialAsSrv(t, a.sock, a.srv, "rev")
	held, err := rev.Send(proto.SendArgs{To: "team:acme/#backend", Body: "held message"})
	if err != nil || held.TeamState != "review" {
		t.Fatalf("review send %+v %v", held, err)
	}
	ob, err := ca.TeamOutbox("acme")
	if err != nil || len(ob.Items) != 1 || ob.Items[0].ID != held.ID || ob.Items[0].Name != "rev" || ob.Items[0].Team != "acme" {
		t.Fatalf("outbox %+v %v", ob, err)
	}
	time.Sleep(500 * time.Millisecond)
	if ms, _ := cb.Inbox("db", true); containsBody(ms, "held message") {
		t.Fatal("held message delivered before approval")
	}
	if r, err := ca.TeamOutboxReview(held.ID, proto.TeamReviewApprove); err != nil || r.TeamState != "pending" {
		t.Fatalf("approve %+v %v", r, err)
	}
	waitDump(t, cb, "db", "held message")
	if _, err := ca.TeamOutboxReview(held.ID, proto.TeamReviewDrop); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("drop after approve: %v", err)
	}

	// Admin freeze: a frozen channel can be joined (read-only) but the hub
	// refuses posts (forbidden); the sender is told and team_roster shows it.
	if _, err := ca.TeamJoin(proto.TeamJoinArgs{Name: "icy", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"#ice"},
		Caps: []string{"post"}}}); err != nil {
		t.Fatalf("join frozen channel: %v", err)
	}
	icy := dialAsSrv(t, a.sock, a.srv, "icy")
	if r, err := icy.TeamRoster(""); err != nil || len(r.FrozenChannels) != 1 || r.FrozenChannels[0] != "ice" {
		t.Fatalf("team_roster frozen %+v %v", r, err)
	}
	if _, err := icy.Send(proto.SendArgs{To: "team:acme/#ice", Body: "into the ice"}); err != nil {
		t.Fatalf("send to frozen: %v", err)
	}
	waitInbox(t, ca, "icy", "frozen")
	if ms, _ := cb.Inbox("db", true); containsBody(ms, "into the ice") {
		t.Fatal("a frozen channel delivered a post")
	}

	// Pause drops the tunnel; the outbox keeps queuing and resume flushes it.
	if _, err := ca.TeamPause("acme"); err != nil {
		t.Fatal(err)
	}
	if r, err := api.Send(proto.SendArgs{To: "team:acme/#backend", Body: "sent while paused"}); err != nil || r.TeamState != "pending" {
		t.Fatalf("send while paused %+v %v", r, err)
	}
	time.Sleep(600 * time.Millisecond)
	if ms, _ := cb.Inbox("db", true); containsBody(ms, "sent while paused") {
		t.Fatal("paused daemon delivered")
	}
	if _, err := ca.TeamResume("acme"); err != nil {
		t.Fatal(err)
	}
	waitDump(t, cb, "db", "sent while paused")

	// Leaving stops delivery: the session is no longer joined.
	if r, err := cb.TeamLeave(proto.TeamLeaveArgs{Name: "quiet"}); err != nil || len(r.Channels) != 0 {
		t.Fatalf("leave %+v %v", r, err)
	}
	if si := findSession(t, cb, "quiet"); si.Team != nil {
		t.Fatalf("team after leave %+v", si.Team)
	}
}

func containsBody(ms []proto.Message, want string) bool {
	for _, m := range ms {
		if strings.Contains(m.Body, want) {
			return true
		}
	}
	return false
}
