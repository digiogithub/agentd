package proto

// Typed approval transport (contract docs/design/api/approvals.md, story
// SEN-US-0099). A session submits an opaque envelope (an approval request
// built and signed by an external broker); the owner's app shows it and
// answers with an opaque response, which the daemon hands back to the
// requester. The daemon never parses, judges or keeps the envelope beyond the
// record's life and never types anything into a terminal.

// FeatureApproval (info.features): the daemon serves the approval_* ops.
const FeatureApproval = "approval"

// Ops of the approval transport.
const (
	OpApprovalSubmit = "approval_submit" // ApprovalSubmitArgs → Approval
	OpApprovalWait   = "approval_wait"   // ApprovalWaitArgs → Approval
	OpApprovalCancel = "approval_cancel" // ApprovalIDArgs → Approval
	OpApprovals      = "approvals"       // ApprovalsArgs → ApprovalsResult
	OpApprovalAnswer = "approval_answer" // ApprovalAnswerArgs → Approval
)

// EvApprovalChanged is published on submit and on every state change;
// session = the requester. Data ApprovalChangedData (never the envelope or
// the response).
const EvApprovalChanged = "approval.changed"

// Approval states.
const (
	ApprovalPending   = "pending"
	ApprovalAnswered  = "answered"
	ApprovalExpired   = "expired"
	ApprovalCancelled = "cancelled"
)

// Approval close reasons (Approval.Reason).
const (
	ApprovalReasonRequester      = "requester"
	ApprovalReasonSessionExited  = "session_exited"
	ApprovalReasonSessionRemoved = "session_removed"
	ApprovalReasonExpires        = "expires"
)

// PushApproval is the push reason of a new approval request.
const PushApproval = "approval"

// Approval limits.
const (
	MaxApprovalEnvelope   = 128 * 1024 // bytes
	MaxApprovalResponse   = 32 * 1024  // bytes
	MaxApprovalWaitMs     = 300000
	MaxApprovalTTLHours   = 24
	MaxApprovalPending    = 4  // pending records per session
	MaxApprovalSubmits    = 20 // submits per session per ApprovalSubmitWindow
	ApprovalSubmitWindowS = 600
	ApprovalKeepClosedS   = 600 // a closed record stays readable this long
)

// Approval is one record. Envelope and Response are JSON object texts carried
// as strings so their bytes are never re-encoded.
type Approval struct {
	ID string `json:"id"`
	// Requester is the session name or human:<user> (a local human: socket
	// or SSH, never a relay device). Session is set only for a session.
	Requester string `json:"requester"`
	Session   string `json:"session,omitempty"`
	State     string `json:"state"`
	Envelope  string `json:"envelope,omitempty"`
	Response  string `json:"response,omitempty"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
	ClosedAt  string `json:"closed_at,omitempty"`
	Reason    string `json:"reason,omitempty"`
	By        string `json:"by,omitempty"`
}

// ApprovalSubmitArgs creates a record (sessions and local humans; never relay
// devices). WaitMs (0..300000)
// blocks until it closes or the wait ends.
type ApprovalSubmitArgs struct {
	ID        string `json:"id"`
	Envelope  string `json:"envelope"`
	ExpiresAt string `json:"expires_at"`
	WaitMs    int    `json:"wait_ms,omitempty"`
}

// ApprovalWaitArgs long-polls a record; WaitMs 0 = get.
type ApprovalWaitArgs struct {
	ID     string `json:"id"`
	WaitMs int    `json:"wait_ms,omitempty"`
}

// ApprovalIDArgs names one record.
type ApprovalIDArgs struct {
	ID string `json:"id"`
}

// ApprovalsArgs lists records; States empty = pending only.
type ApprovalsArgs struct {
	States      []string `json:"states,omitempty"`
	SinceDigest string   `json:"since_digest,omitempty"`
}

// ApprovalsResult lists records oldest first, with their envelopes and never
// their responses.
type ApprovalsResult struct {
	Approvals   []Approval `json:"approvals"`
	Digest      string     `json:"digest"`
	NotModified bool       `json:"not_modified,omitempty"`
}

// ApprovalAnswerArgs delivers the app's response to a pending record.
type ApprovalAnswerArgs struct {
	ID       string `json:"id"`
	Response string `json:"response"`
}

// ApprovalChangedData is the data of EvApprovalChanged.
type ApprovalChangedData struct {
	ID        string `json:"id"`
	Requester string `json:"requester"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
}

// BoardApproval is a pending approval in BoardResult.Approvals (no envelope).
type BoardApproval struct {
	ID        string `json:"id"`
	Requester string `json:"requester"`
	Session   string `json:"session,omitempty"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
}
