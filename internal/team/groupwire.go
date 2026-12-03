package team

// Hub protocol of team groups (design §18.9). Ops are scoped to the tunnel's
// user like every hub op.

// Group hub ops.
const (
	OpGroups         = "groups"          // GroupsArgs → GroupsResult
	OpGroupLedger    = "group_ledger"    // GroupLedgerArgs → GroupLedgerResult
	OpGroupStatement = "group_statement" // GroupStatementArgs → GroupStatementResult
)

// EventGroup is the hub event GroupEvent: a ledger entry was accepted
// (Type = its statement type) or a roster version changed groups
// (Type "roster", no LSeq). Sent to every member's tunnels.
const EventGroup = "group"

// GroupEventRoster is GroupEvent.Type when a roster version changed groups.
const GroupEventRoster = "roster"

// GroupsArgs asks for the effective groups.
type GroupsArgs struct{}

// GroupsSelf is the caller's part of the group state: its memberships, open
// requests and the seq/prev its next statement must carry.
type GroupsSelf struct {
	User     string   `json:"user"`
	Groups   []string `json:"groups"`
	Pending  []string `json:"pending"`
	NextSeq  uint64   `json:"next_seq"`
	NextPrev string   `json:"next_prev"`
}

// GroupsResult answers groups: every group (GroupInfo, sorted by name) at
// roster version RosterVersion and ledger position LSeq.
type GroupsResult struct {
	RosterVersion uint64      `json:"roster_version"`
	LSeq          uint64      `json:"lseq"`
	GroupsCreate  string      `json:"groups_create"` // effective policy: members | admins
	CanCreate     bool        `json:"can_create"`    // the caller may create a group
	Groups        []GroupInfo `json:"groups"`
	Self          GroupsSelf  `json:"self"`
}

// SelfOf fills GroupsSelf for user.
func (s *GroupState) SelfOf(user string) GroupsSelf {
	seq, prev := s.Head(user).Next()
	g, p := s.GroupsOf(user), s.PendingOf(user)
	if g == nil {
		g = []string{}
	}
	if p == nil {
		p = []string{}
	}
	return GroupsSelf{User: user, Groups: g, Pending: p, NextSeq: seq, NextPrev: prev}
}

// Result builds the groups answer for user.
func (s *GroupState) Result(user string) GroupsResult {
	return GroupsResult{RosterVersion: s.body.Version, LSeq: s.lseq,
		GroupsCreate: s.body.Policy.EffectiveGroupsCreate(), CanCreate: s.CanCreate(user),
		Groups: s.Groups(), Self: s.SelfOf(user)}
}

// GroupLedgerArgs fetches ledger entries with LSeq > AfterLSeq.
type GroupLedgerArgs struct {
	AfterLSeq uint64 `json:"after_lseq,omitempty"`
}

// GroupLedgerResult answers group_ledger: entries in ascending LSeq, at most
// MaxLedgerFetch (More = ask again from the last LSeq). Head is the ledger's
// last LSeq. Entries of users no longer in the roster head are purged.
type GroupLedgerResult struct {
	Entries []LedgerEntry `json:"entries"`
	Head    uint64        `json:"head"`
	More    bool          `json:"more,omitempty"`
}

// GroupStatementArgs carries one app-signed group statement.
type GroupStatementArgs struct {
	Statement SignedGroupStatement `json:"statement"`
}

// GroupStatementResult answers group_statement: the entry's LSeq and the
// state it produced (GroupState*).
type GroupStatementResult struct {
	LSeq   uint64 `json:"lseq"`
	Type   string `json:"type"`
	Group  string `json:"group"`
	User   string `json:"user"`
	Member string `json:"member,omitempty"` // group_approve: the requester
	State  string `json:"state"`
}

// GroupEvent is the data of the group event.
type GroupEvent struct {
	LSeq   uint64 `json:"lseq,omitempty"`
	Type   string `json:"type"`
	Group  string `json:"group,omitempty"`
	User   string `json:"user,omitempty"`
	Member string `json:"member,omitempty"`
	State  string `json:"state,omitempty"`
}
