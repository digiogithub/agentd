package team

import (
	"crypto/ecdsa"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

// groupFixture is a five-person team with roster groups:
//
//	ana admin, beto member, cris member, dora observer, gus guest
//	backend: open, owners ana, members beto (pinned)
//	ops: approval, owners cris
//	sec: closed, members ana
//	channels: general (team-wide), backend-ci (group backend), sec (group sec)
type groupFixture struct {
	keys map[string]*ecdsa.PrivateKey
}

var groupUsers = []struct{ user, role string }{
	{"ana", RoleAdmin}, {"beto", RoleMember}, {"cris", RoleMember}, {"dora", RoleObserver}, {"gus", RoleGuest},
}

func newGroupFixture(t testing.TB) groupFixture {
	f := groupFixture{keys: map[string]*ecdsa.PrivateKey{}}
	for _, u := range groupUsers {
		name := u.user + "-phone"
		if u.user == "ana" {
			name = "ana-desktop"
		}
		if u.user == "beto" {
			name = "beto-phone"
		}
		f.keys[u.user] = testKey(t, name)
	}
	return f
}

func (f groupFixture) body(t testing.TB, version uint64) RosterBody {
	b := RosterBody{Team: "acme", Version: version, Name: "Acme"}
	for i, u := range groupUsers {
		m := Member{User: u.user, Role: u.role, Hosts: []Host{{Key: hostKey(byte(i + 1))}},
			Devices: []Device{deviceOf(t, f.keys[u.user], "dev", u.role == RoleAdmin)}}
		b.Members = append(b.Members, m)
	}
	b.Groups = []Group{
		{Name: "backend", Display: "Backend", Owners: []string{"ana"}, Members: []string{"beto"}},
		{Name: "ops", Display: "Ops", Owners: []string{"cris"}, Join: JoinApproval},
		{Name: "sec", Members: []string{"ana"}, Join: JoinClosed},
	}
	b.Channels = []Channel{{Name: "general"}, {Name: "backend-ci", Group: "backend"}, {Name: "sec", Group: "sec"}}
	return b
}

// ledger builds signed entries and keeps the incremental state.
type ledger struct {
	t       testing.TB
	f       groupFixture
	s       *GroupState
	entries []LedgerEntry
	at      time.Time
}

func newLedger(t testing.TB, f groupFixture, body *RosterBody) *ledger {
	return &ledger{t: t, f: f, s: FoldGroups(body, nil), at: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
}

// stmt fills team, user, seq, prev, roster and at from the state.
func (l *ledger) stmt(user string, st GroupStatement) GroupStatement {
	st.Team, st.User = "acme", user
	st.Seq, st.Prev = l.s.Head(user).Next()
	st.Roster = l.s.Roster().Version
	l.at = l.at.Add(time.Minute)
	st.At = FormatTime(l.at)
	return st
}

func (l *ledger) sign(signer string, st GroupStatement) SignedGroupStatement {
	return SignedGroupStatement{st, signDet(l.t, l.f.keys[signer], st)}
}

// add signs st as user and appends it; it returns the produced state or the error.
func (l *ledger) add(user string, st GroupStatement) (string, error) {
	sst := l.sign(user, l.stmt(user, st))
	e := LedgerEntry{LSeq: l.s.LSeq() + 1, SignedGroupStatement: sst}
	state, err := l.s.Append(e, l.at)
	if err == nil {
		l.entries = append(l.entries, e)
	}
	return state, err
}

func create(g, display, join string) GroupStatement {
	return GroupStatement{Kind: TypeGroupCreate, Group: g, Display: display, Join: join}
}
func join(g string) GroupStatement  { return GroupStatement{Kind: TypeGroupJoin, Group: g} }
func leave(g string) GroupStatement { return GroupStatement{Kind: TypeGroupLeave, Group: g} }
func approve(g, member, request, decision string) GroupStatement {
	return GroupStatement{Kind: TypeGroupApprove, Group: g, Member: member, Request: request, Decision: decision}
}

func (l *ledger) request(g, user string) string {
	gi, _ := l.s.Group(g)
	for _, r := range gi.Pending {
		if r.User == user {
			return r.Request
		}
	}
	return h64
}

func TestGroupStatementBytes(t *testing.T) {
	base := GroupStatement{Team: "acme", User: "beto", Seq: 2, Prev: h64, Roster: 4, Group: "web", At: "2026-12-03T10:00:00Z"}
	cr := base
	cr.Kind, cr.Display, cr.Join = TypeGroupCreate, "Web team", JoinOpen
	jn := base
	jn.Kind = TypeGroupJoin
	ap := base
	ap.Kind, ap.Member, ap.Request, ap.Decision = TypeGroupApprove, "cris", h64, GroupDecisionApprove
	head := "team=acme\nuser=beto\nseq=2\nprev=" + h64 + "\nroster=4\ngroup=web\n"
	for _, tc := range []struct {
		st   GroupStatement
		want string
	}{
		{cr, "agentd-team/1 group_create\n" + head + "display=Web team\njoin=open\nat=2026-12-03T10:00:00Z\n"},
		{jn, "agentd-team/1 group_join\n" + head + "at=2026-12-03T10:00:00Z\n"},
		{func() GroupStatement { s := jn; s.Kind = TypeGroupLeave; return s }(), "agentd-team/1 group_leave\n" + head + "at=2026-12-03T10:00:00Z\n"},
		{ap, "agentd-team/1 group_approve\n" + head + "member=cris\nrequest=" + h64 + "\ndecision=approve\nat=2026-12-03T10:00:00Z\n"},
		{func() GroupStatement { s := cr; s.Display = ""; return s }(), "agentd-team/1 group_create\n" + head + "display=\njoin=open\nat=2026-12-03T10:00:00Z\n"},
	} {
		b, err := tc.st.Bytes()
		if err != nil || string(b) != tc.want {
			t.Errorf("%s: %v\n%q\nwant\n%q", tc.st.Kind, err, b, tc.want)
		}
	}
	bad := map[string]func(*GroupStatement){
		"unknown type":       func(s *GroupStatement) { s.Kind = "group_rename" },
		"seq 0":              func(s *GroupStatement) { s.Seq = 0 },
		"seq 1 with a hash":  func(s *GroupStatement) { s.Seq = 1 },
		"seq 2 with -":       func(s *GroupStatement) { s.Prev = GenesisPrev },
		"roster 0":           func(s *GroupStatement) { s.Roster = 0 },
		"bad group":          func(s *GroupStatement) { s.Group = "Web" },
		"bad user":           func(s *GroupStatement) { s.User = "Beto" },
		"display on join":    func(s *GroupStatement) { s.Display = "x" },
		"decision on join":   func(s *GroupStatement) { s.Decision = GroupDecisionDeny },
		"time with fraction": func(s *GroupStatement) { s.At = "2026-12-03T10:00:00.5Z" },
	}
	for name, mut := range bad {
		s := jn
		mut(&s)
		if _, err := s.Bytes(); !errors.Is(err, ErrBadStatement) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, mut := range map[string]func(*GroupStatement){
		"create without join": func(s *GroupStatement) { s.Join = "" },
		"create bad join":     func(s *GroupStatement) { s.Join = "invite" },
		"display newline":     func(s *GroupStatement) { s.Display = "a\nb" },
		"display too long":    func(s *GroupStatement) { s.Display = strings.Repeat("x", MaxGroupDisplay+1) },
	} {
		s := cr
		mut(&s)
		if _, err := s.Bytes(); !errors.Is(err, ErrBadStatement) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, mut := range map[string]func(*GroupStatement){
		"approve bad decision": func(s *GroupStatement) { s.Decision = "maybe" },
		"approve bad request":  func(s *GroupStatement) { s.Request = "abc" },
		"approve no member":    func(s *GroupStatement) { s.Member = "" },
		"approve with join":    func(s *GroupStatement) { s.Join = JoinOpen },
	} {
		s := ap
		mut(&s)
		if _, err := s.Bytes(); !errors.Is(err, ErrBadStatement) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if (ChainHead{}).Seq != 0 {
		t.Fatal()
	}
	if seq, prev := (ChainHead{}).Next(); seq != 1 || prev != GenesisPrev {
		t.Errorf("empty head next: %d %s", seq, prev)
	}
	if seq, prev := (ChainHead{Seq: 3, Hash: h64}).Next(); seq != 4 || prev != h64 {
		t.Errorf("head next: %d %s", seq, prev)
	}
}

func TestRosterGroupsValidate(t *testing.T) {
	f := newGroupFixture(t)
	ok := f.body(t, 3)
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*RosterBody){
		"duplicate group":        func(b *RosterBody) { b.Groups = append(b.Groups, Group{Name: "ops"}) },
		"bad group name":         func(b *RosterBody) { b.Groups[0].Name = "Back end" },
		"unknown owner":          func(b *RosterBody) { b.Groups[0].Owners = []string{"zoe"} },
		"star member":            func(b *RosterBody) { b.Groups[0].Members = []string{"*"} },
		"duplicate member":       func(b *RosterBody) { b.Groups[0].Members = []string{"beto", "beto"} },
		"bad join":               func(b *RosterBody) { b.Groups[1].Join = "invite" },
		"display control":        func(b *RosterBody) { b.Groups[0].Display = "a\tb" },
		"channel bad group":      func(b *RosterBody) { b.Channels[1].Group = "Back" },
		"channel named as group": func(b *RosterBody) { b.Channels = append(b.Channels, Channel{Name: "ops"}) },
		"channel of other group": func(b *RosterBody) { b.Channels[2].Group = "backend" },
		"since after version":    func(b *RosterBody) { b.Members[1].Since = 4 },
		"bad groups_create":      func(b *RosterBody) { b.Policy.GroupsCreate = "anyone" },
		"too many groups": func(b *RosterBody) {
			for i := len(b.Groups); i <= MaxGroups; i++ {
				b.Groups = append(b.Groups, Group{Name: "g" + string(rune('a'+i%26)) + strings.Repeat("x", i/26)})
			}
		},
	} {
		b := f.body(t, 3)
		mut(&b)
		if err := b.Validate(); !errors.Is(err, ErrBadRoster) {
			t.Errorf("%s: %v", name, err)
		}
	}
	b := f.body(t, 3)
	b.Members[1].Since = 3
	b.Policy.GroupsCreate = GroupsCreateAdmins
	b.Channels = append(b.Channels, Channel{Name: "ops", Group: "ops"}) // a group's explicit own channel
	if err := b.Validate(); err != nil {
		t.Errorf("valid variants: %v", err)
	}
	if g, _ := b.GroupByName("backend"); g.EffectiveJoin() != JoinOpen {
		t.Error("default join")
	}
	if (Policy{}).EffectiveGroupsCreate() != GroupsCreateMembers {
		t.Error("default groups_create")
	}
	// A body without groups marshals exactly as before groups existed.
	if raw := string(marshalBody(t, newFixture(t).body(t, 1, true))); strings.Contains(raw, "group") || strings.Contains(raw, "since") {
		t.Errorf("new fields leak into old bodies: %s", raw)
	}
}

func TestGroupLedgerRules(t *testing.T) {
	f := newGroupFixture(t)
	body := f.body(t, 3)
	l := newLedger(t, f, &body)
	type step struct {
		name  string
		user  string
		st    func() GroupStatement
		state string
		code  string
	}
	steps := []step{
		{"member creates", "beto", func() GroupStatement { return create("web", "Web", JoinOpen) }, GroupStateCreated, ""},
		{"name taken by a ledger group", "cris", func() GroupStatement { return create("web", "", JoinOpen) }, "", proto.CodeConflict},
		{"name taken by a roster group", "cris", func() GroupStatement { return create("backend", "", JoinOpen) }, "", proto.CodeConflict},
		{"name taken by a channel", "cris", func() GroupStatement { return create("general", "", JoinOpen) }, "", proto.CodeConflict},
		{"observer cannot create", "dora", func() GroupStatement { return create("watch", "", JoinOpen) }, "", proto.CodeForbidden},
		{"guest cannot create", "gus", func() GroupStatement { return create("ext", "", JoinOpen) }, "", proto.CodeForbidden},
		{"open join", "cris", func() GroupStatement { return join("web") }, GroupStateMember, ""},
		{"join twice", "cris", func() GroupStatement { return join("web") }, "", proto.CodeConflict},
		{"join unknown", "cris", func() GroupStatement { return join("nope") }, "", proto.CodeNotFound},
		{"guest cannot join", "gus", func() GroupStatement { return join("web") }, "", proto.CodeForbidden},
		{"closed group", "beto", func() GroupStatement { return join("sec") }, "", proto.CodeForbidden},
		{"roster member cannot leave", "beto", func() GroupStatement { return leave("backend") }, "", proto.CodeConflict},
		{"roster owner cannot leave", "ana", func() GroupStatement { return leave("backend") }, "", proto.CodeConflict},
		{"leave without membership", "dora", func() GroupStatement { return leave("web") }, "", proto.CodeConflict},
		{"member leaves", "cris", func() GroupStatement { return leave("web") }, GroupStateLeft, ""},
		{"last member dissolves", "beto", func() GroupStatement { return leave("web") }, GroupStateDissolved, ""},
		{"dissolved name is free", "cris", func() GroupStatement { return create("web", "Web 2", JoinApproval) }, GroupStateCreated, ""},
		{"approval join", "beto", func() GroupStatement { return join("ops") }, GroupStatePending, ""},
		{"request twice", "beto", func() GroupStatement { return join("ops") }, "", proto.CodeConflict},
		{"non-owner cannot approve", "dora", func() GroupStatement { return approve("ops", "beto", l.request("ops", "beto"), GroupDecisionApprove) }, "", proto.CodeForbidden},
		{"wrong request hash", "cris", func() GroupStatement { return approve("ops", "beto", h64, GroupDecisionApprove) }, "", proto.CodeConflict},
		{"owner approves", "cris", func() GroupStatement { return approve("ops", "beto", l.request("ops", "beto"), GroupDecisionApprove) }, GroupStateApproved, ""},
		{"observer asks", "dora", func() GroupStatement { return join("ops") }, GroupStatePending, ""},
		{"admin denies", "ana", func() GroupStatement { return approve("ops", "dora", l.request("ops", "dora"), GroupDecisionDeny) }, GroupStateDenied, ""},
		{"approve a gone request", "cris", func() GroupStatement { return approve("ops", "dora", h64, GroupDecisionApprove) }, "", proto.CodeConflict},
		{"ask again", "dora", func() GroupStatement { return join("web") }, GroupStatePending, ""},
		{"leave withdraws a request", "dora", func() GroupStatement { return leave("web") }, GroupStateWithdrawn, ""},
	}
	for _, s := range steps {
		state, err := l.add(s.user, s.st())
		if code := GroupErrorCode(err); state != s.state || code != s.code {
			t.Fatalf("%s: state %q code %q (%v), want %q %q", s.name, state, code, err, s.state, s.code)
		}
	}
	want := map[string][]string{"backend": {"ana", "beto"}, "ops": {"beto", "cris"}, "sec": {"ana"}, "web": {"cris"}}
	for g, m := range want {
		gi, ok := l.s.Group(g)
		if !ok || !reflect.DeepEqual(gi.Members, m) {
			t.Errorf("%s members %v, want %v", g, gi.Members, m)
		}
	}
	if gi, _ := l.s.Group("web"); gi.Source != GroupSourceLedger || gi.Join != JoinApproval || gi.Display != "Web 2" ||
		!reflect.DeepEqual(gi.Owners, []string{"cris"}) || !reflect.DeepEqual(gi.Channels, []string{"web"}) {
		t.Errorf("web: %+v", gi)
	}
	if gi, _ := l.s.Group("backend"); !reflect.DeepEqual(gi.Channels, []string{"backend", "backend-ci"}) {
		t.Errorf("backend channels %v", gi.Channels)
	}
	if !reflect.DeepEqual(l.s.GroupsOf("beto"), []string{"backend", "ops"}) || l.s.PendingOf("beto") != nil {
		t.Errorf("beto groups %v pending %v", l.s.GroupsOf("beto"), l.s.PendingOf("beto"))
	}
	if !reflect.DeepEqual(l.s.Approvers("ops"), []string{"cris"}) || !reflect.DeepEqual(l.s.Approvers("sec"), []string{"ana"}) {
		t.Errorf("approvers %v %v", l.s.Approvers("ops"), l.s.Approvers("sec"))
	}

	// The full fold of the accepted entries is the incremental state.
	folded := FoldGroups(&body, l.entries)
	if !reflect.DeepEqual(folded.Groups(), l.s.Groups()) || len(folded.Problems()) != 0 {
		t.Fatalf("fold differs:\n%+v\n%+v\n%v", folded.Groups(), l.s.Groups(), folded.Problems())
	}
	for _, u := range groupUsers {
		if folded.Head(u.user) != l.s.Head(u.user) {
			t.Errorf("%s head differs", u.user)
		}
	}
	if folded.LSeq() != l.s.LSeq() || !reflect.DeepEqual(folded.Result("cris"), l.s.Result("cris")) {
		t.Error("result differs")
	}
}

func TestGroupCheckChain(t *testing.T) {
	f := newGroupFixture(t)
	body := f.body(t, 3)
	l := newLedger(t, f, &body)
	if _, err := l.add("beto", create("web", "", JoinOpen)); err != nil {
		t.Fatal(err)
	}
	now := l.at
	st := l.stmt("cris", join("web"))
	for name, tc := range map[string]struct {
		sst  SignedGroupStatement
		now  time.Time
		code string
		is   error
	}{
		"stale seq":          {func() SignedGroupStatement { s := st; s.Seq, s.Prev = 2, h64; return l.sign("cris", s) }(), now, proto.CodeConflict, ErrLedgerStale},
		"another user's key": {l.sign("beto", st), now, proto.CodeForbidden, ErrGroupDenied},
		"signature tampered": {func() SignedGroupStatement { s := l.sign("cris", st); s.Group = "ops"; return s }(), now, proto.CodeForbidden, ErrGroupDenied},
		"unknown key":        {SignedGroupStatement{st, signDet(t, testKey(t, "stranger"), st)}, now, proto.CodeForbidden, ErrUnknownKID},
		"other team":         {func() SignedGroupStatement { s := st; s.Team = "other"; return l.sign("cris", s) }(), now, proto.CodeInvalid, ErrBadStatement},
		"too old":            {l.sign("cris", st), now.Add(2 * time.Hour), proto.CodeInvalid, ErrBadStatement},
		"from the future":    {l.sign("cris", st), now.Add(-10 * time.Minute), proto.CodeInvalid, ErrBadStatement},
		"not a member":       {func() SignedGroupStatement { s := st; s.User = "zoe"; return l.sign("cris", s) }(), now, proto.CodeForbidden, ErrGroupDenied},
	} {
		_, err := l.s.Check(tc.sst, tc.now)
		if GroupErrorCode(err) != tc.code || !errors.Is(err, tc.is) {
			t.Errorf("%s: %v (%s)", name, err, GroupErrorCode(err))
		}
	}
	if state, err := l.s.Check(l.sign("cris", st), time.Time{}); err != nil || state != GroupStateMember {
		t.Errorf("valid check: %q %v", state, err)
	}
	if _, err := l.s.Append(LedgerEntry{LSeq: l.s.LSeq(), SignedGroupStatement: l.sign("cris", st)}, now); !errors.Is(err, ErrLedgerChain) {
		t.Errorf("lseq not growing: %v", err)
	}
	if GroupErrorCode(ErrGroupLimit) != proto.CodeInvalid || GroupErrorCode(errors.New("x")) != "" || GroupErrorCode(nil) != "" {
		t.Error("codes")
	}
}

func TestGroupFoldAdminOverrides(t *testing.T) {
	f := newGroupFixture(t)
	body := f.body(t, 3)
	l := newLedger(t, f, &body)
	mustAdd := func(user string, st GroupStatement) {
		t.Helper()
		if _, err := l.add(user, st); err != nil {
			t.Fatal(err)
		}
	}
	mustAdd("beto", create("web", "", JoinOpen))
	mustAdd("cris", join("web"))
	mustAdd("dora", join("backend"))
	mustAdd("cris", join("backend"))

	t.Run("tightened join mode", func(t *testing.T) {
		b := f.body(t, 4)
		b.Groups[0].Join = JoinApproval // backend: earlier self-joins become requests
		s := FoldGroups(&b, l.entries)
		gi, _ := s.Group("backend")
		if !reflect.DeepEqual(gi.Members, []string{"ana", "beto"}) || len(gi.Pending) != 2 ||
			gi.Pending[0].User != "dora" || gi.Pending[1].User != "cris" {
			t.Errorf("approval: %+v", gi)
		}
		b.Groups[0].Join = JoinClosed
		gi, _ = FoldGroups(&b, l.entries).Group("backend")
		if !reflect.DeepEqual(gi.Members, []string{"ana", "beto"}) || len(gi.Pending) != 0 {
			t.Errorf("closed: %+v", gi)
		}
		b.Groups[0].Join = JoinApproval
		b.Groups[0].Members = []string{"beto", "cris"} // the admin app kept cris
		gi, _ = FoldGroups(&b, l.entries).Group("backend")
		if !reflect.DeepEqual(gi.Members, []string{"ana", "beto", "cris"}) || len(gi.Pending) != 1 {
			t.Errorf("kept member: %+v", gi)
		}
	})
	t.Run("roster definition wins", func(t *testing.T) {
		b := f.body(t, 4)
		b.Groups = append(b.Groups, Group{Name: "web", Display: "Web (admin)", Owners: []string{"ana"}})
		gi, _ := FoldGroups(&b, l.entries).Group("web")
		// beto's create is a no-op; cris's open join still counts.
		if gi.Source != GroupSourceRoster || gi.Display != "Web (admin)" ||
			!reflect.DeepEqual(gi.Owners, []string{"ana"}) || !reflect.DeepEqual(gi.Members, []string{"ana", "cris"}) {
			t.Errorf("web: %+v", gi)
		}
	})
	t.Run("admins only create", func(t *testing.T) {
		b := f.body(t, 4)
		b.Policy.GroupsCreate = GroupsCreateAdmins
		s := FoldGroups(&b, l.entries)
		if _, ok := s.Group("web"); ok || s.CanCreate("beto") || !s.CanCreate("ana") {
			t.Error("member-created group survived the policy")
		}
	})
	t.Run("removed member", func(t *testing.T) {
		b := f.body(t, 4)
		b.Members = b.Members[:2] // only ana and beto left; groups lose cris
		b.Groups[1].Owners = nil
		s := FoldGroups(&b, l.entries)
		if gi, _ := s.Group("web"); !reflect.DeepEqual(gi.Members, []string{"beto"}) {
			t.Errorf("web: %+v", gi)
		}
		if s.Head("cris") != (ChainHead{}) || len(s.Problems()) != 0 {
			t.Errorf("removed user's chain kept: %+v %v", s.Head("cris"), s.Problems())
		}
		if !reflect.DeepEqual(s.Approvers("ops"), []string{"ana"}) {
			t.Errorf("ownerless group approvers: %v", s.Approvers("ops"))
		}
	})
	t.Run("since", func(t *testing.T) {
		b := f.body(t, 4)
		b.Members[2].Since = 4 // cris re-added at version 4: her roster-3 statements are invalid
		s := FoldGroups(&b, l.entries)
		if s.IsMember("cris", "web") || s.IsMember("cris", "backend") || len(s.Problems()) != 1 ||
			s.Problems()[0].User != "cris" || !errors.Is(s.Problems()[0].Err, ErrLedgerChain) {
			t.Errorf("since: %v", s.Problems())
		}
	})
}

func TestGroupFoldDevicesAndIntegrity(t *testing.T) {
	f := newGroupFixture(t)
	body := f.body(t, 3)
	l := newLedger(t, f, &body)
	if _, err := l.add("beto", create("web", "", JoinOpen)); err != nil {
		t.Fatal(err)
	}
	if _, err := l.add("cris", join("web")); err != nil {
		t.Fatal(err)
	}
	newKey := testKey(t, "cris-new-phone")

	// Version 4 replaces cris's phone: her join, signed by the removed
	// device, has no effect until a statement of the new device endorses it.
	b := f.body(t, 4)
	b.Members[2].Devices = []Device{deviceOf(t, newKey, "new", false)}
	s := FoldGroups(&b, l.entries)
	if s.IsMember("cris", "web") || len(s.Problems()) != 0 || s.Head("cris").Seq != 1 {
		t.Fatalf("unendorsed: member %v problems %v head %+v", s.IsMember("cris", "web"), s.Problems(), s.Head("cris"))
	}
	l2 := &ledger{t: t, f: f, s: s, entries: append([]LedgerEntry{}, l.entries...), at: l.at}
	l2.f.keys = map[string]*ecdsa.PrivateKey{"cris": newKey}
	st := l2.stmt("cris", join("backend"))
	e := LedgerEntry{LSeq: s.LSeq() + 1, SignedGroupStatement: l2.sign("cris", st)}
	if _, err := s.Append(e, l2.at); err != nil {
		t.Fatal(err)
	}
	s2 := FoldGroups(&b, append(l2.entries, e))
	if !reflect.DeepEqual(s2.GroupsOf("cris"), []string{"backend", "ops", "web"}) {
		t.Errorf("endorsed: %v", s2.GroupsOf("cris"))
	}

	// Integrity: a tampered entry truncates that user's chain only.
	bad := append([]LedgerEntry{}, l.entries...)
	bad[1].Group = "ops"
	s3 := FoldGroups(&body, bad)
	if !s3.IsMember("beto", "web") || s3.IsMember("cris", "web") || len(s3.Problems()) != 1 || s3.Problems()[0].LSeq != 2 {
		t.Errorf("tampered: %v", s3.Problems())
	}
	// Out-of-order positions are refused; a gap in a user's seq truncates.
	s4 := FoldGroups(&body, []LedgerEntry{l.entries[1], l.entries[0]})
	if len(s4.Problems()) != 1 || s4.IsMember("cris", "web") {
		t.Errorf("order: %v", s4.Problems())
	}
	skip := append([]LedgerEntry{}, l.entries...)
	skip[1].Seq, skip[1].Prev = 2, h64
	if s5 := FoldGroups(&body, skip); len(s5.Problems()) != 1 || !errors.Is(s5.Problems()[0].Err, ErrLedgerChain) {
		t.Errorf("seq gap: %v", s5.Problems())
	}
}

func TestGroupChannelsAndBoard(t *testing.T) {
	f := newGroupFixture(t)
	body := f.body(t, 3)
	body.Channels = append(body.Channels, Channel{Name: "backend-news", Group: "backend", Post: []string{"ana"}},
		Channel{Name: "backend-frozen", Group: "backend", Frozen: true})
	l := newLedger(t, f, &body)
	if _, err := l.add("cris", create("web", "", JoinOpen)); err != nil {
		t.Fatal(err)
	}
	if _, err := l.add("dora", join("backend")); err != nil {
		t.Fatal(err)
	}
	s := l.s
	for _, tc := range []struct {
		user, ch    string
		read, write bool
	}{
		{"beto", "general", true, true},
		{"beto", "backend-ci", true, true},
		{"beto", "backend", true, true}, // implicit channel
		{"cris", "backend-ci", false, false},
		{"cris", "backend", false, false},
		{"cris", "web", true, true},
		{"beto", "web", false, false},
		{"dora", "backend-ci", true, false}, // observer reads only
		{"beto", "backend-news", true, false},
		{"ana", "backend-news", true, true},
		{"beto", "backend-frozen", true, false},
		{"beto", "sec", false, false},
		{"zoe", "general", false, false},
		{"beto", "nope", false, false},
	} {
		if r, w := s.CanRead(tc.user, tc.ch), s.CanPost(tc.user, tc.ch); r != tc.read || w != tc.write {
			t.Errorf("%s #%s: read %v post %v, want %v %v", tc.user, tc.ch, r, w, tc.read, tc.write)
		}
	}
	if s.ChannelGroup("backend-ci") != "backend" || s.ChannelGroup("web") != "web" || s.ChannelGroup("general") != "" {
		t.Error("channel group")
	}
	for _, tc := range []struct {
		user, group string
		chans       []string
		code        string
	}{
		{"beto", "", []string{"general"}, ""},
		{"beto", "backend", []string{"general", "backend", "backend-ci"}, ""},
		{"beto", "", []string{"backend-ci"}, proto.CodeForbidden},
		{"beto", "web", nil, proto.CodeForbidden},
		{"cris", "web", []string{"backend-ci"}, proto.CodeForbidden},
		{"beto", "nope", nil, proto.CodeNotFound},
		{"beto", "backend", []string{"nope"}, proto.CodeNotFound},
	} {
		if code := GroupErrorCode(s.CheckSessionJoin(tc.user, tc.group, tc.chans)); code != tc.code {
			t.Errorf("join %s %s %v: %q, want %q", tc.user, tc.group, tc.chans, code, tc.code)
		}
	}

	type row struct {
		user, group string
		chans       []string
	}
	rows := []row{
		{"beto", "backend", []string{"general", "backend"}},
		{"cris", "web", []string{"general", "web"}}, // shares #general: still hidden from backend
		{"cris", "", []string{"general"}},           // ungrouped: the pre-groups channel rule
		{"ana", "sec", []string{"sec"}},             // sec: only ana
		{"gus", "", []string{"backend-ci-missing"}}, // no readable channel
		{"beto", "web", []string{"web"}},            // stale join (beto not in web; hubs prune these): web members and beto
	}
	vis := func(viewer string, q BoardQuery) []int {
		var out []int
		for i, r := range rows {
			if s.BoardVisible(viewer, q, r.user, r.group, r.chans) {
				out = append(out, i)
			}
		}
		return out
	}
	for _, tc := range []struct {
		viewer string
		q      BoardQuery
		want   []int
		code   string
	}{
		{"beto", BoardQuery{}, []int{0, 2, 5}, ""},
		{"dora", BoardQuery{}, []int{0, 2}, ""},
		{"cris", BoardQuery{Scope: BoardScopeGroups}, []int{1, 2, 5}, ""},
		{"ana", BoardQuery{}, []int{0, 2, 3}, ""}, // admins default to their groups
		{"ana", BoardQuery{Scope: BoardScopeTeam}, []int{0, 1, 2, 3, 4, 5}, ""},
		{"beto", BoardQuery{Group: "backend"}, []int{0}, ""},
		{"ana", BoardQuery{Group: "web"}, []int{1, 5}, ""}, // admins may filter any group
		{"beto", BoardQuery{Scope: BoardScopeTeam}, nil, proto.CodeForbidden},
		{"beto", BoardQuery{Group: "web"}, nil, proto.CodeForbidden},
		{"beto", BoardQuery{Group: "nope"}, nil, proto.CodeNotFound},
		{"beto", BoardQuery{Scope: "all"}, nil, proto.CodeInvalid},
		{"zoe", BoardQuery{}, nil, proto.CodeForbidden},
	} {
		code := GroupErrorCode(s.CheckBoardQuery(tc.viewer, tc.q))
		if code != tc.code {
			t.Errorf("%s %+v: code %q, want %q", tc.viewer, tc.q, code, tc.code)
			continue
		}
		if code == "" && !reflect.DeepEqual(vis(tc.viewer, tc.q), tc.want) {
			t.Errorf("%s %+v: rows %v, want %v", tc.viewer, tc.q, vis(tc.viewer, tc.q), tc.want)
		}
	}
	r := s.Result("dora")
	if r.RosterVersion != 3 || r.LSeq != 2 || r.CanCreate || r.GroupsCreate != GroupsCreateMembers ||
		!reflect.DeepEqual(r.Self.Groups, []string{"backend"}) || len(r.Self.Pending) != 0 || r.Self.NextSeq != 2 ||
		r.Self.NextPrev != l.entries[1].Hash() || len(r.Groups) != 4 {
		t.Errorf("result: %+v", r)
	}
}
