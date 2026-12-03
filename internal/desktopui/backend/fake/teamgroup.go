package fake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// TeamGroupCall is one recorded group action ("create", "join", "leave",
// "approve", "deny", "board_view", "leave_session").
type TeamGroupCall struct {
	HostID, Team, Op, Group string
	User                    string // approve / deny: the requester
	Display, Join           string // create
	Scope                   string // board_view
}

type boardView struct{ scope, group string }

// groupsLocked returns the groups of a team, seeded on first use.
func (f *Fake) groupsLocked(t *fakeTeam) []proto.TeamGroup { return f.extrasLocked(t).groups }

func groupIndex(gs []proto.TeamGroup, name string) int {
	return slices.IndexFunc(gs, func(g proto.TeamGroup) bool { return g.Name == name })
}

func reqHash(user, group string) string {
	h := sha256.Sum256([]byte("fake-join/" + group + "/" + user))
	return hex.EncodeToString(h[:])
}

// SeedTeamGroups replaces the groups of a seeded team (tests). Members must
// include the owners; Channels default to the group's own name.
func (f *Fake) SeedTeamGroups(hostID, name string, groups []proto.TeamGroup) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return err
	}
	x := f.extrasLocked(t)
	x.groups = nil
	for _, g := range groups {
		f.setGroupLocked(x, g)
	}
	f.publishLocked()
	return nil
}

// SeedGroupRequest adds an open join request of user to an approval group.
func (f *Fake) SeedGroupRequest(hostID, name, group, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return err
	}
	x := f.extrasLocked(t)
	i := groupIndex(x.groups, group)
	if i < 0 {
		return proto.Errorf(proto.CodeNotFound, "no group %q", group)
	}
	x.groups[i].Pending = append(x.groups[i].Pending, proto.TeamGroupRequest{User: user, Request: reqHash(user, group), At: "2026-12-03T09:00:00Z"})
	f.publishLocked()
	return nil
}

func (f *Fake) setGroupLocked(x *teamExtras, g proto.TeamGroup) {
	if g.Channels == nil {
		g.Channels = []string{g.Name}
	}
	for _, l := range []*[]string{&g.Owners, &g.Members, &g.Pinned} {
		if *l == nil {
			*l = []string{}
		}
	}
	if g.Pending == nil {
		g.Pending = []proto.TeamGroupRequest{}
	}
	if g.Join == "" {
		g.Join = proto.TeamGroupJoinOpen
	}
	if g.Source == "" {
		g.Source = team.GroupSourceLedger
	}
	x.groups = append(x.groups, g)
	for _, c := range g.Channels {
		if !slices.Contains(x.channels, c) {
			x.channels = append(x.channels, c)
		}
	}
}

// seedGroups gives "acme" on estudio three groups: backend (approval; jose
// owns it and beto's request waits for him), docs (open, ana's: jose can join
// it; ana's gemini@docs there is not on his default board) and
// plataforma (closed, the roster pins jose and ana).
func (f *Fake) seedGroups() {
	t, err := f.teamLocked("estudio", "acme")
	if err != nil {
		return
	}
	x := f.extrasLocked(t)
	f.setGroupLocked(x, proto.TeamGroup{Name: "backend", Display: "Backend", Join: proto.TeamGroupJoinApproval,
		Owners: []string{"jose"}, Members: []string{"ana", "jose"},
		Pending: []proto.TeamGroupRequest{{User: "beto", Request: reqHash("beto", "backend"), At: "2026-12-03T09:00:00Z"}}})
	f.setGroupLocked(x, proto.TeamGroup{Name: "docs", Display: "Documentación", Join: proto.TeamGroupJoinOpen,
		Owners: []string{"ana"}, Members: []string{"ana"}})
	f.setGroupLocked(x, proto.TeamGroup{Name: "plataforma", Display: "Plataforma", Join: proto.TeamGroupJoinClosed, Source: team.GroupSourceRoster,
		Owners: []string{"ana"}, Members: []string{"ana", "jose"}, Pinned: []string{"ana", "jose"}})
	// Ana's claude@db is in backend; codex@infra has no group; gemini@docs
	// is in docs, which jose does not belong to.
	for i := range x.others {
		for j := range x.others[i].Sessions {
			if x.others[i].Sessions[j].Name == "claude@db" {
				x.others[i].Sessions[j].Group = "backend"
			}
		}
		if x.others[i].User == "ana" {
			x.others[i].Sessions = append(x.others[i].Sessions, proto.TeamBoardSession{Name: "gemini@docs", Status: "idle", Turn: 1,
				Channels: []string{"docs"}, Tasks: []proto.Task{}, Group: "docs"})
		}
	}
}

