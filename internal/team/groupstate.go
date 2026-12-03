package team

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

// GroupRequest is an open join request of an approval group.
type GroupRequest struct {
	User    string `json:"user"`
	Request string `json:"request"` // hex SHA-256 of the requester's group_join statement
	At      string `json:"at"`
	LSeq    uint64 `json:"lseq,omitempty"`
}

// GroupInfo is one group of the effective state. Members include the owners;
// lists are sorted (users by name, pending by lseq).
type GroupInfo struct {
	Name     string         `json:"name"`
	Display  string         `json:"display,omitempty"`
	Join     string         `json:"join"`
	Source   string         `json:"source"` // roster | ledger
	Owners   []string       `json:"owners"`
	Members  []string       `json:"members"`
	Pending  []GroupRequest `json:"pending"`
	Channels []string       `json:"channels"` // the implicit channel plus roster channels of the group
}

// LedgerProblem is a chain integrity failure found while folding: the user's
// entries from LSeq on are ignored.
type LedgerProblem struct {
	LSeq uint64
	User string
	Err  error
}

type groupRec struct {
	display string
	join    string
	source  string
	owners  map[string]bool // roster owners (roster groups) or the creator (ledger groups)
	members map[string]bool // owners included
	pinned  map[string]bool // roster-declared owners and members: never leave through the ledger
	pending []GroupRequest
}

// GroupState is the effective group membership: the roster head folded with
// the group ledger (design §18.5). It is not safe for concurrent use.
type GroupState struct {
	body     *RosterBody
	groups   map[string]*groupRec
	heads    map[string]ChainHead
	lseq     uint64
	problems []LedgerProblem
}

