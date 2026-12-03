package daemon_test

import (
	"bytes"
	"crypto/ecdsa"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

// ---- fake hub: group ops (design §18.9) ----

// headBody is the body of the hub's newest roster.
func (h *fakeHub) headBody() team.RosterBody {
	h.t.Helper()
	h.mu.Lock()
	u := h.rosters[len(h.rosters)-1]
	h.mu.Unlock()
	raw, err := team.DecodeB64(u.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	var b team.RosterBody
	if err := json.Unmarshal(raw, &b); err != nil {
		h.t.Fatal(err)
	}
	return b
}

func (h *fakeHub) fold() *team.GroupState {
	b := h.headBody()
	h.mu.Lock()
	entries := slices.Clone(h.ledger)
	h.mu.Unlock()
	return team.FoldGroups(&b, entries)
}

// accept checks st as the hub would and appends it (then the group event).
func (h *fakeHub) accept(st team.SignedGroupStatement) (team.GroupStatementResult, error) {
	gs := h.fold()
	state, err := gs.Check(st, time.Now())
	if err != nil {
		return team.GroupStatementResult{}, proto.Errorf(team.GroupErrorCode(err), "%v", err)
	}
	h.mu.Lock()
	e := team.LedgerEntry{LSeq: uint64(len(h.ledger)) + 1, SignedGroupStatement: st}
	h.ledger = append(h.ledger, e)
	h.mu.Unlock()
	res := team.GroupStatementResult{LSeq: e.LSeq, Type: st.Kind, Group: st.Group, User: st.User, Member: st.Member, State: state}
	h.push(team.EventGroup, team.GroupEvent{LSeq: e.LSeq, Type: st.Kind, Group: st.Group, User: st.User, Member: st.Member, State: state})
	return res, nil
}

func (h *fakeHub) callCount(op string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, c := range h.calls {
		if c == op {
			n++
		}
	}
	return n
}

func (h *fakeHub) joinOf(session string) (team.JoinArgs, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	j, ok := h.joins[session]
	return j, ok
}

func (h *fakeHub) groupOp(req proto.Request, reply func(any, error)) bool {
	switch req.Op {
	case team.OpGroups:
		reply(h.fold().Result("beto"), nil)
	case team.OpGroupLedger:
		var a team.GroupLedgerArgs
		_ = json.Unmarshal(req.Args, &a)
		h.mu.Lock()
		res := team.GroupLedgerResult{Entries: []team.LedgerEntry{}, Head: uint64(len(h.ledger))}
		for _, e := range h.ledger {
			if e.LSeq > a.AfterLSeq {
				res.Entries = append(res.Entries, e)
			}
		}
		h.mu.Unlock()
		reply(res, nil)
	case team.OpGroupStatement:
		var a team.GroupStatementArgs
		if err := json.Unmarshal(req.Args, &a); err != nil {
			reply(nil, proto.Errorf(proto.CodeInvalid, "bad args"))
			return true
		}
		reply(h.accept(a.Statement))
	case team.OpJoin:
		var a team.JoinArgs
		_ = json.Unmarshal(req.Args, &a)
		h.mu.Lock()
		if h.joins == nil {
			h.joins = map[string]team.JoinArgs{}
		}
		h.joins[a.Session] = a
		h.mu.Unlock()
		reply(team.JoinResult{Session: a.Session, Channels: a.Channels, Caps: a.Caps, Delivery: a.Delivery, Group: a.Group}, nil)
	case team.OpLeave:
		var a team.LeaveArgs
		_ = json.Unmarshal(req.Args, &a)
		h.mu.Lock()
		if len(a.Channels) == 0 {
			delete(h.joins, a.Session)
		}
		h.mu.Unlock()
		reply(team.JoinResult{Session: a.Session, Channels: []string{}}, nil)
	case team.OpBoard:
		var a team.BoardArgs
		_ = json.Unmarshal(req.Args, &a)
		h.mu.Lock()
		h.boards = append(h.boards, a)
		res := h.board
		h.mu.Unlock()
		reply(res, nil)
	case team.OpPublish:
		reply(team.PublishResult{}, nil)
	default:
		return false
	}
	return true
}

// ---- helpers ----

type groupTeam struct {
	hub  *fakeHub
	e    *env
	c    *client.Client
	beto *ecdsa.PrivateKey
	cris *ecdsa.PrivateKey
	ver  uint64
	last team.RosterUpdate
}

// groupBody is roster version v: ana (admin), beto (this daemon, member,
// device beto-phone), cris (member); groups web (open, owner ana) and ops
// (approval, owner ana); channels backend (team-wide) and web-ci (group web).
func (g *groupTeam) groupBody(t *testing.T, v uint64, mod func(*team.RosterBody)) team.RosterBody {
	t.Helper()
	beto := g.hub.beto(team.RoleMember)
	beto.Devices = []team.Device{deviceEntry(t, g.beto, "beto-phone", false)}
	cris := team.Member{User: "cris", Role: team.RoleMember,
		Hosts:   []team.Host{{Key: team.EncodeB64(bytes.Repeat([]byte{5}, 32)), Label: "cris-pc"}},
		Devices: []team.Device{deviceEntry(t, g.cris, "cris-phone", false)}}
	b := g.hub.body(v, []team.Member{beto, cris})
	b.Groups = []team.Group{{Name: "web", Owners: []string{"ana"}, Join: team.JoinOpen},
		{Name: "ops", Display: "Operations", Owners: []string{"ana"}, Join: team.JoinApproval}}
	b.Channels = append(b.Channels, team.Channel{Name: "web-ci", Group: "web", Members: []string{"*"}})
	if mod != nil {
		mod(&b)
	}
	return b
}

func (g *groupTeam) publish(t *testing.T, mod func(*team.RosterBody)) {
	t.Helper()
	g.ver++
	u := g.hub.sign(g.ver, hashOf(t, g.last), g.groupBody(t, g.ver, mod))
	g.hub.publish(u)
	g.last = u
	v := g.ver
	waitTeam(t, g.c, "roster version", func(s proto.TeamStatus) bool { return s.RosterVersion == v })
}

func startGroupTeam(t *testing.T) *groupTeam {
	t.Helper()
	url := startTeamRelay(t)
	hub := startFakeHub(t, url)
	e := startTeamDaemon(t, nil)
	c := e.dial(t)
	if _, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: hub.invite(), User: "beto"}); err != nil {
		t.Fatal(err)
	}
	g := &groupTeam{hub: hub, e: e, c: c, beto: testDeviceKey(t, "beto-phone"), cris: testDeviceKey(t, "cris-phone"),
		ver: 1, last: hub.rosters[0]}
	waitTeam(t, c, "pending", func(s proto.TeamStatus) bool { return s.RosterVersion == 1 })
	g.publish(t, nil)
	waitTeam(t, c, "online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline })
	// The ledger is fetched after the connection becomes online.
	testutil.WaitFor(t, 5*time.Second, func() bool { _, err := c.TeamGroups(""); return err == nil }, "groups loaded", nil)
	return g
}

// stmt builds and signs a statement of user with key from the daemon's view.
func (g *groupTeam) stmt(t *testing.T, key *ecdsa.PrivateKey, st team.GroupStatement) team.SignedGroupStatement {
	t.Helper()
	gr, err := g.c.TeamGroups("")
	if err != nil {
		t.Fatal(err)
	}
	if st.User == "" {
		st.User = gr.Self.User
	}
	if st.Seq == 0 {
		st.Seq, st.Prev = gr.Self.NextSeq, gr.Self.NextPrev
	}
	st.Team, st.Roster, st.At = "acme", gr.RosterVersion, team.FormatTime(time.Now())
	sig, err := team.SignStatement(key, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.SignedGroupStatement{GroupStatement: st, Signature: sig}
}

// crisStmt is a statement of cris (seq from the hub's fold), accepted by the hub directly.
func (g *groupTeam) crisStmt(t *testing.T, st team.GroupStatement) team.SignedGroupStatement {
	t.Helper()
	gs := g.hub.fold()
	st.User, st.Team, st.Roster, st.At = "cris", "acme", g.ver, team.FormatTime(time.Now())
	st.Seq, st.Prev = gs.Head("cris").Next()
	sig, err := team.SignStatement(g.cris, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.SignedGroupStatement{GroupStatement: st, Signature: sig}
}

func groupOf(r proto.TeamGroupsResult, name string) (proto.TeamGroup, bool) {
	for _, g := range r.Groups {
		if g.Name == name {
			return g, true
		}
	}
	return proto.TeamGroup{}, false
}

func waitGroupEvent(t *testing.T, sub *client.Subscription, cond func(proto.TeamGroupEventData) bool) proto.TeamGroupEventData {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev, ok := <-sub.Events:
			if !ok {
				t.Fatal("subscription closed")
			}
			if ev.Kind != proto.EvTeamGroup {
				continue
			}
			var d proto.TeamGroupEventData
			_ = json.Unmarshal(ev.Data, &d)
			if cond(d) {
				return d
			}
		case <-timeout:
			t.Fatal("team.group event not seen")
		}
	}
}

// ---- tests ----

// TestTeamGroupsStatementsJoinAndPrune: the daemon's fold, statements checked
// locally before the hub sees them, a session joined to a group (forbidden
// before membership), roster/briefing/ls carry the group, and the session is
// pruned when its owner leaves the group (ledger) or loses it (roster).
func TestTeamGroupsStatementsJoinAndPrune(t *testing.T) {
	g := startGroupTeam(t)
	c, hub := g.c, g.hub
	sub, err := g.e.dial(t).Subscribe(proto.SubscribeArgs{Kinds: []string{"team"}}, 128)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	gr, err := c.TeamGroups("acme")
	if err != nil {
		t.Fatal(err)
	}
	web, ok := groupOf(gr, "web")
	if !ok || web.Source != team.GroupSourceRoster || !slices.Equal(web.Channels, []string{"web", "web-ci"}) ||
		len(gr.Groups) != 2 || gr.Self.User != "beto" || gr.Self.NextSeq != 1 || gr.Self.NextPrev != team.GenesisPrev ||
		len(gr.Self.Groups) != 0 || gr.RosterVersion != 2 || !gr.CanCreate || gr.GroupsCreate != team.GroupsCreateMembers {
		t.Fatalf("groups %+v", gr)
	}
	if ops, _ := groupOf(gr, "ops"); !slices.Equal(web.Pinned, []string{"ana"}) || !slices.Equal(ops.Pinned, []string{"ana"}) {
		t.Fatalf("pinned %+v %+v", web.Pinned, ops.Pinned)
	}

	// A session cannot join a group its owner is not in.
	catSession(t, c, "w1")
	if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: "w1", TeamJoinSpec: proto.TeamJoinSpec{Group: "web",
		Channels: []string{"web"}}}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("join a group before membership: %v", err)
	}
	if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: "w1", TeamJoinSpec: proto.TeamJoinSpec{Group: "nope",
		Channels: []string{"backend"}}}); client.ErrorCode(err) != proto.CodeNotFound {
		t.Fatalf("join an unknown group: %v", err)
	}
	if hub.callCount(team.OpJoin) != 0 {
		t.Fatal("a refused join reached the hub")
	}

	// Refused statements never reach the hub.
	join := team.GroupStatement{Kind: team.TypeGroupJoin, Group: "web"}
	bad := map[string]struct {
		st   team.SignedGroupStatement
		code string
	}{
		"another key":  {g.stmt(t, testDeviceKey(t, "eve"), join), proto.CodeForbidden},
		"cris's key":   {g.stmt(t, g.cris, join), proto.CodeForbidden},
		"other user":   {g.stmt(t, g.cris, team.GroupStatement{Kind: team.TypeGroupJoin, Group: "web", User: "cris", Seq: 1, Prev: team.GenesisPrev}), proto.CodeForbidden},
		"stale seq":    {g.stmt(t, g.beto, team.GroupStatement{Kind: team.TypeGroupJoin, Group: "web", Seq: 2, Prev: strings.Repeat("a", 64)}), proto.CodeConflict},
		"no group":     {g.stmt(t, g.beto, team.GroupStatement{Kind: team.TypeGroupJoin, Group: "nope"}), proto.CodeNotFound},
		"leave no mem": {g.stmt(t, g.beto, team.GroupStatement{Kind: team.TypeGroupLeave, Group: "web"}), proto.CodeConflict},
	}
	for name, tc := range bad {
		if _, err := c.TeamGroupStatement("", tc.st); client.ErrorCode(err) != tc.code {
			t.Errorf("%s: %v (want %s)", name, err, tc.code)
		}
	}
	if _, err := c.TeamGroupStatement("", map[string]any{"type": "group_join"}); client.ErrorCode(err) == "" {
		t.Error("malformed statement accepted")
	}
	if n := hub.callCount(team.OpGroupStatement); n != 0 {
		t.Fatalf("%d refused statements reached the hub", n)
	}

	// beto joins web (open): member, team.group published, fold updated.
	res, err := c.TeamGroupStatement("", g.stmt(t, g.beto, join))
	if err != nil || res.State != proto.TeamGroupStateMember || res.LSeq != 1 || res.Group != "web" || res.User != "beto" || res.Team != "acme" {
		t.Fatalf("join web %+v %v", res, err)
	}
	waitGroupEvent(t, sub, func(d proto.TeamGroupEventData) bool { return d.LSeq == 1 && d.State == proto.TeamGroupStateMember })
	gr, _ = c.TeamGroups("")
	if !slices.Equal(gr.Self.Groups, []string{"web"}) || gr.Self.NextSeq != 2 || gr.LSeq != 1 {
		t.Fatalf("after join %+v", gr.Self)
	}
	// Joining again has no effect: conflict, locally.
	if _, err := c.TeamGroupStatement("", g.stmt(t, g.beto, join)); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("second join: %v", err)
	}
	if n := hub.callCount(team.OpGroupStatement); n != 1 {
		t.Fatalf("hub saw %d statements", n)
	}
	lg, err := c.TeamGroupLedger("", 0)
	if err != nil || len(lg.Entries) != 1 || lg.Head != 1 || !strings.Contains(string(lg.Entries[0]), `"sig"`) {
		t.Fatalf("ledger %+v %v", lg, err)
	}

	// Now w1 joins group web with its channels plus a team-wide one.
	jr, err := c.TeamJoin(proto.TeamJoinArgs{Name: "w1", TeamJoinSpec: proto.TeamJoinSpec{Group: "web",
		Channels: []string{"#web", "web-ci", "backend"}}})
	if err != nil || jr.Group != "web" || !slices.Equal(jr.Channels, []string{"backend", "web", "web-ci"}) {
		t.Fatalf("join w1 %+v %v", jr, err)
	}
	if hj, ok := hub.joinOf("w1"); !ok || hj.Group != "web" {
		t.Fatalf("hub join %+v", hj)
	}
	ls, _ := c.Ls()
	for _, si := range ls {
		if si.Name == "w1" && (si.Team == nil || si.Team.Group != "web") {
			t.Fatalf("ls team %+v", si.Team)
		}
	}
	ro, err := c.TeamRoster("w1")
	if err != nil || ro.Group != "web" || !slices.Equal(ro.GroupChannels, []string{"web", "web-ci"}) {
		t.Fatalf("team_roster %+v %v", ro, err)
	}
	waitInbox(t, c, "w1", "Group: web")
	// Leaving the group only: another group is a conflict; the current one
	// drops its channels, team-wide ones stay, the hub join loses the group.
	if _, err := c.TeamLeave(proto.TeamLeaveArgs{Name: "w1", Group: "ops"}); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("leave another group: %v", err)
	}
	lr, err := c.TeamLeave(proto.TeamLeaveArgs{Name: "w1", Group: "web"})
	if err != nil || lr.Group != "" || !slices.Equal(lr.Channels, []string{"backend"}) {
		t.Fatalf("leave group %+v %v", lr, err)
	}
	if hj, _ := hub.joinOf("w1"); hj.Group != "" || !slices.Equal(hj.Channels, []string{"backend"}) {
		t.Fatalf("hub join after group leave %+v", hj)
	}
	if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: "w1", TeamJoinSpec: proto.TeamJoinSpec{Group: "web", Channels: []string{"web"}}}); err != nil {
		t.Fatal(err)
	}
	// A second session: a group channel without the group is forbidden.
	catSession(t, c, "w2")
	if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: "w2", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"web-ci"}}}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("group channel without the group: %v", err)
	}

	// beto leaves web: w1 loses the group and its channels, keeps backend,
	// and is told.
	if res, err := c.TeamGroupStatement("", g.stmt(t, g.beto, team.GroupStatement{Kind: team.TypeGroupLeave, Group: "web"})); err != nil || res.State != proto.TeamGroupStateLeft {
		t.Fatalf("leave %+v %v", res, err)
	}
	testutil.WaitFor(t, 5*time.Second, func() bool {
		j, ok := hub.joinOf("w1")
		return ok && j.Group == "" && slices.Equal(j.Channels, []string{"backend"})
	}, "pruned join forwarded", nil)
	if ro, err := c.TeamRoster("w1"); err != nil || ro.Group != "" || !slices.Equal(ro.Channels, []string{"backend"}) {
		t.Fatalf("after prune %+v %v", ro, err)
	}
	waitInbox(t, c, "w1", "[agentd team group web left]")

	// Rejoin web, join w2 to web only, then the roster closes web: beto's
	// self-join loses its effect and w2 (no team-wide channel) leaves the team.
	if _, err := c.TeamGroupStatement("", g.stmt(t, g.beto, join)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: "w2", TeamJoinSpec: proto.TeamJoinSpec{Group: "web", Channels: []string{"web"}}}); err != nil {
		t.Fatal(err)
	}
	g.publish(t, func(b *team.RosterBody) { b.Groups[0].Join = team.JoinClosed })
	testutil.WaitFor(t, 5*time.Second, func() bool {
		_, ok := hub.joinOf("w2")
		ro, err := c.TeamRoster("w2")
		return !ok && client.ErrorCode(err) == proto.CodeForbidden && ro.Name == ""
	}, "w2 left the team", nil)
	waitInbox(t, c, "w2", "You are no longer joined to the team")
	// A group event of another user is followed incrementally.
	if _, err := hub.accept(g.crisStmt(t, team.GroupStatement{Kind: team.TypeGroupJoin, Group: "ops"})); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 5*time.Second, func() bool {
		gr, err := c.TeamGroups("")
		ops, _ := groupOf(gr, "ops")
		return err == nil && len(ops.Pending) == 1 && ops.Pending[0].User == "cris"
	}, "cris's request folded", nil)
	if _, err := hub.accept(g.crisStmt(t, team.GroupStatement{Kind: team.TypeGroupCreate, Group: "qa", Join: team.JoinOpen})); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 5*time.Second, func() bool {
		gr, err := c.TeamGroups("")
		qa, ok := groupOf(gr, "qa")
		return err == nil && ok && qa.Source == team.GroupSourceLedger && qa.Pinned != nil && len(qa.Pinned) == 0
	}, "ledger group with pinned []", nil)
}