func (f *Fake) groupCallLocked(c TeamGroupCall) {
	f.teamBoard.groupCalls = append(f.teamBoard.groupCalls, c)
}

// TeamGroupCalls returns the recorded group actions.
func (f *Fake) TeamGroupCalls() []TeamGroupCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.teamBoard.groupCalls)
}

func selfGroupsLocked(gs []proto.TeamGroup, user string) (member, pending []string) {
	member, pending = []string{}, []string{}
	for _, g := range gs {
		if slices.Contains(g.Members, user) {
			member = append(member, g.Name)
		}
		if slices.ContainsFunc(g.Pending, func(r proto.TeamGroupRequest) bool { return r.User == user }) {
			pending = append(pending, g.Name)
		}
	}
	return member, pending
}

func cloneGroup(g proto.TeamGroup) proto.TeamGroup {
	g.Owners, g.Members, g.Channels, g.Pinned = slices.Clone(g.Owners), slices.Clone(g.Members), slices.Clone(g.Channels), slices.Clone(g.Pinned)
	g.Pending = slices.Clone(g.Pending)
	return g
}

func (f *Fake) groupsResultLocked(t *fakeTeam) *proto.TeamGroupsResult {
	x := f.extrasLocked(t)
	res := &proto.TeamGroupsResult{Team: t.st.Team, RosterVersion: uint64(t.st.RosterVersion), GroupsCreate: team.GroupsCreateMembers,
		CanCreate: true, Groups: []proto.TeamGroup{}}
	for _, g := range x.groups {
		res.Groups = append(res.Groups, cloneGroup(g))
	}
	slices.SortFunc(res.Groups, func(a, b proto.TeamGroup) int { return strings.Compare(a.Name, b.Name) })
	m, p := selfGroupsLocked(x.groups, t.st.User)
	res.Self = proto.TeamGroupSelf{User: t.st.User, Groups: m, Pending: p, NextSeq: 1, NextPrev: team.GenesisPrev}
	return res
}

// TeamGroups implements backend.Backend.
func (f *Fake) TeamGroups(ctx context.Context, hostID, name string) (*proto.TeamGroupsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return nil, err
	}
	return f.groupsResultLocked(t), nil
}

// groupAction is the shared start of the four actions: record, permission,
// team lookup. f.mu held.
func (f *Fake) groupActionLocked(c TeamGroupCall) (*fakeTeam, *teamExtras, error) {
	f.groupCallLocked(c)
	if err := f.allowTeamLocked(c.HostID); err != nil {
		return nil, nil, err
	}
	t, err := f.teamLocked(c.HostID, c.Team)
	if err != nil {
		return nil, nil, err
	}
	return t, f.extrasLocked(t), nil
}

func (f *Fake) groupResult(t *fakeTeam, typ, group, state string) *proto.TeamGroupStatementResult {
	return &proto.TeamGroupStatementResult{Team: t.st.Team, LSeq: 1, Type: typ, Group: group, User: t.st.User, State: state}
}

// TeamGroupCreate implements backend.Backend.
func (f *Fake) TeamGroupCreate(ctx context.Context, hostID, tm, group, display, join string) (*proto.TeamGroupStatementResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, x, err := f.groupActionLocked(TeamGroupCall{HostID: hostID, Team: tm, Op: "create", Group: group, Display: display, Join: join})
	if err != nil {
		return nil, err
	}
	if !team.ValidName(group) || !team.ValidGroupDisplay(display) || !team.ValidJoinMode(join) {
		return nil, proto.Errorf(proto.CodeInvalid, "invalid group %q", group)
	}
	if groupIndex(x.groups, group) >= 0 || slices.Contains(x.channels, group) {
		return nil, proto.Errorf(proto.CodeConflict, "the name %q is taken", group)
	}
	f.setGroupLocked(x, proto.TeamGroup{Name: group, Display: display, Join: join, Owners: []string{t.st.User}, Members: []string{t.st.User}})
	f.publishLocked()
	return f.groupResult(t, team.TypeGroupCreate, group, proto.TeamGroupStateCreated), nil
}