func set(list ...[]string) map[string]bool {
	m := map[string]bool{}
	for _, l := range list {
		for _, u := range l {
			m[u] = true
		}
	}
	return m
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func newGroupState(body *RosterBody) *GroupState {
	s := &GroupState{body: body, groups: map[string]*groupRec{}, heads: map[string]ChainHead{}}
	for _, g := range body.Groups {
		s.groups[g.Name] = &groupRec{display: g.Display, join: g.EffectiveJoin(), source: GroupSourceRoster,
			owners: set(g.Owners), members: set(g.Owners, g.Members), pinned: set(g.Owners, g.Members)}
	}
	return s
}

// FoldGroups computes the effective membership from the roster head and the
// ledger entries in hub order (ascending LSeq). Chain integrity failures
// truncate that user's chain (Problems); entries that have no effect in the
// state at their position are skipped silently. Algorithm: design §18.5.
func FoldGroups(body *RosterBody, entries []LedgerEntry) *GroupState {
	s := newGroupState(body)
	broken := map[string]bool{}
	lastSigned := map[string]int{} // user -> index of the last entry signed by a device of the head
	keep := make([]bool, len(entries))
	for i := range entries {
		e := &entries[i]
		if e.LSeq <= s.lseq {
			s.problems = append(s.problems, LedgerProblem{e.LSeq, e.User, fmt.Errorf("%w: lseq %d out of order", ErrLedgerChain, e.LSeq)})
			continue
		}
		s.lseq = e.LSeq
		u := e.User
		m, ok := body.MemberByUser(u)
		if !ok || broken[u] {
			continue // a removed user's chain is ignored (and purged by the hub)
		}
		signed, err := s.checkChain(e.SignedGroupStatement, m, false)
		if err != nil {
			if !errors.Is(err, ErrLedgerChain) {
				err = fmt.Errorf("%w: %w", ErrLedgerChain, err)
			}
			broken[u] = true
			s.problems = append(s.problems, LedgerProblem{e.LSeq, u, err})
			continue
		}
		s.heads[u] = ChainHead{Seq: e.Seq, Hash: e.Hash()}
		keep[i] = true
		if signed {
			lastSigned[u] = i
		}
	}
	for i := range entries {
		e := &entries[i]
		last, ok := lastSigned[e.User]
		if !keep[i] || !ok || i > last {
			continue // trailing entries no current device endorses have no effect
		}
		_, _ = s.apply(e.GroupStatement, e.LSeq, true)
	}
	return s
}

// checkChain checks one statement against the signer's chain head: team,
// canonical form, seq/prev, the member's since, and the signature. A key id
// that is not in the head is accepted only when strict is false (a removed
// device: a later signed entry endorses it through the hash chain); signed
// reports whether a head device verified it.
func (s *GroupState) checkChain(st SignedGroupStatement, m *Member, strict bool) (signed bool, err error) {
	if st.Team != s.body.Team {
		return false, fmt.Errorf("%w: team %q", ErrBadStatement, st.Team)
	}
	if _, err := st.Bytes(); err != nil {
		return false, err
	}
	seq, prev := s.heads[st.User].Next()
	if st.Seq != seq || st.Prev != prev {
		return false, fmt.Errorf("%w: seq %d prev %.12s, expected seq %d prev %.12s", ErrLedgerStale, st.Seq, st.Prev, seq, prev)
	}
	if st.Roster < m.Since {
		return false, fmt.Errorf("%w: roster %d is before the member's since %d", ErrLedgerChain, st.Roster, m.Since)
	}
	owner, _, ok := s.body.DeviceByKID(st.KID)
	switch {
	case ok && owner.User != st.User:
		return false, fmt.Errorf("%w: key %s belongs to %s", ErrLedgerChain, st.KID, owner.User)
	case ok:
		if err := st.Verify(s.body.Resolver()); err != nil {
			return false, fmt.Errorf("%w: %w", ErrLedgerChain, err)
		}
		return true, nil
	case strict:
		return false, fmt.Errorf("%w: %s is not a device of %s", ErrUnknownKID, st.KID, st.User)
	}
	return false, nil
}

// Check validates a new statement for acceptance (hub and member daemon):
// chain head, a device of the signer in the roster head, freshness (skipped
// when now is zero) and an effect in the current state. It returns the
// state the statement would produce (GroupState*) and changes nothing.
func (s *GroupState) Check(st SignedGroupStatement, now time.Time) (string, error) {
	m, ok := s.body.MemberByUser(st.User)
	if !ok {
		return "", fmt.Errorf("%w: %s is not a member of the team", ErrGroupDenied, st.User)
	}
	if _, err := s.checkChain(st, m, true); err != nil {
		if errors.Is(err, ErrLedgerStale) || errors.Is(err, ErrBadStatement) {
			return "", err
		}
		return "", fmt.Errorf("%w: %w", ErrGroupDenied, err)
	}
	if !now.IsZero() {
		if err := st.CheckFresh(now); err != nil {
			return "", err
		}
	}
	return s.apply(st.GroupStatement, 0, false)
}

// Append checks e (as Check, with now) and applies it: the incremental form
// of FoldGroups for a newly accepted entry. e.LSeq must grow.
func (s *GroupState) Append(e LedgerEntry, now time.Time) (string, error) {
	if e.LSeq <= s.lseq {
		return "", fmt.Errorf("%w: lseq %d after %d", ErrLedgerChain, e.LSeq, s.lseq)
	}
	if _, err := s.Check(e.SignedGroupStatement, now); err != nil {
		return "", err
	}
	state, err := s.apply(e.GroupStatement, e.LSeq, true)
	if err != nil {
		return "", err
	}
	s.heads[e.User] = ChainHead{Seq: e.Seq, Hash: e.Hash()}
	s.lseq = e.LSeq
	return state, nil
}

func (s *GroupState) userGroups(u string) int {
	n := 0
	for _, g := range s.groups {
		if g.members[u] || hasRequest(g, u) {
			n++
		}
	}
	return n
}

func hasRequest(g *groupRec, u string) bool {
	for _, r := range g.pending {
		if r.User == u {
			return true
		}
	}
	return false
}

func denied(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrGroupDenied}, args...)...)
}

func conflict(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrGroupConflict}, args...)...)
}

