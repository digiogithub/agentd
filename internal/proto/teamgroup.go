package proto

import "encoding/json"

// Team groups, member daemon side (design docs/design/team-channels.md §18,
// epic AGED-EP-0009). proto stays free of the team package: signed group
// statements and ledger entries travel as raw JSON (team.SignedGroupStatement,
// team.LedgerEntry) and are passed through unchanged; the group listing is
// mirrored here field by field (team.GroupsResult).

// Team group ops. Humans only (socket humans; owner relay devices with scope
// >= operate that are not limited to some sessions); a session is forbidden.
const (
	OpTeamGroups         = "team_groups"          // TeamGroupsArgs → TeamGroupsResult
	OpTeamGroupStatement = "team_group_statement" // TeamGroupStatementArgs → TeamGroupStatementResult
	OpTeamGroupLedger    = "team_group_ledger"    // TeamGroupLedgerArgs → TeamGroupLedgerResult
)

// EvTeamGroup is the team.group bus event (humans only, no session):
// TeamGroupEventData.
const EvTeamGroup = "team.group"

// PushTeamGroupRequest is the push reason sent to a group's approvers when a
// join request waits for them ([push] on; not in the default list).
const PushTeamGroupRequest = "team_group_request"

// Team group statement types (TeamGroupStatement.type).
const (
	TeamGroupCreate  = "group_create"
	TeamGroupJoin    = "group_join"
	TeamGroupLeave   = "group_leave"
	TeamGroupApprove = "group_approve"
)

// Team group join modes.
const (
	TeamGroupJoinOpen     = "open"
	TeamGroupJoinApproval = "approval"
	TeamGroupJoinClosed   = "closed"
)

// States a group statement produces (TeamGroupStatementResult.state,
// TeamGroupEventData.state).
const (
	TeamGroupStateCreated   = "created"
	TeamGroupStateMember    = "member"
	TeamGroupStatePending   = "pending"
	TeamGroupStateLeft      = "left"
	TeamGroupStateWithdrawn = "withdrawn"
	TeamGroupStateDissolved = "dissolved"
	TeamGroupStateApproved  = "approved"
	TeamGroupStateDenied    = "denied"
)

// Team board scopes (TeamBoardArgs.scope).
const (
	TeamBoardScopeGroups = "groups" // default: the viewer's groups and own sessions
	TeamBoardScopeTeam   = "team"   // admins only: every session
)

// TeamGroupsArgs names the team ("" = the only linked team).
type TeamGroupsArgs struct {
	Team string `json:"team,omitempty"`
}

// TeamGroupRequest is an open join request of an approval group. Request is
// the hex SHA-256 of the requester's group_join statement (group_approve
// signs it).
type TeamGroupRequest struct {
	User    string `json:"user"`
	Request string `json:"request"`
	At      string `json:"at"`
	LSeq    uint64 `json:"lseq,omitempty"`
}

// TeamGroup is one effective group. Members include the owners; Channels
// are the group's implicit channel (named like the group) plus the roster
// channels of the group.
type TeamGroup struct {
	Name     string             `json:"name"`
	Display  string             `json:"display,omitempty"`
	Join     string             `json:"join"`   // open | approval | closed
	Source   string             `json:"source"` // roster | ledger
	Owners   []string           `json:"owners"`
	Members  []string           `json:"members"`
	Pending  []TeamGroupRequest `json:"pending"`
	Channels []string           `json:"channels"`
	// Pinned are the users the roster lists for the group (owners and
	// members): they cannot leave by statement. Empty for ledger groups.
	Pinned []string `json:"pinned"`
}

// TeamGroupSelf is the caller's (this daemon's team user's) part: groups it
// is a member of, groups it asked to join, and the seq/prev its next signed
// group statement must carry.
type TeamGroupSelf struct {
	User     string   `json:"user"`
	Groups   []string `json:"groups"`
	Pending  []string `json:"pending"`
	NextSeq  uint64   `json:"next_seq"`
	NextPrev string   `json:"next_prev"`
}

// TeamGroupsResult answers team_groups.
type TeamGroupsResult struct {
	Team          string        `json:"team"`
	RosterVersion uint64        `json:"roster_version"`
	LSeq          uint64        `json:"lseq"`
	GroupsCreate  string        `json:"groups_create"` // members | admins
	CanCreate     bool          `json:"can_create"`
	Groups        []TeamGroup   `json:"groups"`
	Self          TeamGroupSelf `json:"self"`
}

// TeamGroupStatement is a signed group statement as on the wire: the
// statement fields plus kid and sig (team.SignedGroupStatement). Fields that
// do not belong to Type are omitted.
type TeamGroupStatement struct {
	Type     string `json:"type"`
	Team     string `json:"team"`
	User     string `json:"user"`
	Seq      uint64 `json:"seq"`
	Prev     string `json:"prev"`
	Roster   uint64 `json:"roster"`
	Group    string `json:"group"`
	Display  string `json:"display,omitempty"`
	Join     string `json:"join,omitempty"`
	Member   string `json:"member,omitempty"`
	Request  string `json:"request,omitempty"`
	Decision string `json:"decision,omitempty"`
	At       string `json:"at"`
	KID      string `json:"kid"`
	Sig      string `json:"sig"`
}

// TeamGroupStatementArgs carries an app-signed group statement
// (TeamGroupStatement / team.SignedGroupStatement as raw JSON).
type TeamGroupStatementArgs struct {
	Team      string          `json:"team,omitempty"`
	Statement json.RawMessage `json:"statement"`
}

// TeamGroupStatementResult answers team_group_statement.
type TeamGroupStatementResult struct {
	Team   string `json:"team"`
	LSeq   uint64 `json:"lseq"`
	Type   string `json:"type"`
	Group  string `json:"group"`
	User   string `json:"user"`
	Member string `json:"member,omitempty"`
	State  string `json:"state"`
}

// TeamGroupLedgerArgs fetches ledger entries after a position.
type TeamGroupLedgerArgs struct {
	Team      string `json:"team,omitempty"`
	AfterLSeq uint64 `json:"after_lseq,omitempty"`
}

// TeamGroupLedgerResult answers team_group_ledger: entries
// ({lseq} + TeamGroupStatement, raw) in ascending lseq, at most 1000.
type TeamGroupLedgerResult struct {
	Team    string            `json:"team"`
	Entries []json.RawMessage `json:"entries"`
	Head    uint64            `json:"head"`
	More    bool              `json:"more,omitempty"`
}

// TeamGroupEventData is the data of team.group. Type is a statement type, or
// "roster" when a roster version changed groups (no LSeq).
type TeamGroupEventData struct {
	Team   string `json:"team"`
	LSeq   uint64 `json:"lseq,omitempty"`
	Type   string `json:"type"`
	Group  string `json:"group,omitempty"`
	User   string `json:"user,omitempty"`
	Member string `json:"member,omitempty"`
	State  string `json:"state,omitempty"`
}
