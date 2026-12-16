package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

// twoTeam links ana (admin, daemon a) and beto (member, daemon b) to one real
// hub (channels backend and ops, ops: ana only).
func twoTeam(t *testing.T) (a, b *env, ca, cb *client.Client) {
	t.Helper()
	bootstrap := startRealHub(t)
	a = startChannelDaemon(t)
	ca = a.dial(t)
	if _, err := ca.TeamJoinLink(proto.TeamJoinLinkArgs{Link: bootstrap, User: "ana", Display: "Ana"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "ana pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	admin := testDeviceKey(t, "ana-desktop")
	ana := team.Member{User: "ana", Display: "Ana", Role: team.RoleAdmin, Hosts: []team.Host{{Key: hostKeyOf(t, a), Label: "box-a"}},
		Devices: []team.Device{deviceEntry(t, admin, "ana-desktop", true)}}
	body := team.RosterBody{Team: "acme", Version: 1, Name: "Acme", Members: []team.Member{ana},
		Channels: []team.Channel{{Name: "backend"}, {Name: "ops", Members: []string{"ana"}}}}
	g := signRoster(t, admin, body, team.GenesisPrev)
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g), Body: g.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "ana online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 1 })
	inv, err := ca.TeamInvite(proto.TeamInviteArgs{Role: "member", TTL: "5m"})
	if err != nil {
		t.Fatal(err)
	}
	b = startChannelDaemon(t)
	cb = b.dial(t)
	if _, err := cb.TeamJoinLink(proto.TeamJoinLinkArgs{Link: inv.Link, User: "beto", Display: "Beto"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, cb, "beto pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	body.Version = 2
	body.Members = append(body.Members, team.Member{User: "beto", Display: "Beto", Role: team.RoleMember,
		Hosts: []team.Host{{Key: hostKeyOf(t, b), Label: "box-b"}}})
	g2 := signRoster(t, admin, body, hashOf(t, g))
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g2), Body: g2.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, cb, "beto online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })
	waitTeam(t, ca, "ana v2", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })
	return a, b, ca, cb
}

func teamMessages(t *testing.T, c *client.Client, want int) []proto.BoardTeamMessage {
	t.Helper()
	var got []proto.BoardTeamMessage
	testutil.WaitFor(t, 10*time.Second, func() bool {
		b, err := c.Board("")
		got = b.TeamMessages
		return err == nil && len(got) == want
	}, "board team_messages", nil)
	return got
}

// TestTeamMessageAssign: a message to @beto notifies, shows up in the board
// and is assigned to a session that was not in the team; the session answers
// and the answer reaches the poster mapped to its own message.
func TestTeamMessageAssign(t *testing.T) {
	a, b, ca, cb := twoTeam(t)
	catSession(t, ca, "api")
	catSession(t, cb, "w")
	catSession(t, cb, "w2")
	catSession(t, cb, "db")
	if _, err := ca.TeamJoin(proto.TeamJoinArgs{Name: "api", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"}, Caps: []string{"post", "direct"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := cb.TeamJoin(proto.TeamJoinArgs{Name: "db", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"}, Caps: []string{"post", "direct"}}}); err != nil {
		t.Fatal(err)
	}
	sent, err := dialAsSrv(t, a.sock, a.srv, "api").Send(proto.SendArgs{To: "team:acme/@beto", Subject: "Need help", Body: "please look at the failing build"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := teamMessages(t, cb, 1)
	m := msgs[0]
	if m.Team != "acme" || m.From != "team:acme/ana/api" || m.FromUser != "ana" || m.FromSession != "api" ||
		m.Subject != "Need help" || !strings.Contains(m.Body, "failing build") || m.CreatedAt.IsZero() {
		t.Fatalf("team message %+v", m)
	}
	// Ana's own board has none (the message is beto's).
	if ab, _ := ca.Board(""); len(ab.TeamMessages) != 0 {
		t.Fatalf("ana's board %+v", ab.TeamMessages)
	}
	d1, _ := cb.Board("")
	if d1.Digest == "" {
		t.Fatal("no digest")
	}

	// Permissions: a session is forbidden; a plain-op error for bad input.
	sdb := dialAsSrv(t, b.sock, b.srv, "db")
	if _, err := sdb.TeamMessageAssign(m.ID, "w", []string{"backend"}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("session assign: %v", err)
	}
	if _, err := sdb.TeamMessageDismiss(m.ID); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("session dismiss: %v", err)
	}
	if _, err := cb.TeamMessageAssign(m.ID, "w", nil); client.ErrorCode(err) != proto.CodeInvalid || !strings.Contains(err.Error(), "channels required") {
		t.Fatalf("no channels: %v", err)
	}
	if _, err := cb.TeamMessageAssign(m.ID, "ghost", []string{"backend"}); client.ErrorCode(err) != proto.CodeNotFound {
		t.Fatalf("no session: %v", err)
	}
	if _, err := cb.TeamMessageAssign(99999, "w", []string{"backend"}); client.ErrorCode(err) != proto.CodeNotFound {
		t.Fatalf("no message: %v", err)
	}
	if _, err := cb.TeamMessageAssign(m.ID, "w", []string{"ops"}); err == nil { // beto may not join #ops
		t.Fatal("joined a channel the member may not read")
	}
	if j := joined(t, cb, "w"); j {
		t.Fatal("a failed assignment joined the session")
	}

	// Assign to a session that is not joined: it joins with direct.
	res, err := cb.TeamMessageAssign(m.ID, "w", []string{"#backend"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ID != m.ID || res.Session != "w" || !res.Joined || len(res.Channels) != 1 || res.Channels[0] != "backend" {
		t.Fatalf("assign result %+v", res)
	}
	ls, _ := cb.Ls()
	for _, s := range ls {
		if s.Name == "w" && (s.Team == nil || !contains(s.Team.Caps, "direct")) {
			t.Fatalf("w team info %+v", s.Team)
		}
	}
	if left := teamMessages(t, cb, 0); len(left) != 0 {
		t.Fatalf("still on the board: %+v", left)
	}
	// The message is now in w's mailbox, typed in by the delivery loop.
	var got proto.Message
	testutil.WaitFor(t, 10*time.Second, func() bool {
		ms, err := cb.Inbox("w", true)
		if err != nil || len(ms) == 0 {
			return false
		}
		for _, x := range ms {
			if x.ID == m.ID {
				got = x
			}
		}
		return got.State == "delivered"
	}, "w holds the message, delivered", nil)
	if got.Recipient != "w" || got.Origin != "team:acme/ana/api" {
		t.Fatalf("assigned message %+v", got)
	}
	testutil.WaitFor(t, 10*time.Second, func() bool {
		txt, err := cb.Dump(proto.DumpArgs{Name: "w"})
		return err == nil && strings.Contains(txt, "agentd team #")
	}, "team notice typed into w", nil)
	// Assigning twice is a conflict.
	if _, err := cb.TeamMessageAssign(m.ID, "w2", []string{"backend"}); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("second assign: %v", err)
	}

	// w answers: the reply goes through the outbox to ana's api, mapped to its message.
	sw := dialAsSrv(t, b.sock, b.srv, "w")
	if _, err := sw.Reply(m.ID, "build fixed, it was a stale cache"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	r := waitInbox(t, ca, "api", "stale cache")
	if r.ReplyTo == nil || *r.ReplyTo != sent.ID || r.Origin != "team:acme/beto/w" {
		t.Fatalf("reply at the origin %+v (sent #%d)", r, sent.ID)
	}

	// Dismiss: a second message is read without assigning it.
	if _, err := dialAsSrv(t, a.sock, a.srv, "api").Send(proto.SendArgs{To: "team:acme/@beto", Body: "never mind, ignore"}); err != nil {
		t.Fatal(err)
	}
	m2 := teamMessages(t, cb, 1)[0]
	if _, err := cb.TeamMessageDismiss(m2.ID); err != nil {
		t.Fatal(err)
	}
	teamMessages(t, cb, 0)
	if _, err := cb.TeamMessageDismiss(m2.ID); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("dismiss twice: %v", err)
	}
	if _, err := cb.TeamMessageAssign(m2.ID, "w2", []string{"backend"}); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("assign a dismissed message: %v", err)
	}

	// A session already joined with cap post only gets direct added; channels kept.
	if _, err := cb.TeamJoin(proto.TeamJoinArgs{Name: "w2", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"}, Caps: []string{"post"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := dialAsSrv(t, a.sock, a.srv, "api").Send(proto.SendArgs{To: "team:acme/@beto", Body: "third message"}); err != nil {
		t.Fatal(err)
	}
	m3 := teamMessages(t, cb, 1)[0]
	r3, err := cb.TeamMessageAssign(m3.ID, "w2", nil)
	if err != nil || !r3.Joined || len(r3.Channels) != 1 {
		t.Fatalf("assign to a joined session %+v %v", r3, err)
	}
	ls, _ = cb.Ls()
	for _, s := range ls {
		if s.Name == "w2" && (s.Team == nil || !contains(s.Team.Caps, "direct") || !contains(s.Team.Caps, "post")) {
			t.Fatalf("w2 team info %+v", s.Team)
		}
	}
}

// TestTeamMessageAssignProjectChannels: without channels the project memory's
// channels for the session's directory are used.
func TestTeamMessageAssignProjectChannels(t *testing.T) {
	a, _, ca, cb := twoTeam(t)
	catSession(t, ca, "api")
	if _, err := ca.TeamJoin(proto.TeamJoinArgs{Name: "api", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"}, Caps: []string{"post", "direct"}}}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	runIn(t, cb, "old", dir)
	if _, err := cb.TeamJoin(proto.TeamJoinArgs{Name: "old", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := cb.TeamLeave(proto.TeamLeaveArgs{Name: "old"}); err != nil {
		t.Fatal(err)
	}
	runIn(t, cb, "fresh", dir)
	if _, err := dialAsSrv(t, a.sock, a.srv, "api").Send(proto.SendArgs{To: "team:acme/@beto", Body: "hello from ana"}); err != nil {
		t.Fatal(err)
	}
	m := teamMessages(t, cb, 1)[0]
	res, err := cb.TeamMessageAssign(m.ID, "fresh", nil)
	if err != nil || !res.Joined || len(res.Channels) != 1 || res.Channels[0] != "backend" {
		t.Fatalf("assign with project channels %+v %v", res, err)
	}
}

func TestTeamMessageAssignOverRelayGate(t *testing.T) {
	e, _ := relayEnv(t)
	c := e.dial(t)
	check := func(name string, args proto.RelayArgs, wantAllowed bool) {
		t.Helper()
		tg, _ := pairDevice(t, c, args, true)
		d := &relayclient.Dialer{Target: tg}
		defer func() { _ = d.Close() }()
		rc := remoteClient(t, d)
		// Allowed = past the gate (the daemon then answers not_found / invalid).
		_, err1 := rc.TeamMessageAssign(1, "codex@x", []string{"c"})
		_, err2 := rc.TeamMessageDismiss(1)
		for _, err := range []error{err1, err2} {
			if got := client.ErrorCode(err) != proto.CodeForbidden; got != wantAllowed {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	check("view", proto.RelayArgs{Scope: "view"}, false)
	check("owner operate", proto.RelayArgs{Scope: "operate"}, true)
	// A session-limited device may assign inside its globs but never dismiss.
	tg, _ := pairDevice(t, c, proto.RelayArgs{Scope: "operate", Sessions: []string{"codex@*"}}, true)
	d := &relayclient.Dialer{Target: tg}
	defer func() { _ = d.Close() }()
	rc := remoteClient(t, d)
	if _, err := rc.TeamMessageAssign(1, "other", []string{"c"}); client.ErrorCode(err) != proto.CodeNotFound {
		t.Errorf("assign outside globs: %v", err)
	}
	if _, err := rc.TeamMessageAssign(1, "codex@x", []string{"c"}); client.ErrorCode(err) == proto.CodeForbidden {
		t.Errorf("assign inside globs: %v", err)
	}
	if _, err := rc.TeamMessageDismiss(1); client.ErrorCode(err) != proto.CodeForbidden {
		t.Errorf("limited dismiss: %v", err)
	}
}