// apply computes a statement's effect in the current state (design §18.5
// "Effects") and, with commit, makes it. The statement's chain and signature
// are checked by the caller.
func (s *GroupState) apply(st GroupStatement, lseq uint64, commit bool) (string, error) {
	m, ok := s.body.MemberByUser(st.User)
	if !ok {
		return "", denied("%s is not a member of the team", st.User)
	}
	g := s.groups[st.Group]
	switch st.Kind {
	case TypeGroupCreate:
		if m.Role != RoleAdmin && m.Role != RoleMember {
			return "", denied("a %s cannot create groups", m.Role)
		}
		if s.body.Policy.EffectiveGroupsCreate() == GroupsCreateAdmins && m.Role != RoleAdmin {
			return "", denied("only admins create groups in this team")
		}
		if g != nil {
			return "", conflict("group %s exists", st.Group)
		}
		if _, ok := s.body.ChannelByName(st.Group); ok {
			return "", conflict("%s is a channel name", st.Group)
		}
		if len(s.groups) >= MaxGroups {
			return "", fmt.Errorf("%w: %d groups", ErrGroupLimit, MaxGroups)
		}
		if s.userGroups(st.User) >= MaxGroupsPerUser {
			return "", fmt.Errorf("%w: %d groups per user", ErrGroupLimit, MaxGroupsPerUser)
		}
		if commit {
			s.groups[st.Group] = &groupRec{display: st.Display, join: st.Join, source: GroupSourceLedger,
				owners: set([]string{st.User}), members: set([]string{st.User}), pinned: map[string]bool{}}
		}
		return GroupStateCreated, nil

	case TypeGroupJoin:
		if g == nil {
			return "", fmt.Errorf("%w: %s", ErrGroupNotFound, st.Group)
		}
		if m.Role == RoleGuest {
			return "", denied("guests join groups only through the roster")
		}
		if g.members[st.User] {
			return "", conflict("%s is already a member of %s", st.User, st.Group)
		}
		if hasRequest(g, st.User) {
			return "", conflict("%s already asked to join %s", st.User, st.Group)
		}
		if g.join == JoinClosed {
			return "", denied("group %s is closed", st.Group)
		}
		if s.userGroups(st.User) >= MaxGroupsPerUser {
			return "", fmt.Errorf("%w: %d groups per user", ErrGroupLimit, MaxGroupsPerUser)
		}
		if g.join == JoinApproval {
			if commit {
				g.pending = append(g.pending, GroupRequest{User: st.User, Request: st.Hash(), At: st.At, LSeq: lseq})
			}
			return GroupStatePending, nil
		}
		if commit {
			g.members[st.User] = true
		}
		return GroupStateMember, nil

	case TypeGroupLeave:
		if g == nil {
			return "", fmt.Errorf("%w: %s", ErrGroupNotFound, st.Group)
		}
		for i, r := range g.pending {
			if r.User == st.User {
				if commit {
					g.pending = append(g.pending[:i:i], g.pending[i+1:]...)
				}
				return GroupStateWithdrawn, nil
			}
		}
		if !g.members[st.User] {
			return "", conflict("%s is not a member of %s", st.User, st.Group)
		}
		if g.pinned[st.User] {
			return "", conflict("an admin set %s's membership of %s in the roster", st.User, st.Group)
		}
		state := GroupStateLeft
		if g.source == GroupSourceLedger && len(g.members) == 1 {
			state = GroupStateDissolved
		}
		if commit {
			delete(g.members, st.User)
			delete(g.owners, st.User)
			if state == GroupStateDissolved {
				delete(s.groups, st.Group)
			}
		}
		return state, nil

	case TypeGroupApprove:
		if g == nil {
			return "", fmt.Errorf("%w: %s", ErrGroupNotFound, st.Group)
		}
		if !g.owners[st.User] && m.Role != RoleAdmin {
			return "", denied("%s is not an owner of %s nor a team admin", st.User, st.Group)
		}
		for i, r := range g.pending {
			if r.User != st.Member || r.Request != st.Request {
				continue
			}
			if commit {
				g.pending = append(g.pending[:i:i], g.pending[i+1:]...)
				if st.Decision == GroupDecisionApprove {
					g.members[st.Member] = true
				}
			}
			if st.Decision == GroupDecisionApprove {
				return GroupStateApproved, nil
			}
			return GroupStateDenied, nil
		}
		return "", conflict("no open request of %s for %s with that hash", st.Member, st.Group)
	}
	return "", fmt.Errorf("%w: group statement type %q", ErrBadStatement, st.Kind)
}

// Roster is the roster body the state was folded against.
func (s *GroupState) Roster() *RosterBody { return s.body }

// LSeq is the ledger position of the last entry folded (0 = none).
func (s *GroupState) LSeq() uint64 { return s.lseq }

// Problems lists the chain integrity failures found by FoldGroups.
func (s *GroupState) Problems() []LedgerProblem { return s.problems }

// Head is the user's chain head (Next gives the next statement's seq/prev).
func (s *GroupState) Head(user string) ChainHead { return s.heads[user] }

func (s *GroupState) info(name string, g *groupRec) GroupInfo {
	pending := append([]GroupRequest{}, g.pending...)
	sort.SliceStable(pending, func(i, j int) bool { return pending[i].LSeq < pending[j].LSeq })
	return GroupInfo{Name: name, Display: g.display, Join: g.join, Source: g.source,
		Owners: sortedKeys(g.owners), Members: sortedKeys(g.members), Pending: pending,
		Channels: s.GroupChannels(name)}
}

