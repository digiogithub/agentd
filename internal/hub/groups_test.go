package hub

import (
	"crypto/ecdsa"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

// groupFixture: ana (admin), beto and cris (members), cora (observer), gus
// (guest), each with a host and a device key; roster groups backend (owner
// ana, member beto, open), web (owner beto, approval) and ops (member ana,
// closed); channels general (team-wide), backend-ci (group backend).
type groupFixture struct {
	h      *testHub
	prev   string
	users  []string
	mems   map[string]*member
	keys   map[string]*ecdsa.PrivateKey
	mux    map[string]*relaywire.Mux
	policy team.Policy
	drop   map[string]bool // users left out of the next roster
	since  map[string]uint64
}

func newGroupFixture(t *testing.T) *groupFixture {
	t.Helper()
	h, ana, mux, k := bootstrapped(t, Config{HeartbeatInterval: time.Hour})
	f := &groupFixture{h: h, prev: h.Genesis(), users: []string{"ana", "beto", "cris", "cora", "gus"},
		mems: map[string]*member{"ana": ana}, keys: map[string]*ecdsa.PrivateKey{"ana": k},
		mux: map[string]*relaywire.Mux{"ana": mux}, drop: map[string]bool{}, since: map[string]uint64{}}
	for _, u := range f.users[1:] {
		f.mems[u], f.keys[u] = newMember(t, u), deviceKey(t, u)
	}
	f.propose(t, 2)
	for _, u := range f.users[1:] {
		f.mux[u] = mustConnect(t, f.mems[u], h)
	}
	return f
}

func (f *groupFixture) body(v uint64) team.RosterBody {
	roles := map[string]string{"ana": team.RoleAdmin, "beto": team.RoleMember, "cris": team.RoleMember,
		"cora": team.RoleObserver, "gus": team.RoleGuest}
	var members []team.Member
	for _, u := range f.users {
		if f.drop[u] {
			continue
		}
		members = append(members, team.Member{User: u, Role: roles[u], Hosts: []team.Host{{Key: f.mems[u].key()}},
			Devices: []team.Device{device(nil, f.keys[u], u+"-phone", u == "ana")}, Since: f.since[u]})
	}
	return team.RosterBody{Team: "acme", Version: v, Members: members,
		Groups: []team.Group{
			{Name: "backend", Owners: []string{"ana"}, Members: []string{"beto"}},
			{Name: "web", Owners: []string{"beto"}, Join: team.JoinApproval},
			{Name: "ops", Members: []string{"ana"}, Join: team.JoinClosed},
		},
		Channels: []team.Channel{
			{Name: "general", Members: []string{"*"}},
			{Name: "backend-ci", Group: "backend"},
		},
		Policy: f.policy}
}

func (f *groupFixture) propose(t *testing.T, v uint64) {
	t.Helper()
	a := propose(t, f.keys["ana"], f.body(v), f.prev)
	if err := call(f.mux["ana"], team.OpRosterPropose, a, nil); err != nil {
		t.Fatalf("propose v%d: %v", v, err)
	}
	f.prev = stHash(t, a)
}

func (f *groupFixture) groups(t *testing.T, u string) team.GroupsResult {
	t.Helper()
	var r team.GroupsResult
	if err := call(f.mux[u], team.OpGroups, team.GroupsArgs{}, &r); err != nil {
		t.Fatalf("groups %s: %v", u, err)
	}
	return r
}

// statement builds and signs u's next statement from the hub's groups answer.
func (f *groupFixture) statement(t *testing.T, u string, gs team.GroupStatement) team.SignedGroupStatement {
	t.Helper()
	r := f.groups(t, u)
	gs.Team, gs.User, gs.Seq, gs.Prev, gs.Roster = "acme", u, r.Self.NextSeq, r.Self.NextPrev, r.RosterVersion
	if gs.At == "" {
		gs.At = team.FormatTime(time.Now())
	}
	sig, err := team.SignStatement(f.keys[u], gs)
	if err != nil {
		t.Fatal(err)
	}
	return team.SignedGroupStatement{GroupStatement: gs, Signature: sig}
}

func (f *groupFixture) send(u string, st team.SignedGroupStatement) (team.GroupStatementResult, error) {
	var r team.GroupStatementResult
	err := call(f.mux[u], team.OpGroupStatement, team.GroupStatementArgs{Statement: st}, &r)
	return r, err
}

// do signs and sends u's statement and checks the resulting state ("" =
// expect an error with code).
func (f *groupFixture) do(t *testing.T, u string, gs team.GroupStatement, state, code string) team.GroupStatementResult {
	t.Helper()
	r, err := f.send(u, f.statement(t, u, gs))
	if code != "" {
		wantCode(t, err, code)
		return r
	}
	if err != nil || r.State != state || r.User != u || r.Group != gs.Group || r.LSeq == 0 {
		t.Fatalf("%s %s %s: %+v %v (want %s)", u, gs.Kind, gs.Group, r, err, state)
	}
	return r
}

func join1(g string) team.GroupStatement {
	return team.GroupStatement{Kind: team.TypeGroupJoin, Group: g}
}

func leave1(g string) team.GroupStatement {
	return team.GroupStatement{Kind: team.TypeGroupLeave, Group: g}
}

func create1(g, join string) team.GroupStatement {
	return team.GroupStatement{Kind: team.TypeGroupCreate, Group: g, Display: "Group " + g, Join: join}
}

func (f *groupFixture) info(t *testing.T, u, g string) (team.GroupInfo, bool) {
	t.Helper()
	for _, gi := range f.groups(t, u).Groups {
		if gi.Name == g {
			return gi, true
		}
	}
	return team.GroupInfo{}, false
}

func nextGroupEvent(t *testing.T, s *subscription) team.GroupEvent {
	t.Helper()
	for {
		ev := s.next(t)
		if ev.Kind != team.EventGroup {
			continue
		}
		var g team.GroupEvent
		if err := json.Unmarshal(ev.Data, &g); err != nil {
			t.Fatal(err)
		}
		return g
	}
}

func TestGroupStatements(t *testing.T) {
	f := newGroupFixture(t)
	sub := subscribe(t, f.mux["beto"], team.SubscribeArgs{})

	r := f.groups(t, "cris")
	if r.RosterVersion != 2 || r.LSeq != 0 || !r.CanCreate || r.GroupsCreate != team.GroupsCreateMembers ||
		len(r.Groups) != 3 || r.Self.NextSeq != 1 || r.Self.NextPrev != team.GenesisPrev || len(r.Self.Groups) != 0 {
		t.Fatalf("initial groups %+v", r)
	}
	if gi, _ := f.info(t, "cris", "backend"); !slices.Equal(gi.Channels, []string{"backend", "backend-ci"}) ||
		!slices.Equal(gi.Members, []string{"ana", "beto"}) || gi.Source != team.GroupSourceRoster {
		t.Fatalf("backend %+v", gi)
	}

	// Open join, then the event to every member.
	f.do(t, "cris", join1("backend"), team.GroupStateMember, "")
	if ev := nextGroupEvent(t, sub); ev.Type != team.TypeGroupJoin || ev.User != "cris" || ev.State != team.GroupStateMember || ev.LSeq != 1 {
		t.Fatalf("event %+v", ev)
	}
	// Approval join, a wrong hash, then the owner approves.
	p := f.do(t, "cris", join1("web"), team.GroupStatePending, "")
	gi, _ := f.info(t, "beto", "web")
	if len(gi.Pending) != 1 || gi.Pending[0].User != "cris" || gi.Pending[0].LSeq != p.LSeq {
		t.Fatalf("pending %+v", gi)
	}
	approve := func(g, member, req, decision string) team.GroupStatement {
		return team.GroupStatement{Kind: team.TypeGroupApprove, Group: g, Member: member, Request: req, Decision: decision}
	}
	f.do(t, "beto", approve("web", "cris", team.HashHex([]byte("x")), team.GroupDecisionApprove), "", proto.CodeConflict)
	f.do(t, "cris", approve("web", "cris", gi.Pending[0].Request, team.GroupDecisionApprove), "", proto.CodeForbidden) // not an owner
	a := f.do(t, "beto", approve("web", "cris", gi.Pending[0].Request, team.GroupDecisionApprove), team.GroupStateApproved, "")
	if a.Member != "cris" {
		t.Fatalf("approve result %+v", a)
	}
	if s := f.groups(t, "cris").Self; !slices.Equal(s.Groups, []string{"backend", "web"}) || s.NextSeq != 3 {
		t.Fatalf("cris self %+v", s)
	}

	// Closed, unknown, already member, guest, observer create, pinned leave.
	f.do(t, "cris", join1("ops"), "", proto.CodeForbidden)
	f.do(t, "cris", join1("nope"), "", proto.CodeNotFound)
	f.do(t, "cris", join1("backend"), "", proto.CodeConflict)
	f.do(t, "gus", join1("backend"), "", proto.CodeForbidden)
	f.do(t, "cora", create1("watchers", team.JoinOpen), "", proto.CodeForbidden)
	f.do(t, "beto", leave1("backend"), "", proto.CodeConflict)
	f.do(t, "cris", create1("general", team.JoinOpen), "", proto.CodeConflict) // a channel name

	// Admin override: ana (admin, not an owner of web) denies cora's request.
	p = f.do(t, "cora", join1("web"), team.GroupStatePending, "")
	gi, _ = f.info(t, "ana", "web")
	f.do(t, "ana", approve("web", "cora", gi.Pending[0].Request, team.GroupDecisionDeny), team.GroupStateDenied, "")
	if gi, _ = f.info(t, "ana", "web"); len(gi.Pending) != 0 || slices.Contains(gi.Members, "cora") {
		t.Fatalf("web after deny %+v", gi)
	}
	// A pending request withdrawn by leave.
	f.do(t, "cora", join1("web"), team.GroupStatePending, "")
	f.do(t, "cora", leave1("web"), team.GroupStateWithdrawn, "")

	// Create, then the last member leaves: dissolved.
	f.do(t, "cris", create1("mobile", team.JoinOpen), team.GroupStateCreated, "")
	if gi, ok := f.info(t, "beto", "mobile"); !ok || gi.Source != team.GroupSourceLedger || !slices.Equal(gi.Owners, []string{"cris"}) ||
		gi.Display != "Group mobile" {
		t.Fatalf("mobile %+v", gi)
	}
	f.do(t, "beto", join1("mobile"), team.GroupStateMember, "")
	f.do(t, "beto", leave1("mobile"), team.GroupStateLeft, "")
	f.do(t, "cris", leave1("mobile"), team.GroupStateDissolved, "")
	if _, ok := f.info(t, "beto", "mobile"); ok {
		t.Fatal("dissolved group still listed")
	}

	// Stale seq/prev (the same statement twice, or an old head).
	st := f.statement(t, "cris", leave1("web"))
	if _, err := f.send("cris", st); err != nil {
		t.Fatal(err)
	}
	_, err := f.send("cris", st)
	wantCode(t, err, proto.CodeConflict)
	// A statement for another user, a wrong team, a stale time, a key of another user.
	st = f.statement(t, "cris", join1("web"))
	_, err = f.send("beto", st)
	wantCode(t, err, proto.CodeForbidden)
	old := join1("web")
	old.At = team.FormatTime(time.Now().Add(-2 * time.Hour))
	_, err = f.send("cris", f.statement(t, "cris", old))
	wantCode(t, err, proto.CodeInvalid)
	forged := f.statement(t, "cris", join1("web"))
	forged.Signature, _ = team.SignStatement(f.keys["beto"], forged.GroupStatement)
	_, err = f.send("cris", forged)
	wantCode(t, err, proto.CodeForbidden)

	// group_ledger: every entry, paged by after_lseq; each verifies in a fold.
	var lr team.GroupLedgerResult
	if err := call(f.mux["cora"], team.OpGroupLedger, team.GroupLedgerArgs{}, &lr); err != nil {
		t.Fatal(err)
	}
	if len(lr.Entries) == 0 || lr.Head != lr.Entries[len(lr.Entries)-1].LSeq || lr.More {
		t.Fatalf("ledger %+v", lr)
	}
	head := f.h.head()
	folded := team.FoldGroups(head, lr.Entries)
	if len(folded.Problems()) != 0 {
		t.Fatalf("fold problems %+v", folded.Problems())
	}
	fb, _ := json.Marshal(folded.Groups())
	hb, _ := json.Marshal(f.groups(t, "ana").Groups)
	if string(fb) != string(hb) {
		t.Fatalf("daemon fold %s != hub %s", fb, hb)
	}
	var page team.GroupLedgerResult
	if err := call(f.mux["cora"], team.OpGroupLedger, team.GroupLedgerArgs{AfterLSeq: lr.Entries[2].LSeq}, &page); err != nil ||
		len(page.Entries) != len(lr.Entries)-3 {
		t.Fatalf("page %d %v", len(page.Entries), err)
	}

	// The state survives a restart.
	before := f.groups(t, "ana")
	_ = f.h.Server.Close()
	f.h.open(t, Config{HeartbeatInterval: time.Hour})
	f.mux["ana"] = mustConnect(t, f.mems["ana"], f.h)
	after := f.groups(t, "ana")
	b1, _ := json.Marshal(before)
	b2, _ := json.Marshal(after)
	if string(b1) != string(b2) {
		t.Fatalf("after restart %s, want %s", b2, b1)
	}
	if n, err := VerifyAudit(f.h.dir + "/" + AuditFileName); err != nil || n == 0 {
		t.Fatalf("audit %d %v", n, err)
	}
}

func TestGroupPolicyAndRosterGC(t *testing.T) {
	f := newGroupFixture(t)
	f.do(t, "cris", create1("mobile", team.JoinOpen), team.GroupStateCreated, "")
	f.do(t, "beto", join1("mobile"), team.GroupStateMember, "")
	f.do(t, "cris", join1("backend"), team.GroupStateMember, "")
	sub := subscribe(t, f.mux["beto"], team.SubscribeArgs{})

	// groups_create = admins: members cannot create any more; admins can.
	f.policy.GroupsCreate = team.GroupsCreateAdmins
	f.propose(t, 3)
	if ev := nextGroupEvent(t, sub); ev.Type != team.GroupEventRoster {
		t.Fatalf("want roster group event, got %+v", ev) // cris's group was dropped by the policy
	}
	if _, ok := f.info(t, "beto", "mobile"); ok {
		t.Fatal("a member-created group survived groups_create = admins")
	}
	if r := f.groups(t, "cris"); r.CanCreate || r.GroupsCreate != team.GroupsCreateAdmins {
		t.Fatalf("cris can_create %+v", r)
	}
	f.do(t, "cris", create1("mobile2", team.JoinOpen), "", proto.CodeForbidden)
	f.do(t, "ana", create1("infra", team.JoinOpen), team.GroupStateCreated, "")

	// Removing cris purges his chain: his memberships go, and a re-added cris
	// starts again at seq 1 (since set by the app).
	f.drop["cris"] = true
	f.propose(t, 4)
	if gi, _ := f.info(t, "ana", "backend"); slices.Contains(gi.Members, "cris") {
		t.Fatalf("removed member still in backend: %+v", gi)
	}
	var lr team.GroupLedgerResult
	if err := call(f.mux["ana"], team.OpGroupLedger, team.GroupLedgerArgs{}, &lr); err != nil {
		t.Fatal(err)
	}
	for _, e := range lr.Entries {
		if e.User == "cris" {
			t.Fatalf("cris's entry %d not purged", e.LSeq)
		}
	}
	delete(f.drop, "cris")
	f.since["cris"] = 5
	f.propose(t, 5)
	f.mux["cris"] = mustConnect(t, f.mems["cris"], f.h)
	if s := f.groups(t, "cris").Self; s.NextSeq != 1 || s.NextPrev != team.GenesisPrev || len(s.Groups) != 0 {
		t.Fatalf("re-added cris self %+v", s)
	}
	f.do(t, "cris", join1("backend"), team.GroupStateMember, "")
}

func TestGroupStatementRateLimit(t *testing.T) {
	f := newGroupFixture(t)
	for i := 0; i < team.MaxGroupStatementsHr; i++ {
		if i%2 == 0 {
			f.do(t, "cris", join1("backend"), team.GroupStateMember, "")
		} else {
			f.do(t, "cris", leave1("backend"), team.GroupStateLeft, "")
		}
	}
	f.do(t, "cris", leave1("backend"), "", proto.CodeBusy)
	f.do(t, "beto", join1("web"), "", proto.CodeConflict) // per user: beto is not limited (owner already member)
}

func groupJoin(mux *relaywire.Mux, session, group string, channels []string) (team.JoinResult, error) {
	var r team.JoinResult
	err := call(mux, team.OpJoin, team.JoinArgs{Session: session, Group: group, Channels: channels,
		Caps: []string{team.CapPost, team.CapBoard}}, &r)
	return r, err
}

func boardQ(t *testing.T, mux *relaywire.Mux, scope, group string) (team.BoardResult, error) {
	t.Helper()
	var r team.BoardResult
	err := call(mux, team.OpBoard, team.BoardArgs{Scope: scope, Group: group}, &r)
	return r, err
}

func TestGroupSessionJoinAndBoard(t *testing.T) {
	f := newGroupFixture(t)
	// Session joins: the owner must be a member; channels of the group or team-wide.
	if _, err := groupJoin(f.mux["cris"], "c1", "backend", []string{"general"}); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("join a group cris is not in: %v", err)
	}
	if _, err := groupJoin(f.mux["beto"], "b0", "", []string{"backend-ci"}); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("ungrouped join of a group channel: %v", err)
	}
	if _, err := groupJoin(f.mux["beto"], "b0", "web", []string{"backend"}); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("channel of another group: %v", err)
	}
	if _, err := groupJoin(f.mux["beto"], "b0", "nope", []string{"general"}); proto.CodeOf(err) != proto.CodeNotFound {
		t.Fatalf("unknown group: %v", err)
	}
	r, err := groupJoin(f.mux["beto"], "b1", "backend", []string{"backend-ci"})
	if err != nil || r.Group != "backend" {
		t.Fatalf("b1: %+v %v", r, err)
	}
	// b2 is grouped AND joined to the team-wide #general: cris reads #general
	// but must not see b2 (a shared channel never leaks a grouped row).
	if _, err := groupJoin(f.mux["beto"], "b2", "backend", []string{"backend", "general"}); err != nil {
		t.Fatal(err)
	}
	if _, err := groupJoin(f.mux["cris"], "c1", "", []string{"general"}); err != nil {
		t.Fatal(err)
	}
	publishOf(t, f.mux["beto"], "b1", "b2")
	publishOf(t, f.mux["cris"], "c1")

	names := func(r team.BoardResult) map[string]bool { return boardNames(r) }
	cris, err := boardQ(t, f.mux["cris"], "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := names(cris); len(got) != 1 || !got["cris/c1"] || cris.Scope != team.BoardScopeGroups || len(cris.Groups) != 0 {
		t.Fatalf("cris board %v %+v", got, cris)
	}
	ana, _ := boardQ(t, f.mux["ana"], "", "")
	if got := names(ana); len(got) != 3 || !slices.Equal(ana.Groups, []string{"backend", "ops"}) {
		t.Fatalf("ana default board %v groups %v", got, ana.Groups)
	}
	for _, m := range ana.Members {
		for _, s := range m.Sessions {
			if m.User == "beto" && s.Group != "backend" || m.User == "cris" && s.Group != "" {
				t.Fatalf("row group %s/%s = %q", m.User, s.Name, s.Group)
			}
		}
	}
	if _, err := boardQ(t, f.mux["cris"], team.BoardScopeTeam, ""); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("member scope team: %v", err)
	}
	if _, err := boardQ(t, f.mux["cris"], "", "backend"); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("filter by a group cris is not in: %v", err)
	}
	if _, err := boardQ(t, f.mux["ana"], "", "nope"); proto.CodeOf(err) != proto.CodeNotFound {
		t.Fatalf("unknown group filter: %v", err)
	}
	if _, err := boardQ(t, f.mux["ana"], "everything", ""); proto.CodeOf(err) != proto.CodeInvalid {
		t.Fatalf("bad scope: %v", err)
	}
	all, err := boardQ(t, f.mux["ana"], team.BoardScopeTeam, "")
	if err != nil || len(names(all)) != 3 || all.Scope != team.BoardScopeTeam {
		t.Fatalf("admin scope team %v %v", names(all), err)
	}
	web, err := boardQ(t, f.mux["ana"], "", "web") // admin, not a member of web
	if err != nil || len(names(web)) != 0 || web.Group != "web" {
		t.Fatalf("admin group filter %+v %v", web, err)
	}
	be, _ := boardQ(t, f.mux["beto"], "", "backend")
	if got := names(be); len(got) != 2 || got["cris/c1"] {
		t.Fatalf("beto backend filter %v", got)
	}
	// The digest covers the query: same rows, other scope, other digest.
	if all.Digest == ana.Digest {
		t.Fatal("digest must cover the scope")
	}
	var nm team.BoardResult
	if err := call(f.mux["ana"], team.OpBoard, team.BoardArgs{SinceDigest: all.Digest, Scope: team.BoardScopeTeam}, &nm); err != nil || !nm.NotModified {
		t.Fatalf("not modified %+v %v", nm, err)
	}
	var other team.BoardResult
	if err := call(f.mux["ana"], team.OpBoard, team.BoardArgs{SinceDigest: all.Digest}, &other); err != nil || other.NotModified {
		t.Fatalf("a digest of another scope must not match: %+v %v", other, err)
	}

	// cris joins backend: now he sees beto's grouped sessions.
	f.do(t, "cris", join1("backend"), team.GroupStateMember, "")
	if got := names(mustBoard(t, f.mux["cris"])); len(got) != 3 {
		t.Fatalf("cris after joining backend %v", got)
	}
}

