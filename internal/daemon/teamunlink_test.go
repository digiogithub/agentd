package daemon_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/hub"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayserver"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

// TestTeamsOnSeveralHubs: one daemon linked to two teams on two hubs, each on
// its own relay. The teams stay apart, and unlinking one leaves the other
// alone; a fresh invite links the host again without a new approval.
func TestTeamsOnSeveralHubs(t *testing.T) {
	e := startChannelDaemon(t)
	c := e.dial(t)
	admin := testDeviceKey(t, "ana-desktop")
	startHub := func(name string) string {
		ts := httptest.NewServer(relayserver.New(relayserver.Config{Open: true, ConnectPerMinute: 10000}).Handler())
		t.Cleanup(ts.Close)
		dir := filepath.Join(t.TempDir(), "hub")
		ini, err := hub.Init(hub.InitOptions{Dir: dir, Team: name, RelayURL: ts.URL})
		if err != nil {
			t.Fatal(err)
		}
		hs, err := hub.Open(hub.Config{Dir: dir, MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond})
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
	state := func(name string) proto.TeamStatus {
		r, err := c.TeamStatus(name)
		if err != nil || len(r.Teams) == 0 {
			return proto.TeamStatus{}
		}
		return r.Teams[0]
	}
	for _, n := range []string{"acme", "zeta"} {
		if _, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: startHub(n), User: "ana"}); err != nil {
			t.Fatal(err)
		}
		testutil.WaitFor(t, 5*time.Second, func() bool { return state(n).State == proto.TeamPending }, n+" pending", nil)
		g := signRoster(t, admin, team.RosterBody{Team: n, Version: 1, Name: n, Members: []team.Member{{User: "ana", Display: "Ana",
			Role: team.RoleAdmin, Hosts: []team.Host{{Key: hostKeyOf(t, e), Label: "box"}},
			Devices: []team.Device{deviceEntry(t, admin, "ana-desktop", true)}}},
			Channels: []team.Channel{{Name: "general", Members: []string{"*"}, Post: []string{"*"}}}}, team.GenesisPrev)
		if _, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Team: n, Statement: protoStmt(g), Body: g.Body}); err != nil {
			t.Fatal(n, err)
		}
	}
	for _, n := range []string{"acme", "zeta"} {
		testutil.WaitFor(t, 5*time.Second, func() bool { return state(n).State == proto.TeamOnline }, n+" online", nil)
	}
	if a, z := state("acme").RelayURL, state("zeta").RelayURL; a == "" || z == "" || a == z {
		t.Fatalf("relay_url %q %q", a, z)
	}
	// Same-name team on another hub.
	_, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: startHub("acme"), User: "ana"})
	if client.ErrorCode(err) != proto.CodeExists {
		t.Fatalf("same team name on another hub: %v", err)
	}
	for s, n := range map[string]string{"a1": "acme", "a2": "acme", "z1": "zeta", "z2": "zeta"} {
		catSession(t, c, s)
		if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: s, TeamJoinSpec: proto.TeamJoinSpec{Team: n, Channels: []string{"general"}, Delivery: "all"}}); err != nil {
			t.Fatal(s, err)
		}
	}
	_, err = c.TeamJoin(proto.TeamJoinArgs{Name: "a1", TeamJoinSpec: proto.TeamJoinSpec{Team: "zeta", Channels: []string{"general"}}})
	if client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("session in two teams: %v", err)
	}
	send := func(s, to, body string) error {
		sc := e.dial(t)
		sc.Auth = &proto.Auth{ID: s, Token: e.srv.SessionTokenForTest(s)}
		_, err := sc.Send(proto.SendArgs{To: to, Body: body})
		return err
	}
	if err := send("a1", "team:acme/#general", "only-acme"); err != nil {
		t.Fatal(err)
	}
	if err := send("z1", "team:zeta/#general", "only-zeta"); err != nil {
		t.Fatal(err)
	}
	if err := send("a1", "team:zeta/#general", "leak"); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("cross team send: %v", err)
	}
	waitInbox(t, c, "a2", "only-acme")
	waitInbox(t, c, "z2", "only-zeta")
	for s, bad := range map[string]string{"a2": "only-zeta", "z2": "only-acme"} {
		ms, _ := c.Inbox(s, true)
		for _, m := range ms {
			if m.Body == bad {
				t.Fatal("leak", s)
			}
		}
	}

	// team_unlink: the team must be named, the only admin host needs force.
	_, err = c.TeamUnlink(proto.TeamUnlinkArgs{})
	if client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("unlink without a team: %v", err)
	}
	if _, err = c.TeamUnlink(proto.TeamUnlinkArgs{Team: "zeta"}); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("unlink of the only admin host: %v", err)
	}
	inv, err := c.TeamInvite(proto.TeamInviteArgs{Team: "zeta", Role: "member", TTL: "5m"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.TeamUnlink(proto.TeamUnlinkArgs{Team: "zeta", Force: true})
	if err != nil || !res.InRoster || len(res.Sessions) != 2 || res.Team != "zeta" {
		t.Fatalf("unlink %+v %v", res, err)
	}
	waitInbox(t, c, "z1", "[agentd team zeta left]")
	all, err := c.TeamStatus("")
	if err != nil || len(all.Teams) != 1 || all.Teams[0].Team != "acme" || all.Teams[0].State != proto.TeamOnline {
		t.Fatalf("after unlink %+v %v", all, err)
	}
	if _, err := os.Stat(filepath.Join(e.srv.TeamRoot, "zeta")); !os.IsNotExist(err) {
		t.Fatalf("state dir kept: %v", err)
	}
	if err := send("z1", "team:zeta/#general", "late"); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("send after unlink: %v", err)
	}
	if err := send("a1", "team:acme/#general", "still-acme"); err != nil {
		t.Fatal(err)
	}
	waitInbox(t, c, "a2", "still-acme")

	// The roster still lists the host: a live invite links it again.
	if _, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: inv.Link, User: "ana"}); err != nil {
		t.Fatalf("link again: %v", err)
	}
	testutil.WaitFor(t, 5*time.Second, func() bool { return state("zeta").State == proto.TeamOnline }, "zeta online again", nil)
}