// Groups returns every group, sorted by name.
func (s *GroupState) Groups() []GroupInfo {
	names := make([]string, 0, len(s.groups))
	for n := range s.groups {
		names = append(names, n)
	}
	sort.Strings(names)
	out := make([]GroupInfo, 0, len(names))
	for _, n := range names {
		out = append(out, s.info(n, s.groups[n]))
	}
	return out
}

// Group returns one group.
func (s *GroupState) Group(name string) (GroupInfo, bool) {
	g, ok := s.groups[name]
	if !ok {
		return GroupInfo{}, false
	}
	return s.info(name, g), true
}

// Pinned lists the users the roster lists for group (owners and members):
// they cannot leave it through the ledger. Sorted; empty for a ledger group
// (nil when the group does not exist).
func (s *GroupState) Pinned(group string) []string {
	g, ok := s.groups[group]
	if !ok {
		return nil
	}
	return sortedKeys(g.pinned)
}

// IsMember reports whether user is an effective member of group.
func (s *GroupState) IsMember(user, group string) bool {
	g, ok := s.groups[group]
	return ok && g.members[user]
}

// IsOwner reports whether user is an effective owner of group (roster owners
// of a roster group, the creator of a ledger group while a member).
func (s *GroupState) IsOwner(user, group string) bool {
	g, ok := s.groups[group]
	return ok && g.owners[user]
}