func mustBoard(t *testing.T, mux *relaywire.Mux) team.BoardResult {
	t.Helper()
	r, err := boardQ(t, mux, "", "")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestGroupChannelPostAndPrune(t *testing.T) {
	f := newGroupFixture(t)
	f.do(t, "cris", join1("backend"), team.GroupStateMember, "")
	if _, err := groupJoin(f.mux["cris"], "c1", "backend", []string{"backend", "general"}); err != nil {
		t.Fatal(err)
	}
	if _, err := groupJoin(f.mux["cris"], "c2", "backend", []string{"backend"}); err != nil {
		t.Fatal(err)
	}
	if _, err := groupJoin(f.mux["beto"], "b1", "backend", []string{"backend", "backend-ci"}); err != nil {
		t.Fatal(err)
	}
	// Implicit group channel: copies go to the sessions joined to it.
	if r, err := post(f.mux["beto"], "g1", "b1", "#backend", "build is green", ""); err != nil || r.Seq == 0 {
		t.Fatalf("post #backend: %+v %v", r, err)
	}
	msgs := pending(t, f.mux["cris"])
	if len(msgs) != 2 || msgs[0].Channel != "backend" {
		t.Fatalf("cris copies %+v", msgs)
	}
	ackAll(t, f.mux["cris"])
	if _, err := post(f.mux["beto"], "g2", "b1", "#nope", "x", ""); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("post to a channel b1 is not joined to: %v", err) // join check comes first
	}

	// cris leaves the group: c2 (group channels only) is removed, c1 keeps
	// #general without the group.
	f.do(t, "cris", leave1("backend"), team.GroupStateLeft, "")
	f.h.ch.mu.Lock()
	c1, c2 := f.h.ch.get("cris", "c1"), f.h.ch.get("cris", "c2")
	var c1copy hubJoin
	if c1 != nil {
		c1copy = *c1
	}
	f.h.ch.mu.Unlock()
	if c2 != nil || c1 == nil || c1copy.group != "" || !slices.Equal(c1copy.channels, []string{"general"}) {
		t.Fatalf("pruned joins c1 %+v c2 %v", c1copy, c2)
	}
	if _, err := post(f.mux["beto"], "g3", "b1", "#backend", "again", ""); err != nil {
		t.Fatal(err)
	}
	if msgs := pending(t, f.mux["cris"]); len(msgs) != 0 {
		t.Fatalf("a non-member still receives #backend: %+v", msgs)
	}
	// The pruned join persisted (reload from the store).
	js, err := f.h.store.Joins(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range js {
		if j.User == "cris" && (j.Session == "c2" || j.Group != "") {
			t.Fatalf("stored join %+v", j)
		}
	}
	// A roster channel of the group works like the implicit one.
	if _, err := post(f.mux["beto"], "g4", "b1", "#backend-ci", "ci", ""); err != nil {
		t.Fatalf("post #backend-ci: %v", err)
	}
	if _, err := post(f.mux["cris"], "g5", "c1", "#backend", "x", ""); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("post by a non-member: %v", err)
	}
}
