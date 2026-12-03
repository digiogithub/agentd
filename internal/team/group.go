package team

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Team groups (design docs/design/team-channels.md §18, epic AGED-EP-0009).
//
// A group is declared by an admin in the roster (groups[]) or created by a
// member through the group ledger: member-signed statements (group_create,
// group_join, group_leave, group_approve) chained per user (seq, prev). The
// effective membership is FoldGroups(roster head, ledger).

// Group statement types.
const (
	TypeGroupCreate  = "group_create"
	TypeGroupJoin    = "group_join"
	TypeGroupLeave   = "group_leave"
	TypeGroupApprove = "group_approve"
)

// Group join modes (roster groups[].join and group_create's join).
const (
	JoinOpen     = "open"     // any eligible member joins at once (default)
	JoinApproval = "approval" // a join waits for an owner's (or admin's) group_approve
	JoinClosed   = "closed"   // only the roster's members; self-joins have no effect
)

// group_approve decisions.
const (
	GroupDecisionApprove = "approve"
	GroupDecisionDeny    = "deny"
)

// Policy groups_create values.
const (
	GroupsCreateMembers = "members" // default: admins and members create groups
	GroupsCreateAdmins  = "admins"
)

// Group sources (GroupInfo.Source).
const (
	GroupSourceRoster = "roster"
	GroupSourceLedger = "ledger"
)

// Results of an accepted group statement (GroupStatementResult.State,
// GroupEvent.State).
const (
	GroupStateCreated   = "created"   // group_create: the group exists, the signer owns it
	GroupStateMember    = "member"    // group_join of an open group
	GroupStatePending   = "pending"   // group_join of an approval group: request open
	GroupStateLeft      = "left"      // group_leave of a member
	GroupStateWithdrawn = "withdrawn" // group_leave of a pending request
	GroupStateDissolved = "dissolved" // group_leave emptied a ledger group: it is gone
	GroupStateApproved  = "approved"  // group_approve approve: the requester is a member
	GroupStateDenied    = "denied"    // group_approve deny: the request is dropped
)

// Group limits.
const (
	MaxGroups            = 128 // per team, roster and ledger groups together
	MaxGroupsPerUser     = 32  // memberships plus pending requests of one user
	MaxGroupDisplay      = 128 // bytes
	MaxGroupStatementsHr = 30  // accepted ledger statements per user and hour (hub)
	MaxLedgerFetch       = 1000
	MaxLedgerEntries     = 65536 // per team on the hub
	GroupClockSkew       = 5 * time.Minute
	GroupMaxAge          = time.Hour // a new statement's at may be at most this old
)

// Group errors. Each maps to one proto code (GroupErrorCode).
var (
	// ErrLedgerStale: seq/prev are not the signer's chain head (conflict:
	// re-read team_groups and sign again).
	ErrLedgerStale = errors.New("team: group statement is not the next in the signer's chain")
	// ErrLedgerChain: a chain integrity failure found while folding (wrong
	// seq/prev, a signature that does not verify, a key of another user).
	ErrLedgerChain = errors.New("team: group ledger chain is broken")
	// ErrGroupNotFound: the group does not exist (not_found).
	ErrGroupNotFound = errors.New("team: no such group")
	// ErrGroupConflict: the statement has no effect in the current state
	// (conflict): name taken, already a member, not a member, membership set
	// by an admin, no such request.
	ErrGroupConflict = errors.New("team: group state conflict")
	// ErrGroupDenied: role, policy, join mode or approver refused (forbidden).
	ErrGroupDenied = errors.New("team: group operation not allowed")
	// ErrGroupLimit: a group limit would be exceeded (invalid).
	ErrGroupLimit = errors.New("team: group limit reached")
)

// GroupStatement is one member-signed group ledger statement. Kind selects
// the lines (canonical order):
//
//	group_create:  team user seq prev roster group display join at
//	group_join:    team user seq prev roster group at
//	group_leave:   team user seq prev roster group at
//	group_approve: team user seq prev roster group member request decision at
//
// User is the signer; Seq starts at 1 per user; Prev is the hex SHA-256 of
// the user's previous group statement ("-" for seq 1); Roster is the roster
// version the signer saw. Fields that do not belong to Kind must be empty.
type GroupStatement struct {
	Kind     string `json:"type"` // one of the Type* group constants
	Team     string `json:"team"`
	User     string `json:"user"`
	Seq      uint64 `json:"seq"`
	Prev     string `json:"prev"`
	Roster   uint64 `json:"roster"`
	Group    string `json:"group"`
	Display  string `json:"display,omitempty"`  // group_create
	Join     string `json:"join,omitempty"`     // group_create: open | approval | closed
	Member   string `json:"member,omitempty"`   // group_approve: the requester
	Request  string `json:"request,omitempty"`  // group_approve: hash of the requester's group_join
	Decision string `json:"decision,omitempty"` // group_approve: approve | deny
	At       string `json:"at"`
}