// TestTeamGroupBoardScope: team_board passes scope and group, maps the
// answer, refuses scope team for a non-admin and a bad scope before the hub.
func TestTeamGroupBoardScope(t *testing.T) {
	g := startGroupTeam(t)
	c, hub := g.c, g.hub
	hub.mu.Lock()
	hub.board = team.BoardResult{Scope: team.BoardScopeGroups, Group: "web", Groups: []string{"web"}, Digest: "d1",
		Members: []team.BoardMember{{User: "cris", Sessions: []team.BoardSession{{Name: "c@web", Status: "idle",
			Tasks: []proto.Task{}, Group: "web"}}}}}
	hub.mu.Unlock()
	if _, err := c.TeamBoard(proto.TeamBoardArgs{Scope: "team"}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("scope team by a member: %v", err)
	}
	if _, err := c.TeamBoard(proto.TeamBoardArgs{Scope: "everyone"}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("bad scope: %v", err)
	}
	if n := hub.callCount(team.OpBoard); n != 0 {
		t.Fatalf("refused board queries reached the hub: %d", n)
	}
	res, err := c.TeamBoard(proto.TeamBoardArgs{Group: "web", SinceDigest: "d0"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Scope != "groups" || res.Group != "web" || !slices.Equal(res.Groups, []string{"web"}) || len(res.Members) != 1 ||
		res.Members[0].Sessions[0].Group != "web" || res.Team != "acme" {
		t.Fatalf("board %+v", res)
	}
	hub.mu.Lock()
	last := hub.boards[len(hub.boards)-1]
	hub.mu.Unlock()
	if last.Group != "web" || last.SinceDigest != "d0" || last.Scope != "" {
		t.Fatalf("hub board args %+v", last)
	}
	// An admin may ask for the whole team.
	g.publish(t, func(b *team.RosterBody) { b.Members[1].Role = team.RoleAdmin })
	if _, err := c.TeamBoard(proto.TeamBoardArgs{Scope: "team"}); err != nil {
		t.Fatalf("scope team by an admin: %v", err)
	}
	hub.mu.Lock()
	last = hub.boards[len(hub.boards)-1]
	hub.mu.Unlock()
	if last.Scope != "team" {
		t.Fatalf("hub board args %+v", last)
	}
}

// TestTeamGroupOpsRefuseSessions: sessions are forbidden on every group op
// and on team_join (a session can never join itself to a group).
func TestTeamGroupOpsRefuseSessions(t *testing.T) {
	e := startTeamDaemon(t, nil)
	c := e.dial(t)
	mustRun(t, c, "ag", "cat")
	as := dialAs(t, e, "ag")
	checks := map[string]func() error{
		"groups":    func() error { _, err := as.TeamGroups(""); return err },
		"statement": func() error { _, err := as.TeamGroupStatement("", map[string]any{}); return err },
		"ledger":    func() error { _, err := as.TeamGroupLedger("", 0); return err },
		"join": func() error {
			_, err := as.TeamJoin(proto.TeamJoinArgs{Name: "ag", TeamJoinSpec: proto.TeamJoinSpec{Group: "web"}})
			return err
		},
	}
	for name, f := range checks {
		if err := f(); client.ErrorCode(err) != proto.CodeForbidden {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestTeamGroupOpsOverRelayGate: owner devices with operate that are not
// session-limited pass the gate (then not_found: no team); others are refused.
func TestTeamGroupOpsOverRelayGate(t *testing.T) {
	e, _ := relayEnv(t)
	c := e.dial(t)
	check := func(name string, args proto.RelayArgs, wantAllowed bool) {
		t.Helper()
		tg, _ := pairDevice(t, c, args, true)
		d := &relayclient.Dialer{Target: tg}
		defer func() { _ = d.Close() }()
		rc := remoteClient(t, d)
		errs := []error{}
		_, err := rc.TeamGroups("")
		errs = append(errs, err)
		_, err = rc.TeamGroupStatement("acme", map[string]any{"type": "group_join"})
		errs = append(errs, err)
		_, err = rc.TeamGroupLedger("", 0)
		errs = append(errs, err)
		for i, err := range errs {
			want := proto.CodeForbidden
			if wantAllowed {
				want = proto.CodeNotFound
			}
			if client.ErrorCode(err) != want {
				t.Errorf("%s op %d: %v (want %s)", name, i, err, want)
			}
		}
	}
	check("view", proto.RelayArgs{Scope: "view"}, false)
	check("limited operate", proto.RelayArgs{Scope: "operate", Sessions: []string{"codex@*"}}, false)
	check("guest", proto.RelayArgs{Scope: "operate", Guest: true, Sessions: []string{"codex@*"}}, false)
	check("owner operate", proto.RelayArgs{Scope: "operate"}, true)
}
