package daemon_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

func findAgent(r proto.TeamAgentsResult, user, session string) (proto.TeamAgent, bool) {
	for _, a := range r.Agents {
		if a.User == user && a.Session == session {
			return a, true
		}
	}
	return proto.TeamAgent{}, false
}

// TestTeamAgentsTwoDaemons: the directory lists joined sessions of every
// member (any caps), flags self and can_direct for session callers and refuses
// sessions that are not joined.
func TestTeamAgentsTwoDaemons(t *testing.T) {
	bootstrap := startRealHub(t)
	a := startChannelDaemon(t)
	ca := a.dial(t)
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
	b := startChannelDaemon(t)
	cb := b.dial(t)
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

	for _, n := range []string{"api", "quiet", "ops1", "lone"} {
		catSession(t, ca, n)
	}
	catSession(t, cb, "db")
	catSession(t, cb, "nodirect")
	join := func(c *client.Client, name string, channels []string, caps ...string) {
		t.Helper()
		if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: name, TeamJoinSpec: proto.TeamJoinSpec{Channels: channels, Caps: caps}}); err != nil {
			t.Fatalf("join %s: %v", name, err)
		}
	}
	join(ca, "api", []string{"backend"}, "post", "board", "direct")
	join(ca, "quiet", []string{"backend"}, "post") // no board cap: still in the directory
	join(ca, "ops1", []string{"ops"}, "post")      // ops: ana only
	join(cb, "db", []string{"backend"}, "post", "direct")
	join(cb, "nodirect", []string{"backend"}, "post")

	// A human sees everything it may: beto never sees the ops-only session.
	var res proto.TeamAgentsResult
	testutil.WaitFor(t, 10*time.Second, func() bool {
		res, err = cb.TeamAgents("")
		_, ok1 := findAgent(res, "ana", "api")
		_, ok2 := findAgent(res, "ana", "quiet")
		return err == nil && ok1 && ok2
	}, "ana's agents on beto's directory", nil)
	if res.Team != "acme" || res.Partial {
		t.Fatalf("result %+v", res)
	}
	if _, ok := findAgent(res, "ana", "ops1"); ok {
		t.Fatalf("beto must not see the ops-only session: %+v", res)
	}
	if _, ok := findAgent(res, "ana", "lone"); ok {
		t.Fatalf("unjoined session listed: %+v", res)
	}
	api, _ := findAgent(res, "ana", "api")
	if api.Address != "team:acme/ana/api" || api.Display != "Ana" || len(api.Channels) != 1 || api.Self || api.CanDirect {
		t.Fatalf("api entry (human caller: no can_direct) %+v", api)
	}
	if all, err := ca.TeamAgents("acme"); err != nil {
		t.Fatal(err)
	} else if _, ok := findAgent(all, "ana", "ops1"); !ok {
		t.Fatalf("ana sees her own ops session: %+v", all)
	}

	// Session callers: self and can_direct.
	sdb, err := dialAsSrv(t, b.sock, b.srv, "db").TeamAgents("")
	if err != nil {
		t.Fatal(err)
	}
	if me, _ := findAgent(sdb, "beto", "db"); !me.Self || me.CanDirect {
		t.Fatalf("db self entry %+v", me)
	}
	if x, _ := findAgent(sdb, "ana", "api"); !x.CanDirect || x.Self {
		t.Fatalf("db (cap direct, shares #backend) -> api: %+v", x)
	}
	if x, _ := findAgent(sdb, "beto", "nodirect"); !x.CanDirect {
		t.Fatalf("same user is always direct: %+v", x)
	}
	snd, err := dialAsSrv(t, b.sock, b.srv, "nodirect").TeamAgents("")
	if err != nil {
		t.Fatal(err)
	}
	if x, _ := findAgent(snd, "ana", "api"); x.CanDirect {
		t.Fatalf("nodirect lacks cap direct: %+v", x)
	}
	// A session that is not joined.
	catSession(t, cb, "stranger")
	if _, err := dialAsSrv(t, b.sock, b.srv, "stranger").TeamAgents(""); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("not joined: %v", err)
	}
}

// TestTeamAgentsFallbackToBoard: a hub without op agents answers from its board
// (partial); a session that is not joined and a daemon with no team are refused.
func TestTeamAgentsFallbackToBoard(t *testing.T) {
	url := startTeamRelay(t)
	hub := startFakeHub(t, url)
	e := startTeamDaemon(t, nil)
	c := e.dial(t)
	if _, err := c.TeamAgents(""); client.ErrorCode(err) != proto.CodeNotFound {
		t.Fatalf("no team: %v", err)
	}
	if _, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: hub.invite(), User: "beto"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TeamAgents(""); client.ErrorCode(err) != proto.CodeNotReady {
		t.Fatalf("link not online: %v", err)
	}
	hub.mu.Lock()
	hub.board = team.BoardResult{Members: []team.BoardMember{{User: "ana", Display: "Ana", Sessions: []team.BoardSession{
		{Name: "api", Status: "idle", Channels: []string{"backend"}}}}}, Asks: []team.BoardAsk{}, Leases: []team.BoardLease{}}
	hub.mu.Unlock()
	hub.publish(hub.sign(2, hashOf(t, hub.rosters[0]), hub.body(2, []team.Member{hub.beto(team.RoleMember)})))
	waitTeam(t, c, "online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })
	res, err := c.TeamAgents("")
	if err != nil {
		t.Fatal(err)
	}
	api, ok := findAgent(res, "ana", "api")
	if !res.Partial || !ok || api.Address != "team:acme/ana/api" || api.Status != "idle" || len(res.Agents) != 1 {
		t.Fatalf("fallback %+v", res)
	}
	mustRun(t, c, "ag", "cat")
	if _, err := dialAs(t, e, "ag").TeamAgents(""); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("not joined: %v", err)
	}
}

func TestTeamAgentsOverRelayGate(t *testing.T) {
	e, _ := relayEnv(t)
	c := e.dial(t)
	check := func(name string, args proto.RelayArgs, wantAllowed bool) {
		t.Helper()
		tg, _ := pairDevice(t, c, args, true)
		d := &relayclient.Dialer{Target: tg}
		defer func() { _ = d.Close() }()
		_, err := remoteClient(t, d).TeamAgents("")
		if wantAllowed {
			if client.ErrorCode(err) != proto.CodeNotFound { // gate passed; no team linked
				t.Errorf("%s: %v", name, err)
			}
			return
		}
		if client.ErrorCode(err) != proto.CodeForbidden {
			t.Errorf("%s: %v", name, err)
		}
	}
	check("view", proto.RelayArgs{Scope: "view"}, false)
	check("limited operate", proto.RelayArgs{Scope: "operate", Sessions: []string{"codex@*"}}, false)
	check("guest", proto.RelayArgs{Scope: "operate", Guest: true, Sessions: []string{"codex@*"}}, false)
	check("owner operate", proto.RelayArgs{Scope: "operate"}, true)
}