// GroupsOf lists the groups user is a member of, sorted.
func (s *GroupState) GroupsOf(user string) []string {
	var out []string
	for n, g := range s.groups {
		if g.members[user] {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// PendingOf lists the groups user asked to join (requests still open), sorted.
func (s *GroupState) PendingOf(user string) []string {
	var out []string
	for n, g := range s.groups {
		if hasRequest(g, user) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// Approvers are the users who receive a group's join requests (push reason
// team_group_request): its owners, or every team admin when it has none.
// Any team admin may sign group_approve either way.
func (s *GroupState) Approvers(group string) []string {
	g, ok := s.groups[group]
	if !ok {
		return nil
	}
	if len(g.owners) > 0 {
		return sortedKeys(g.owners)
	}
	var out []string
	for i := range s.body.Members {
		if s.body.Members[i].IsAdmin() {
			out = append(out, s.body.Members[i].User)
		}
	}
	sort.Strings(out)
	return out
}

// CanCreate reports whether user may create a group (role and policy only).
func (s *GroupState) CanCreate(user string) bool {
	m, ok := s.body.MemberByUser(user)
	if !ok || m.Role != RoleAdmin && m.Role != RoleMember {
		return false
	}
	return s.body.Policy.EffectiveGroupsCreate() == GroupsCreateMembers || m.Role == RoleAdmin
}

// ChannelByName returns a roster channel, or the implicit channel of a group
// with that name (every member reads and posts; design §18.6).
func (s *GroupState) ChannelByName(name string) (Channel, bool) {
	if c, ok := s.body.ChannelByName(name); ok {
		return *c, true
	}
	if _, ok := s.groups[name]; ok {
		return Channel{Name: name, Group: name}, true
	}
	return Channel{}, false
}

// ChannelGroup is the group of a channel ("" = team-wide or unknown).
func (s *GroupState) ChannelGroup(name string) string {
	c, _ := s.ChannelByName(name)
	return c.Group
}

// GroupChannels lists a group's channels: its implicit channel plus the
// roster channels with that group, sorted (nil when the group does not exist).
func (s *GroupState) GroupChannels(group string) []string {
	if _, ok := s.groups[group]; !ok {
		return nil
	}
	m := map[string]bool{group: true}
	for _, c := range s.body.Channels {
		if c.Group == group {
			m[c.Name] = true
		}
	}
	return sortedKeys(m)
}

// CanRead reports whether user may read (join) channel: a team member, the
// channel exists, the channel's lists allow it and, for a group channel,
// user is an effective member of the group.
func (s *GroupState) CanRead(user, channel string) bool {
	if _, ok := s.body.MemberByUser(user); !ok {
		return false
	}
	c, ok := s.ChannelByName(channel)
	if !ok || c.Group != "" && !s.IsMember(user, c.Group) {
		return false
	}
	return c.CanRead(user)
}

// CanPost reports whether user may post to channel now: CanRead's group
// rule plus RosterBody.CanPost's (role may act, not frozen, post list).
func (s *GroupState) CanPost(user, channel string) bool {
	m, ok := s.body.MemberByUser(user)
	if !ok || !m.CanAct() {
		return false
	}
	c, ok := s.ChannelByName(channel)
	if !ok || c.Frozen || c.Group != "" && !s.IsMember(user, c.Group) {
		return false
	}
	return c.CanPost(user)
}

// CheckSessionJoin checks a session join of user's (design §18.7): group ""
// = no group (team-wide channels only); otherwise user must be an effective
// member, and every channel must be team-wide or one of that group's, and
// readable by user.
func (s *GroupState) CheckSessionJoin(user, group string, channels []string) error {
	if group != "" {
		if _, ok := s.groups[group]; !ok {
			return fmt.Errorf("%w: %s", ErrGroupNotFound, group)
		}
		if !s.IsMember(user, group) {
			return denied("%s is not a member of group %s", user, group)
		}
	}
	for _, ch := range channels {
		c, ok := s.ChannelByName(ch)
		if !ok {
			return fmt.Errorf("%w: channel %s", ErrGroupNotFound, ch)
		}
		if c.Group != "" && c.Group != group {
			return denied("#%s belongs to group %s", ch, c.Group)
		}
		if !s.CanRead(user, ch) {
			return denied("%s may not read #%s", user, ch)
		}
	}
	return nil
}

// Board scopes (design §18.8).
const (
	BoardScopeGroups = "groups" // default: the viewer's groups and own sessions
	BoardScopeTeam   = "team"   // admins only: every session
)

// BoardQuery selects board rows: Scope ("" = groups) and an optional Group.
type BoardQuery struct {
	Scope string `json:"scope,omitempty"`
	Group string `json:"group,omitempty"`
}

// CheckBoardQuery validates a viewer's board query: scope team needs the
// admin role; a group filter needs membership of that group (or the admin role).
func (s *GroupState) CheckBoardQuery(viewer string, q BoardQuery) error {
	m, ok := s.body.MemberByUser(viewer)
	if !ok {
		return denied("%s is not a member of the team", viewer)
	}
	switch q.Scope {
	case "", BoardScopeGroups:
	case BoardScopeTeam:
		if !m.IsAdmin() {
			return denied("only admins see the whole team board")
		}
	default:
		return fmt.Errorf("%w: board scope %q", ErrBadStatement, q.Scope)
	}
	if q.Group != "" {
		if _, ok := s.groups[q.Group]; !ok {
			return fmt.Errorf("%w: %s", ErrGroupNotFound, q.Group)
		}
		if !s.IsMember(viewer, q.Group) && !m.IsAdmin() {
			return denied("%s is not a member of group %s", viewer, q.Group)
		}
	}
	return nil
}

// BoardVisible reports whether a board row (a session of rowUser joined with
// rowGroup and rowChannels) is visible to viewer under q (already checked
// with CheckBoardQuery). With a group filter only that group's rows; scope
// team every row; otherwise the viewer's own rows, rows of groups the viewer
// is a member of, and rows with no group that are joined to a channel the
// viewer may read (the pre-groups rule). Team-wide channels never make a
// grouped row visible.
func (s *GroupState) BoardVisible(viewer string, q BoardQuery, rowUser, rowGroup string, rowChannels []string) bool {
	if q.Group != "" {
		return rowGroup == q.Group
	}
	if q.Scope == BoardScopeTeam || rowUser == viewer {
		return true
	}
	if rowGroup != "" {
		return s.IsMember(viewer, rowGroup)
	}
	for _, ch := range rowChannels {
		if s.CanRead(viewer, ch) {
			return true
		}
	}
	return false
}

// GroupErrorCode maps a group error to its proto code ("" when it is not one).
func GroupErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrLedgerStale), errors.Is(err, ErrGroupConflict):
		return proto.CodeConflict
	case errors.Is(err, ErrGroupNotFound):
		return proto.CodeNotFound
	case errors.Is(err, ErrGroupDenied), errors.Is(err, ErrLedgerChain), errors.Is(err, ErrUnknownKID),
		errors.Is(err, ErrBadSignature):
		return proto.CodeForbidden
	case errors.Is(err, ErrGroupLimit), errors.Is(err, ErrBadStatement):
		return proto.CodeInvalid
	}
	return ""
}
