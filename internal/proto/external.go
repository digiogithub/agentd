package proto

// External sessions (plan docs/plans/agentd/plans/external-sessions_plan.md):
// a process of the same user that agentd did not start (for example a Pando
// opened by hand) registers as a peer session. It gets a name and a token
// like a session started with run, has no terminal, and takes its mail
// itself (subscribe to mail.queued, then inbox): the daemon never types or
// prompts into it. It leaves when its process ends or on
// external_unregister.
//
// session_delivery switches the daemon's delivery off ("self") for any
// session, so a harness that reads its own mailbox (Pando started by
// agentd) does not get every message twice.

// FeatureExternal (info.features): the daemon serves external_register,
// external_unregister, external_status and session_delivery, and run takes
// delivery.
const FeatureExternal = "external"

// Ops of external sessions.
const (
	OpExternalRegister   = "external_register"   // ExternalRegisterArgs → ExternalRegisterResult
	OpExternalUnregister = "external_unregister" // ExternalUnregisterArgs → ExternalUnregisterResult
	OpExternalStatus     = "external_status"     // ExternalStatusArgs → ExternalStatusResult
	OpSessionDelivery    = "session_delivery"    // SessionDeliveryArgs → SessionDeliveryResult
)

// RunModeExternal is SessionInfo.Mode of an external session.
const RunModeExternal = "external"

// Delivery modes (SessionInfo.Delivery, RunArgs.Delivery, session_delivery).
const (
	// DeliveryDaemon: the daemon types queued messages into the session (or
	// sends them as an ACP prompt). The default; omitted in SessionInfo.
	DeliveryDaemon = "daemon"
	// DeliverySelf: the daemon leaves queued messages queued; the session
	// takes them with inbox (mail.queued tells it when). Always the mode of
	// an external session.
	DeliverySelf = "self"
)

// EvSessionDelivery is published when a session's delivery mode changes;
// session = the session. Data SessionDeliveryData.
const EvSessionDelivery = "session.delivery"

// External session limits.
const (
	// MaxExternalSessions is the number of live external sessions.
	MaxExternalSessions = 32
	// MaxExternalReasonLen caps external_status reason (runes).
	MaxExternalReasonLen = 200
)

// ExternalRegisterArgs registers the calling process (or one of its
// ancestors) as an external session. Only a human on the daemon's socket may
// call it: a process inside a session already has an identity, and relay
// devices are refused.
type ExternalRegisterArgs struct {
	// Name is the wanted session name. When a session already uses it the
	// daemon numbers it (name2, name3...) unless Exact is set (then
	// `exists`). Empty = <harness>@<base of cwd>, like run.
	Name  string `json:"name,omitempty"`
	Exact bool   `json:"exact,omitempty"`
	// Pid is the process that is the session: the caller itself or one of
	// its ancestors. Processes it starts resolve as the session too.
	Pid     int               `json:"pid"`
	Cwd     string            `json:"cwd,omitempty"`
	Harness string            `json:"harness,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"`
}

// ExternalRegisterResult is the registration. Token works like a session's
// AGENTD_TOKEN (auth.token); the daemon keeps it in memory only and never
// writes it to disk. A process that registers again (same pid) gets the same
// name and token.
type ExternalRegisterResult struct {
	Name     string `json:"name"`
	Token    string `json:"token"`
	Epoch    string `json:"epoch"`
	Pid      int    `json:"pid"`
	Mode     string `json:"mode"`     // RunModeExternal
	Delivery string `json:"delivery"` // DeliverySelf
}

// ExternalUnregisterArgs ends an external session. The session itself may
// omit Name; a human must give it.
type ExternalUnregisterArgs struct {
	Name string `json:"name,omitempty"`
}

// ExternalUnregisterResult names the session that was removed.
type ExternalUnregisterResult struct {
	Name string `json:"name"`
}

// ExternalStatusArgs reports the external session's status (the caller must
// be that session): idle, working or waiting. It is the session's view
// status, so status.changed, turns and attention follow it.
type ExternalStatusArgs struct {
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// ExternalStatusResult is the session's view revision after the report.
type ExternalStatusResult struct {
	Status   string `json:"status"`
	Revision uint64 `json:"revision"`
}

// SessionDeliveryArgs sets a session's delivery mode. A session may set its
// own (Name empty or its own name); a human names any session. External
// sessions accept only DeliverySelf.
type SessionDeliveryArgs struct {
	Name     string `json:"name,omitempty"`
	Delivery string `json:"delivery"`
}

// SessionDeliveryResult is the mode now in force.
type SessionDeliveryResult struct {
	Name     string `json:"name"`
	Delivery string `json:"delivery"`
}

// SessionDeliveryData is the data of EvSessionDelivery.
type SessionDeliveryData struct {
	Delivery string `json:"delivery"`
}