// TeamGroupJoin implements backend.Backend.
func (f *Fake) TeamGroupJoin(ctx context.Context, hostID, tm, group string) (*proto.TeamGroupStatementResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, x, err := f.groupActionLocked(TeamGroupCall{HostID: hostID, Team: tm, Op: "join", Group: group})
	if err != nil {
		return nil, err
	}
	i := groupIndex(x.groups, group)
	if i < 0 {
		return nil, proto.Errorf(proto.CodeNotFound, "no group %q", group)
	}
	g := &x.groups[i]
	me := t.st.User
	if slices.Contains(g.Members, me) || slices.ContainsFunc(g.Pending, func(r proto.TeamGroupRequest) bool { return r.User == me }) {
		return nil, proto.Errorf(proto.CodeConflict, "already in group %q", group)
	}
	state := proto.TeamGroupStateMember
	switch g.Join {
	case proto.TeamGroupJoinClosed:
		return nil, proto.Errorf(proto.CodeForbidden, "group %q is closed", group)
	case proto.TeamGroupJoinApproval:
		g.Pending = append(g.Pending, proto.TeamGroupRequest{User: me, Request: reqHash(me, group), At: "2026-12-03T10:00:00Z"})
		state = proto.TeamGroupStatePending
	default:
		g.Members = append(g.Members, me)
		slices.Sort(g.Members)
	}
	f.publishLocked()
	return f.groupResult(t, team.TypeGroupJoin, group, state), nil
}

// TeamGroupLeave implements backend.Backend.
func (f *Fake) TeamGroupLeave(ctx context.Context, hostID, tm, group string) (*proto.TeamGroupStatementResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, x, err := f.groupActionLocked(TeamGroupCall{HostID: hostID, Team: tm, Op: "leave", Group: group})
	if err != nil {
		return nil, err
	}
	i := groupIndex(x.groups, group)
	if i < 0 {
		return nil, proto.Errorf(proto.CodeNotFound, "no group %q", group)
	}
	g := &x.groups[i]
	me := t.st.User
	if j := slices.IndexFunc(g.Pending, func(r proto.TeamGroupRequest) bool { return r.User == me }); j >= 0 {
		g.Pending = slices.Delete(g.Pending, j, j+1)
		f.publishLocked()
		return f.groupResult(t, team.TypeGroupLeave, group, proto.TeamGroupStateWithdrawn), nil
	}
	if !slices.Contains(g.Members, me) {
		return nil, proto.Errorf(proto.CodeConflict, "not in group %q", group)
	}
	if slices.Contains(g.Pinned, me) {
		return nil, proto.Errorf(proto.CodeConflict, "the roster pins you in group %q", group)
	}
	g.Members = slices.DeleteFunc(g.Members, func(u string) bool { return u == me })
	g.Owners = slices.DeleteFunc(g.Owners, func(u string) bool { return u == me })
	state := proto.TeamGroupStateLeft
	if len(g.Members) == 0 && g.Source == team.GroupSourceLedger {
		x.groups = slices.Delete(x.groups, i, i+1)
		state = proto.TeamGroupStateDissolved
	}
	f.dropGroupFromSessionsLocked(hostID, t, x, group)
	f.publishLocked()
	return f.groupResult(t, team.TypeGroupLeave, group, state), nil
}

// dropGroupFromSessionsLocked is the daemon's prune: sessions of this user
// joined to a group the user no longer belongs to lose it and its channels.
func (f *Fake) dropGroupFromSessionsLocked(hostID string, t *fakeTeam, x *teamExtras, group string) {
	for n, j := range x.joined {
		if j.Group != group {
			continue
		}
		f.leaveGroupLocked(hostID, x, n, group)
	}
}

// leaveGroupLocked takes a session out of group: the group's channels go,
// team-wide ones stay; a session left with no channel leaves the team.
func (f *Fake) leaveGroupLocked(hostID string, x *teamExtras, name, group string) *proto.TeamJoinResult {
	j := x.joined[name]
	gi := groupIndex(x.groups, group)
	drop := []string{group}
	if gi >= 0 {
		drop = append(drop, x.groups[gi].Channels...)
	}
	j.Channels = slices.DeleteFunc(j.Channels, func(c string) bool { return slices.Contains(drop, c) })
	j.Group = ""
	out := *j
	out.Channels = slices.Clone(j.Channels)
	if out.Channels == nil {
		out.Channels = []string{}
	}
	if len(j.Channels) == 0 {
		delete(x.joined, name)
	}
	f.syncTeamInfoLocked(hostID, name, j)
	return &out
}