// Type implements Statement.
func (s GroupStatement) Type() string { return s.Kind }

// ValidGroupDisplay reports whether s fits a group display name.
func ValidGroupDisplay(s string) bool {
	return len(s) <= MaxGroupDisplay && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f })
}

// ValidJoinMode reports whether s is a join mode ("" is not).
func ValidJoinMode(s string) bool { return s == JoinOpen || s == JoinApproval || s == JoinClosed }

// Bytes implements Statement.
func (s GroupStatement) Bytes() ([]byte, error) {
	switch s.Kind {
	case TypeGroupCreate, TypeGroupJoin, TypeGroupLeave, TypeGroupApprove:
	default:
		return nil, fmt.Errorf("%w: group statement type %q", ErrBadStatement, s.Kind)
	}
	w := newBuilder(s.Kind)
	w.check(ValidName(s.Team), "team %q", s.Team)
	w.check(ValidUser(s.User), "user %q", s.User)
	w.check(s.Seq >= 1, "seq must be >= 1")
	w.check(s.Seq == 1 && s.Prev == GenesisPrev || s.Seq > 1 && validHash(s.Prev),
		"prev %q does not fit seq %d", s.Prev, s.Seq)
	w.check(s.Roster >= 1, "roster must be >= 1")
	w.check(ValidName(s.Group), "group %q", s.Group)
	create, approve := s.Kind == TypeGroupCreate, s.Kind == TypeGroupApprove
	if create {
		w.check(ValidGroupDisplay(s.Display), "display")
		w.check(ValidJoinMode(s.Join), "join %q", s.Join)
	} else {
		w.check(s.Display == "" && s.Join == "", "display/join only in group_create")
	}
	if approve {
		w.check(ValidUser(s.Member), "member %q", s.Member)
		w.check(validHash(s.Request), "request hash %q", s.Request)
		w.check(s.Decision == GroupDecisionApprove || s.Decision == GroupDecisionDeny, "decision %q", s.Decision)
	} else {
		w.check(s.Member == "" && s.Request == "" && s.Decision == "", "member/request/decision only in group_approve")
	}
	w.field("team", s.Team)
	w.field("user", s.User)
	w.field("seq", strconv.FormatUint(s.Seq, 10))
	w.field("prev", s.Prev)
	w.field("roster", strconv.FormatUint(s.Roster, 10))
	w.field("group", s.Group)
	if create {
		w.field("display", s.Display)
		w.field("join", s.Join)
	}
	if approve {
		w.field("member", s.Member)
		w.field("request", s.Request)
		w.field("decision", s.Decision)
	}
	w.time("at", s.At)
	return w.done()
}

// SignedGroupStatement is a group statement with its signature, as on the
// wire: the statement fields plus kid and sig in one flat object.
type SignedGroupStatement struct {
	GroupStatement
	Signature
}

// Verify checks the signature with resolve.
func (s SignedGroupStatement) Verify(resolve PubResolver) error {
	return VerifyStatement(s.GroupStatement, s.Signature, resolve)
}

// Hash is the hex SHA-256 of the statement bytes (the next statement's prev,
// a group_approve's request). "" when the statement is invalid.
func (s GroupStatement) Hash() string {
	h, err := StatementHash(s)
	if err != nil {
		return ""
	}
	return h
}

// LedgerEntry is one accepted group statement with its position in the
// team's ledger (LSeq, assigned by the hub: 1, 2, 3... in acceptance order).
type LedgerEntry struct {
	LSeq uint64 `json:"lseq"`
	SignedGroupStatement
}

// ChainHead is the last statement of one user's chain (Seq 0, Hash "" when
// the user has none).
type ChainHead struct {
	Seq  uint64 `json:"seq"`
	Hash string `json:"hash,omitempty"`
}

// Next returns the seq and prev the user's next statement must carry.
func (h ChainHead) Next() (uint64, string) {
	if h.Seq == 0 {
		return 1, GenesisPrev
	}
	return h.Seq + 1, h.Hash
}

// CheckFresh checks a new statement's time at acceptance: not older than
// GroupMaxAge, not more than GroupClockSkew in the future. Folding never
// checks it (old entries stay valid).
func (s GroupStatement) CheckFresh(now time.Time) error {
	at, err := ParseTime(s.At)
	if err != nil {
		return err
	}
	if at.After(now.Add(GroupClockSkew)) || at.Before(now.Add(-GroupMaxAge)) {
		return fmt.Errorf("%w: at %s is outside the accepted window", ErrBadStatement, s.At)
	}
	return nil
}