// TestTeamUnlinkDropsPendingWork: unlinking drops what waits for review,
// cancels the open asks and hands the asking task back.
func TestTeamUnlinkDropsPendingWork(t *testing.T) {
	f := startAskTeam(t, team.Policy{})
	ask, err := f.api.TeamAsk(proto.TeamAskArgs{To: "@beto", Question: "migrate now?", Task: "t1"})
	if err != nil {
		t.Fatal(err)
	}
	waitAsk(t, f.cb, team.AskRoleReviewer, ask.Ask, team.AskPendingReviewer)
	if got := task1(t, f.ca); got.Status != proto.TaskBlocked {
		t.Fatalf("task %+v", got)
	}
	if _, err := f.ca.TeamJoin(proto.TeamJoinArgs{Name: "api", TeamJoinSpec: proto.TeamJoinSpec{Outbound: "review"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.Send(proto.SendArgs{To: "team:acme/#backend", Body: "held"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.api.TeamUnlink(proto.TeamUnlinkArgs{Team: "acme", Force: true}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("a session unlinked its team: %v", err)
	}
	res, err := f.ca.TeamUnlink(proto.TeamUnlinkArgs{Team: "acme", Force: true})
	if err != nil || res.DroppedMessages != 1 || res.CancelledAsks != 1 || len(res.Sessions) != 1 {
		t.Fatalf("unlink %+v %v", res, err)
	}
	waitInbox(t, f.ca, "api", "Your team ask was cancelled")
	if got := task1(t, f.ca); got.Status != proto.TaskInProgress {
		t.Fatalf("task not handed back: %+v", got)
	}
	if out, err := f.ca.TeamOutbox(""); err != nil || len(out.Items) != 0 {
		t.Fatalf("outbox %+v %v", out, err)
	}
	waitAsk(t, f.cb, team.AskRoleReviewer, ask.Ask, team.AskCancelled)
}
