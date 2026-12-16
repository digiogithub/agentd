package team

import (
	"encoding/json"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

// Wire types of the member daemon ⇄ agentd-hub protocol (design §8). Each hub
// stream speaks newline JSON like the daemon socket ({"op","args"} →
// {"ok","data"|"error","code"}, proto codes). Data only: no behaviour here.

// ProtocolVersion is the hub protocol version carried by hello.
const ProtocolVersion = 1

// Hub ops.
const (
	OpHello           = "hello"
	OpSubscribe       = "subscribe"
	OpPost            = "post"
	OpAck             = "ack"
	OpAsk             = "ask"
	OpAskAnswer       = "ask_answer"
	OpAskConfirm      = "ask_confirm"
	OpAskCancel       = "ask_cancel"
	OpAsks            = "asks"
	OpJoin            = "join"
	OpLeave           = "leave"
	OpPublish         = "publish"
	OpBoard           = "board"
	OpAgents          = "agents"
	OpLeaseAcquire    = "lease_acquire"
	OpLeaseAcquireAll = "lease_acquire_all"
	OpLeaseRenew      = "lease_renew"
	OpLeaseRelease    = "lease_release"
	OpLeaseRespond    = "lease_respond"
	OpLeases          = "leases"
	OpLeaseForce      = "lease_force"
	OpInvite          = "invite"
	OpPending         = "pending"
	OpRosterPropose   = "roster_propose"
	OpDeviceAdd       = "device_add"
	OpDocGet          = "doc_get"
	OpDocSet          = "doc_set"
	// OpPendingMsgs lists the caller's unacked msg copies (pinned by
	// implementation: daemons call it after hello and after a resync).
	OpPendingMsgs = "pending_msgs"
)

// Hub event kinds (§8.1).
const (
	EventRoster         = "roster"
	EventMsg            = "msg"
	EventAskCreated     = "ask.created"
	EventAskAnswered    = "ask.answered"
	EventAskConfirmed   = "ask.confirmed"
	EventAskCancelled   = "ask.cancelled"
	EventAskExpired     = "ask.expired"
	EventLeaseGranted   = "lease.granted"
	EventLeaseQueued    = "lease.queued"
	EventLeaseRequested = "lease.requested"
	EventLeaseReleased  = "lease.released"
	EventLeaseExpired   = "lease.expired"
	EventLeaseForced    = "lease.forced"
	EventBoardChanged   = "board.changed"
	EventMemberChanged  = "member.changed"
	EventLoopPaused     = "loop.paused" // pinned by implementation: loop guard tripped (both owners)
	EventResync         = "resync"
	EventHeartbeat      = "heartbeat"
	EventBye            = "bye"
)

// Agent caps (§11). CapRead is always implied.
const (
	CapRead      = "read"
	CapPost      = "post"
	CapDirect    = "direct"
	CapAsk       = "ask"
	CapResources = "resources"
	CapBoard     = "board"
)

// AllCaps lists every cap; DefaultCaps are granted when a join names none.
var (
	AllCaps     = []string{CapRead, CapPost, CapDirect, CapAsk, CapResources, CapBoard}
	DefaultCaps = []string{CapPost, CapBoard}
)

// ValidCap reports whether c is a known cap.
func ValidCap(c string) bool {
	for _, k := range AllCaps {
		if k == c {
			return true
		}
	}
	return false
}

// Delivery modes of a joined session.
const (
	DeliveryMentions = "mentions" // default
	DeliveryDigest   = "digest"
	DeliveryAll      = "all"
)

// Outbound modes of a joined session.
const (
	OutboundAuto   = "auto" // default
	OutboundReview = "review"
)

// Ask states (§10).
const (
	AskPendingOwnerPre = "pending_owner_pre"
	AskPendingReviewer = "pending_reviewer"
	AskPendingOwner    = "pending_owner"
	AskConfirmed       = "confirmed"
	AskRejected        = "rejected"
	AskExpired         = "expired"
	AskCancelled       = "cancelled"
)

// AskOpen reports whether an ask in state s may still change.
func AskOpen(s string) bool {
	return s == AskPendingOwnerPre || s == AskPendingReviewer || s == AskPendingOwner
}

// Roles in op asks.
const (
	AskRoleReviewer = "reviewer"
	AskRoleOwner    = "owner"
	AskRoleAgent    = "agent"
)

// Lease answers of a holder asked to give a resource up.
const (
	LeaseAnswerRelease = "release"
	LeaseAnswerETA     = "eta"
	LeaseAnswerRefuse  = "refuse"
)

// Lease access modes on rw resources (Mode of lease_acquire).
const (
	LeaseRead  = "read"
	LeaseWrite = "write"
)

// Message kinds of op post.
const MsgKind = "msg"

// Limits (§10, §12, §14). Hub-enforced, daemon-checked.
const (
	MaxMsgBytes           = 16384 // default policy.max_msg_bytes
	PostsPerMinuteSession = 30
	PostsPerMinuteUser    = 300
	AsksPerAgentHour      = 10
	AsksPerReviewerDay    = 20 // from one owner
	MaxLeasesPerSession   = 8
	MaxAskOptions         = 8
	MaxAskOptionRunes     = 80
	MaxSubjectRunes       = 200
	LoopGuardMessages     = 20 // between the same two sessions within LoopGuardWindow
	LoopGuardWindow       = 10 * time.Minute
	LoopGuardPause        = 10 * time.Minute
	EventRing             = 4096
	GIDDedupeWindow       = 24 * time.Hour
	OutboxTTL             = 24 * time.Hour
	OutboxBackoffMin      = 2 * time.Second
	OutboxBackoffMax      = 5 * time.Minute
	DefaultAskTTL         = 24 * time.Hour
	DefaultRetention      = 30 * 24 * time.Hour
	DefaultDigestInterval = 30 * time.Minute
	LeaseTunnelGrace      = 60 * time.Second
	LeaseRespondTimeout   = 10 * time.Minute
	BoardDebounce         = time.Second
	MaxLiveInvites        = 3
	InviteFailBurn        = 5
	PairFailLimit         = 20
	PairFailWindow        = 10 * time.Minute
	AuditMaxBytes         = 20 << 20
	MaxPendingFetch       = 500 // msgs per pending_msgs answer
	MaxJoinedSessions     = 256 // per user on the hub
	MaxGIDLen             = 128
)

// RosterUpdate carries a roster version. Body is the B64 of the exact body
// bytes: JSON re-encoding (encoding/json compacts json.RawMessage) would change
// the bytes the statement's body hash covers.
type RosterUpdate struct {
	Statement SignedRoster `json:"statement"`
	Body      string       `json:"body"`
}

// HelloArgs opens a hub stream.
type HelloArgs struct {
	V             int    `json:"v"`
	RosterVersion uint64 `json:"roster_version"`
}

// HelloResult answers hello. Rosters holds every version after the caller's,
// in order (a chain refuses gaps); More is set when the answer was cut to keep
// the line small: ask again with the last version received. Roster is the last
// element of Rosters (nil when none), for clients one version behind.
type HelloResult struct {
	V       int            `json:"v"`
	User    string         `json:"user,omitempty"` // the caller as the hub sees it
	Pending bool           `json:"pending,omitempty"`
	Roster  *RosterUpdate  `json:"roster,omitempty"`
	Rosters []RosterUpdate `json:"rosters,omitempty"`
	More    bool           `json:"more,omitempty"`
	Epoch   string         `json:"epoch"`
	Seq     uint64         `json:"seq"`
}

// SubscribeArgs starts the event stream (since_seq requires epoch).
type SubscribeArgs struct {
	SinceSeq uint64 `json:"since_seq,omitempty"`
	Epoch    string `json:"epoch,omitempty"`
}

// SubscribeResult is the first line of the stream.
type SubscribeResult struct {
	Epoch string `json:"epoch"`
	Seq   uint64 `json:"seq"`
}

// Event is one line of the hub event stream.
type Event struct {
	Seq   uint64          `json:"seq"`
	Epoch string          `json:"epoch"`
	Time  time.Time       `json:"time"`
	Kind  string          `json:"kind"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// PostArgs posts a message. From is a session of the caller; To a
// team-relative target ("#backend", "@beto", "beto/claude@api"); GID the
// client id the hub dedupes on.
type PostArgs struct {
	GID     string `json:"gid"`
	From    string `json:"from"`
	To      string `json:"to"`
	Kind    string `json:"kind"` // MsgKind
	Subject string `json:"subject,omitempty"`
	Body    string `json:"body"`
	ReplyTo string `json:"reply_to,omitempty"` // gid of the message answered
}

// PostResult answers post.
type PostResult struct {
	GID string `json:"gid"`
	Seq uint64 `json:"seq"`
}

// AckArgs acknowledges delivered msg events (they leave the user's queue).
// Seqs are MsgEvent.Seq values (the per-copy queue sequence, not event seqs).
type AckArgs struct {
	Seqs []uint64 `json:"seqs"`
}

// AckResult answers ack: how many copies left the queue.
type AckResult struct {
	Acked int `json:"acked"`
}

// PendingMsgsArgs fetches the caller's unacked copies with Seq > AfterSeq.
type PendingMsgsArgs struct {
	AfterSeq uint64 `json:"after_seq,omitempty"`
}

// PendingMsgsResult answers pending_msgs, oldest first; More = ask again
// with the last Seq received.
type PendingMsgsResult struct {
	Msgs []MsgEvent `json:"msgs"`
	More bool       `json:"more,omitempty"`
}

// JoinResult answers join and leave: the session's membership as the hub
// recorded it (Channels empty after a full leave).
type JoinResult struct {
	Session  string   `json:"session"`
	Channels []string `json:"channels"`
	Caps     []string `json:"caps"`
	Delivery string   `json:"delivery,omitempty"`
	Group    string   `json:"group,omitempty"` // design §18.7
}

// LoopPausedEvent is the data of loop.paused: traffic between two sessions
// (origin addresses) is paused until Until (RFC 3339).
type LoopPausedEvent struct {
	A     string `json:"a"`
	B     string `json:"b"`
	Until string `json:"until"`
}

// MsgEvent is the data of a msg event (one copy for one recipient). From is
// the origin address (team:<team>/<user>/<session>); To the target as posted
// ("#backend", "@beto", "beto/claude@db"); Channel is set for channel posts;
// Session is the recipient session ("" for a person); GID is the hub's global
// id ("h<epoch>-<seq>"); Seq the copy's queue sequence (ack it); ReplyTo the
// client gid of the message answered (the original sender's own id), set only
// when the hub could map it.
type MsgEvent struct {
	Seq     uint64    `json:"seq"`
	GID     string    `json:"gid"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Channel string    `json:"channel,omitempty"`
	Session string    `json:"session,omitempty"` // local recipient session, when one
	Kind    string    `json:"kind"`
	Subject string    `json:"subject,omitempty"`
	Body    string    `json:"body"`
	ReplyTo string    `json:"reply_to,omitempty"`
	Time    time.Time `json:"time"`
}

// AskArgs creates a cross ask; To is "@user" or "area:<area>".
type AskArgs struct {
	GID      string   `json:"gid"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
	Task     string   `json:"task,omitempty"`
}

// AskResult answers ask.
type AskResult struct {
	Ask       string   `json:"ask"`
	QHash     string   `json:"qhash"`
	Reviewers []string `json:"reviewers"`
	State     string   `json:"state,omitempty"`
	Expires   string   `json:"expires,omitempty"` // pinned by implementation
}

// AskAnswerArgs carries a reviewer's app-signed review and its text.
type AskAnswerArgs struct {
	Ask    string       `json:"ask"`
	Review SignedReview `json:"review"`
	Text   string       `json:"text"`
}

// AskConfirmArgs carries the owner's app-signed confirmation and text.
type AskConfirmArgs struct {
	Ask     string        `json:"ask"`
	Confirm SignedConfirm `json:"confirm"`
	Text    string        `json:"text,omitempty"`
}

// AskCancelArgs cancels an open ask.
type AskCancelArgs struct {
	Ask string `json:"ask"`
}

// AsksArgs lists asks by the caller's role, optionally one state. Pinned by
// implementation: Session narrows role agent (and owner) to one asking
// session of the caller, Ask fetches one ask by id.
type AsksArgs struct {
	Role    string `json:"role"`
	State   string `json:"state,omitempty"`
	Session string `json:"session,omitempty"`
	Ask     string `json:"ask,omitempty"`
}

// AskInfo is a stored ask. The embedded AskStatement holds every field the
// qhash is recomputed from (Owner is the asking agent's user).
type AskInfo struct {
	AskStatement
	Owner       string         `json:"owner"`
	QHash       string         `json:"qhash"`
	State       string         `json:"state"`
	Reviewers   []string       `json:"reviewers"`
	Expires     string         `json:"expires"`
	Pre         *SignedConfirm `json:"pre,omitempty"`      // owner_first pre-approval
	PreText     string         `json:"pre_text,omitempty"` // pinned by implementation: the pre-approval note
	Review      *SignedReview  `json:"review,omitempty"`
	ReviewText  string         `json:"review_text,omitempty"`
	Confirm     *SignedConfirm `json:"confirm,omitempty"`
	ConfirmText string         `json:"confirm_text,omitempty"`
}

// AsksResult answers asks.
type AsksResult struct {
	Asks []AskInfo `json:"asks"`
}

// AskEvent is the data of the ask.* events (fetch the ask with op asks).
type AskEvent struct {
	Ask   string `json:"ask"`
	State string `json:"state"`
	From  string `json:"from,omitempty"`
	Owner string `json:"owner,omitempty"`
}

// JoinArgs records a session's channels and caps on the hub.
type JoinArgs struct {
	Session  string   `json:"session"`
	Channels []string `json:"channels"`
	Caps     []string `json:"caps"`
	Delivery string   `json:"delivery,omitempty"`
	// Group is the one group the session joins ("" = none: team-wide
	// channels only); design §18.7.
	Group string `json:"group,omitempty"`
}

// LeaveArgs removes a session from some (none = every) channel.
type LeaveArgs struct {
	Session  string   `json:"session"`
	Channels []string `json:"channels,omitempty"`
}

// BoardSession is one session row of the team board (no preview, cwd, title
// or screen text ever).
type BoardSession struct {
	Name      string           `json:"name"`
	Status    string           `json:"status"`
	Attention bool             `json:"attention"`
	Turn      uint64           `json:"turn"`
	Tasks     []proto.Task     `json:"tasks"`
	Counts    proto.TaskCounts `json:"counts"`
	// Channels and UpdatedAt are filled by the hub in a board answer
	// (the channels the session joined that the viewer may see; RFC 3339).
	// Ignored on publish. Pinned by implementation (AGED-US-0060).
	Channels  []string `json:"channels,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
	// Group is the session's group, filled by the hub from the join record
	// (design §18.8); ignored on publish.
	Group string `json:"group,omitempty"`
}

// PublishResult answers publish: how many sessions were accepted (joined
// with cap board); the others are ignored.
type PublishResult struct {
	Accepted int `json:"accepted"`
}

// PublishArgs is the board feed of the caller's joined sessions with cap board.
type PublishArgs struct {
	Sessions []BoardSession `json:"sessions"`
}

// BoardArgs asks for the team board.
type BoardArgs struct {
	SinceDigest string `json:"since_digest,omitempty"`
	// Scope (groups | team, "" = groups) and Group filter the rows (design
	// §18.8, BoardQuery).
	Scope string `json:"scope,omitempty"`
	Group string `json:"group,omitempty"`
}

// BoardMember is one person on the board.
type BoardMember struct {
	User     string         `json:"user"`
	Display  string         `json:"display,omitempty"`
	Sessions []BoardSession `json:"sessions"`
}

// BoardAsk is one ask on the board.
type BoardAsk struct {
	Ask   string `json:"ask"`
	From  string `json:"from"`
	To    string `json:"to"`
	State string `json:"state"`
	AgeS  int64  `json:"age"` // seconds since creation
}

// BoardLease is one resource on the board.
type BoardLease struct {
	Resource string        `json:"resource"`
	Holder   *LeaseHolder  `json:"holder,omitempty"`
	Queue    []LeaseHolder `json:"queue,omitempty"`
	Expires  string        `json:"expires,omitempty"`
}

// BoardResult answers board.
type BoardResult struct {
	// Scope and Group echo the query (Scope "groups" by default); Groups
	// lists the viewer's groups (design §18.8). Omitted by hubs without groups.
	Scope       string        `json:"scope,omitempty"`
	Group       string        `json:"group,omitempty"`
	Groups      []string      `json:"groups,omitempty"`
	Members     []BoardMember `json:"members"`
	Asks        []BoardAsk    `json:"asks"`
	Leases      []BoardLease  `json:"leases"`
	Digest      string        `json:"digest"`
	NotModified bool          `json:"not_modified,omitempty"`
}

// BoardChangedEvent is the data of board.changed.
type BoardChangedEvent struct {
	Digest string `json:"digest"`
}

// LeaseHolder names a holder or a waiter.
type LeaseHolder struct {
	User    string `json:"user"`
	Session string `json:"session"`
}

// LeaseAcquireArgs asks for a lease. Duration <= the resource's max_lease
// (empty = max_lease, pinned by implementation).
type LeaseAcquireArgs struct {
	Session  string `json:"session"`
	Resource string `json:"resource"`
	Mode     string `json:"mode,omitempty"` // LeaseRead | LeaseWrite on rw resources
	Purpose  string `json:"purpose"`
	Duration string `json:"duration"`
}

// LeaseAcquireAllArgs asks for several leases, all or none: every lease is
// granted at once, or every request queues as one group (pinned by
// implementation). Resources[].Session is ignored.
type LeaseAcquireAllArgs struct {
	Session   string             `json:"session"`
	Resources []LeaseAcquireArgs `json:"resources"`
}

// LeaseAcquireResult is a grant (Lease, Token, Expires) or a queue position.
// Token is the per-resource fencing token, never reused. Pinned by
// implementation: a queued request also carries its Lease id (the same id is
// granted later, or withdrawn with lease_release), Resource and Mode are
// always set, Holder is the oldest conflicting holder and ETA its eta answer.
type LeaseAcquireResult struct {
	Lease    string       `json:"lease,omitempty"`
	Resource string       `json:"resource,omitempty"`
	Mode     string       `json:"mode,omitempty"`
	Token    uint64       `json:"token,omitempty"`
	Expires  string       `json:"expires,omitempty"`
	Queued   bool         `json:"queued,omitempty"`
	Position int          `json:"position,omitempty"`
	Holder   *LeaseHolder `json:"holder,omitempty"`
	ETA      string       `json:"eta,omitempty"`
}

// LeaseAcquireAllResult answers lease_acquire_all.
type LeaseAcquireAllResult struct {
	Leases []LeaseAcquireResult `json:"leases,omitempty"`
	Queued bool                 `json:"queued,omitempty"`
}

// LeaseRef names a lease (lease_renew, lease_release). Pinned by
// implementation: Session, when set, must be the lease's session (the member
// daemon sets it for agent callers); Duration is lease_renew's new duration
// (empty = the lease's own).
type LeaseRef struct {
	Lease    string `json:"lease"`
	Session  string `json:"session,omitempty"`
	Duration string `json:"duration,omitempty"`
}

// LeaseStateResult answers lease_release, lease_respond and lease_force
// (pinned by implementation): the lease's state afterwards.
type LeaseStateResult struct {
	Lease    string `json:"lease"`
	Resource string `json:"resource"`
	State    string `json:"state"`
}

// LeaseRespondArgs is a holder's closed-choice answer to lease.requested.
type LeaseRespondArgs struct {
	Lease      string `json:"lease"`
	Session    string `json:"session,omitempty"` // as LeaseRef.Session
	Answer     string `json:"answer"`            // release | eta | refuse
	ETAMinutes int    `json:"eta_minutes,omitempty"`
}

// LeasesArgs lists leases (one resource or all).
type LeasesArgs struct {
	Resource string `json:"resource,omitempty"`
}

// LeaseInfo is a lease as listed. Pinned by implementation: RequestedBy is
// the first waiter the holder was asked to make room for (lease.requested),
// Answer / ETA the holder's answer.
type LeaseInfo struct {
	Lease       string       `json:"lease"`
	Resource    string       `json:"resource"`
	Mode        string       `json:"mode,omitempty"`
	Holder      LeaseHolder  `json:"holder"`
	Token       uint64       `json:"token"`
	Purpose     string       `json:"purpose,omitempty"`
	Expires     string       `json:"expires"`
	RequestedBy *LeaseHolder `json:"requested_by,omitempty"`
	Answer      string       `json:"answer,omitempty"`
	ETA         string       `json:"eta,omitempty"`
	// RequestedAt is when the current request against this lease was made
	// (RFC3339); Escalated is the cause of the last escalation (refused,
	// unanswered, eta_passed) and EscalatedAt its time. All empty when none.
	RequestedAt string `json:"requested_at,omitempty"`
	Escalated   string `json:"escalated,omitempty"`
	EscalatedAt string `json:"escalated_at,omitempty"`
}

// LeasesResult answers leases.
type LeasesResult struct {
	Leases []LeaseInfo  `json:"leases"`
	Queues []LeaseQueue `json:"queues"`
}

// LeaseQueue is a waiting request as listed (position 1 = next). Pinned by
// implementation: Lease is the request's id.
type LeaseQueue struct {
	Lease    string      `json:"lease,omitempty"`
	Resource string      `json:"resource"`
	Position int         `json:"position"`
	Mode     string      `json:"mode,omitempty"`
	Holder   LeaseHolder `json:"holder"`
	Purpose  string      `json:"purpose,omitempty"`
	Since    string      `json:"since"`
}

// LeaseForceArgs carries an app-signed force_release statement.
type LeaseForceArgs struct {
	Release SignedForceRelease `json:"release"`
}

// LeaseEvent is the data of the lease.* events. Pinned by implementation:
// Holder is the lease's holder (lease.requested: the holder asked to make
// room; By the waiter), Session the holder's or the requester's session the
// event is about, State the lease state afterwards, Position the queue
// position (lease.queued), ETA the holder's eta answer.
type LeaseEvent struct {
	Resource string       `json:"resource"`
	Lease    string       `json:"lease,omitempty"`
	Session  string       `json:"session,omitempty"` // the caller's session concerned
	Holder   *LeaseHolder `json:"holder,omitempty"`
	By       *LeaseHolder `json:"by,omitempty"`
	Purpose  string       `json:"purpose,omitempty"`
	Priority string       `json:"priority,omitempty"`
	Reason   string       `json:"reason,omitempty"` // e.g. "deadlock"
	Mode     string       `json:"mode,omitempty"`
	State    string       `json:"state,omitempty"`
	Token    uint64       `json:"token,omitempty"`
	Expires  string       `json:"expires,omitempty"`
	Position int          `json:"position,omitempty"`
	ETA      string       `json:"eta,omitempty"`
}

// LeaseReasonDeadlock marks a lease.requested sent for a wait-for cycle.
const LeaseReasonDeadlock = "deadlock"

// InviteArgs asks the hub for a member invite.
type InviteArgs struct {
	Role string `json:"role,omitempty"`
	TTL  string `json:"ttl,omitempty"`
}

// InviteResult answers invite.
type InviteResult struct {
	ID      string `json:"id"`
	Link    string `json:"link"`
	Expires string `json:"expires"`
}

// PendingDevice is a device key registered with device_add, waiting for a roster.
type PendingDevice struct {
	User  string `json:"user,omitempty"`
	KID   string `json:"kid"`
	Pub   string `json:"pub"`
	Name  string `json:"name,omitempty"`
	HW    bool   `json:"hw"`
	Level string `json:"level,omitempty"`
	Since string `json:"since,omitempty"`
}

// PendingMember is a daemon that redeemed an invite and waits for a roster.
type PendingMember struct {
	User      string          `json:"user"`
	Display   string          `json:"display,omitempty"`
	HostLabel string          `json:"host_label,omitempty"`
	Platform  string          `json:"platform,omitempty"`
	Role      string          `json:"role,omitempty"`
	HostKey   string          `json:"host_key"`
	Devices   []PendingDevice `json:"devices,omitempty"`
	Since     string          `json:"since"`
}

// PendingResult answers pending. Members[].Devices are the pending devices of
// that member's user; Devices lists every pending device (also those added
// by existing members).
type PendingResult struct {
	Members []PendingMember `json:"members"`
	Devices []PendingDevice `json:"devices"`
}

// RosterProposeArgs carries an app-signed roster version.
type RosterProposeArgs struct {
	Roster RosterUpdate `json:"roster"`
}

// RosterProposeResult answers roster_propose.
type RosterProposeResult struct {
	Version uint64 `json:"version"`
}

// DeviceAddArgs registers an app's device key as pending.
type DeviceAddArgs struct {
	Pub   string `json:"pub"`
	Name  string `json:"name,omitempty"`
	HW    bool   `json:"hw"`
	Level string `json:"level,omitempty"`
}

// DeviceAddResult answers device_add.
type DeviceAddResult struct {
	KID   string `json:"kid"`
	State string `json:"state"` // "pending" or "active" (already in the roster)
}

// DocGetArgs / DocSetArgs mirror the daemon's docs in the team namespace.
type DocGetArgs struct {
	Name string `json:"name"`
}

// DocGetResult answers doc_get (never written = null, 0).
type DocGetResult struct {
	Value   json.RawMessage `json:"value"`
	Version uint64          `json:"version"`
}

// DocSetArgs writes a document (optimistic on Version).
type DocSetArgs struct {
	Name    string          `json:"name"`
	Value   json.RawMessage `json:"value"`
	Version uint64          `json:"version"`
}

// DocSetResult answers doc_set.
type DocSetResult struct {
	Version uint64 `json:"version"`
}

// MemberChangedEvent is the data of member.changed.
// Pending marks a change of the pending lists (a daemon redeemed an invite,
// or Device was registered with device_add): sent to admins only.
type MemberChangedEvent struct {
	User    string `json:"user"`
	Removed bool   `json:"removed,omitempty"`
	Pending bool   `json:"pending,omitempty"`
	Device  string `json:"device,omitempty"` // kid
}

// ResyncEvent is the data of resync.
type ResyncEvent struct {
	Reason string `json:"reason"`
}

// AgentsArgs asks for the agents (joined sessions) the caller may see.
// Pinned by implementation (AGED-US-0078).
type AgentsArgs struct{}

// AgentInfo is one joined session of a team member (any caps, not only
// board). Status, Attention and UpdatedAt come from the session's board row
// when it publishes one. Never preview, cwd, title or screen text.
type AgentInfo struct {
	User      string   `json:"user"`
	Display   string   `json:"display,omitempty"`
	Session   string   `json:"session"`
	Address   string   `json:"address"` // team:<team>/<user>/<session>
	Channels  []string `json:"channels"`
	Caps      []string `json:"caps"`
	Group     string   `json:"group,omitempty"`
	Status    string   `json:"status,omitempty"`
	Attention bool     `json:"attention,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
}

// AgentsResult answers agents, sorted by user then session.
type AgentsResult struct {
	Agents []AgentInfo `json:"agents"`
}