// TeamGroupApprove implements backend.Backend.
func (f *Fake) TeamGroupApprove(ctx context.Context, hostID, tm, group, user string, approve bool) (*proto.TeamGroupStatementResult, error) {
	op := "approve"
	if !approve {
		op = "deny"
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	t, x, err := f.groupActionLocked(TeamGroupCall{HostID: hostID, Team: tm, Op: op, Group: group, User: user})
	if err != nil {
		return nil, err
	}
	i := groupIndex(x.groups, group)
	if i < 0 {
		return nil, proto.Errorf(proto.CodeNotFound, "no group %q", group)
	}
	g := &x.groups[i]
	if !slices.Contains(g.Owners, t.st.User) && t.st.Role != team.RoleAdmin {
		return nil, proto.Errorf(proto.CodeForbidden, "only an owner or an admin decides a request")
	}
	j := slices.IndexFunc(g.Pending, func(r proto.TeamGroupRequest) bool { return r.User == user })
	if j < 0 {
		return nil, proto.Errorf(proto.CodeConflict, "no open request of %s for %q", user, group)
	}
	g.Pending = slices.Delete(g.Pending, j, j+1)
	state := proto.TeamGroupStateDenied
	if approve {
		g.Members = append(g.Members, user)
		slices.Sort(g.Members)
		state = proto.TeamGroupStateApproved
	}
	f.publishLocked()
	res := f.groupResult(t, team.TypeGroupApprove, group, state)
	res.Member = user
	return res, nil
}

// TeamLeaveGroup implements backend.Backend.
func (f *Fake) TeamLeaveGroup(ctx context.Context, hostID, name, tm, group string) (*proto.TeamJoinResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groupCallLocked(TeamGroupCall{HostID: hostID, Team: tm, Op: "leave_session", Group: group, User: name})
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, tm)
	if err != nil {
		return nil, err
	}
	if _, err := f.agentdSessionLocked(hostID, name); err != nil {
		return nil, err
	}
	x := f.extrasLocked(t)
	j := x.joined[name]
	if j == nil {
		return nil, proto.Errorf(proto.CodeNotFound, "session %s has not joined team %s", name, t.st.Team)
	}
	if j.Group == "" || j.Group != group {
		return nil, proto.Errorf(proto.CodeConflict, "session %s is not in group %q", name, group)
	}
	out := f.leaveGroupLocked(hostID, x, name, group)
	f.publishLocked()
	return out, nil
}

// TeamBoardView implements backend.Backend.
func (f *Fake) TeamBoardView(ctx context.Context, hostID, tm, scope, group string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return err
	}
	t, err := f.teamLocked(hostID, tm)
	if err != nil {
		return err
	}
	f.groupCallLocked(TeamGroupCall{HostID: hostID, Team: t.st.Team, Op: "board_view", Scope: scope, Group: group})
	if f.teamBoard.views == nil {
		f.teamBoard.views = map[string]boardView{}
	}
	f.teamBoard.views[t.key()] = boardView{scope, group}
	f.publishLocked()
	return nil
}

// boardVisible mirrors team.GroupState.BoardVisible for the fake: the rows a
// viewer sees for a query. group "" + scope groups = own groups, ungrouped
// and own sessions.
func (f *Fake) checkBoardQueryLocked(t *fakeTeam, x *teamExtras, scope, group string) error {
	switch scope {
	case "", proto.TeamBoardScopeGroups:
	case proto.TeamBoardScopeTeam:
		if t.st.Role != team.RoleAdmin {
			return proto.Errorf(proto.CodeForbidden, "scope team is for team admins")
		}
		if group != "" {
			return proto.Errorf(proto.CodeInvalid, "scope team takes no group")
		}
	default:
		return proto.Errorf(proto.CodeInvalid, "unknown board scope %q", scope)
	}
	if group != "" {
		i := groupIndex(x.groups, group)
		if i < 0 {
			return proto.Errorf(proto.CodeNotFound, "no group %q", group)
		}
		if !slices.Contains(x.groups[i].Members, t.st.User) {
			return proto.Errorf(proto.CodeForbidden, "you are not in group %q", group)
		}
	}
	return nil
}

func (f *Fake) filterBoardLocked(t *fakeTeam, x *teamExtras, res *proto.TeamBoardResult, scope, group string) {
	mine, _ := selfGroupsLocked(x.groups, t.st.User)
	res.Groups = mine
	if scope == "" {
		scope = proto.TeamBoardScopeGroups
	}
	res.Scope, res.Group = scope, group
	if scope == proto.TeamBoardScopeTeam {
		return
	}
	for i := range res.Members {
		m := &res.Members[i]
		kept := []proto.TeamBoardSession{}
		for _, s := range m.Sessions {
			switch {
			case group != "":
				if s.Group == group {
					kept = append(kept, s)
				}
			case s.Group == "" || slices.Contains(mine, s.Group) || m.User == t.st.User:
				kept = append(kept, s)
			}
		}
		m.Sessions = kept
	}
}
