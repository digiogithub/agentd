package proto

import "time"

// OpRelay manages the relay transport (humans only, never from a session):
// status, invites and paired devices. See docs/design/relay-transport.md.
const OpRelay = "relay"

// Relay actions (RelayArgs.Action).
const (
	RelayStatus  = "status"
	RelayInvite  = "invite"
	RelayPending = "pending"
	RelayApprove = "approve"
	RelayCancel  = "cancel"
	RelayDevices = "devices"
	RelayRevoke  = "revoke"

	// Host key rotation (humans on the socket only): prepare a next key, add
	// it to every team roster (an app signs that), commit (the daemon swaps
	// keys, relinks the relay and the teams), or cancel the prepared key.
	RelayRekeyPrepare = "rekey_prepare"
	RelayRekeyStatus  = "rekey_status"
	RelayRekeyCommit  = "rekey_commit"
	RelayRekeyCancel  = "rekey_cancel"
)

// RelayArgs is the argument of op relay.
type RelayArgs struct {
	Action string `json:"action"`

	// invite
	Name      string   `json:"name,omitempty"` // device name hint
	Scope     string   `json:"scope,omitempty"`
	Sessions  []string `json:"sessions,omitempty"`
	Guest     bool     `json:"guest,omitempty"`
	TTLSec    int      `json:"ttl_s,omitempty"`     // invite lifetime
	Expires   int      `json:"expires_s,omitempty"` // device lifetime (guests)
	NoApprove bool     `json:"no_approve,omitempty"`

	// pending / approve / cancel
	Invite string `json:"invite,omitempty"`
	WaitMS int    `json:"wait_ms,omitempty"`
	Accept bool   `json:"accept,omitempty"`

	// revoke
	Device string `json:"device,omitempty"` // id or name

	// rekey_commit: swap even when a linked team's roster does not list the
	// next key (that team then refuses this host until a roster lists it).
	Force bool `json:"force,omitempty"`
}

// RelayRekeyInfo describes a host key rotation.
type RelayRekeyInfo struct {
	// HostKey / Route: the key in use (B64 X25519, as roster hosts[].key)
	// and its relay route.
	HostKey string `json:"host_key"`
	Route   string `json:"route"`
	// NextHostKey / NextRoute: the prepared key, absent when none.
	NextHostKey string    `json:"next_host_key,omitempty"`
	NextRoute   string    `json:"next_route,omitempty"`
	PreparedAt  time.Time `json:"prepared_at,omitzero"`
	// PrevKept: the key replaced by the last commit is kept in
	// host_key.prev.json (rollback; delete it once the rotation is done).
	PrevKept bool `json:"prev_kept,omitempty"`
	// Teams: per linked team, whether its head roster lists the next key
	// (NextListed) and still lists the replaced one (PrevListed).
	Teams []RelayRekeyTeam `json:"teams,omitempty"`
	// Committed: this answer swapped the keys. Devices paired before keep
	// their entries but cannot reach the new route: revoke and pair again.
	Committed bool `json:"committed,omitempty"`
	Devices   int  `json:"devices,omitempty"`
}

// RelayRekeyTeam is one linked team in a rotation.
type RelayRekeyTeam struct {
	Team       string `json:"team"`
	User       string `json:"user"`
	State      string `json:"state"`
	NextListed bool   `json:"next_listed"`
	PrevListed bool   `json:"prev_listed,omitempty"`
}

// RelayDeviceInfo describes a paired device.
type RelayDeviceInfo struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Platform  string     `json:"platform,omitempty"`
	Scope     string     `json:"scope"`
	Sessions  []string   `json:"sessions,omitempty"`
	Kind      string     `json:"kind"` // owner | guest
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	LastSeen  *time.Time `json:"last_seen,omitempty"`
	Online    bool       `json:"online,omitempty"`
}

// RelayInviteInfo is a live invite.
type RelayInviteInfo struct {
	ID        string    `json:"id"`
	Link      string    `json:"link,omitempty"` // only in the answer to invite
	Scope     string    `json:"scope"`
	Sessions  []string  `json:"sessions,omitempty"`
	Kind      string    `json:"kind"`
	ExpiresAt time.Time `json:"expires_at"`
	// State: waiting (no device yet), request (a device asks for approval),
	// paired, denied, expired, cancelled.
	State   string           `json:"state"`
	Request *RelayRequest    `json:"request,omitempty"`
	Device  *RelayDeviceInfo `json:"device,omitempty"`
}

// RelayRequest is a device asking to pair through an invite.
type RelayRequest struct {
	DeviceID string `json:"device_id"`
	Name     string `json:"name"`
	Platform string `json:"platform,omitempty"`
}

// RelayResult answers op relay.
type RelayResult struct {
	// status
	Enabled bool       `json:"enabled"`
	URL     string     `json:"url,omitempty"`
	Label   string     `json:"label,omitempty"`
	Route   string     `json:"route,omitempty"`
	State   string     `json:"state,omitempty"` // off | connecting | online | offline
	Error   string     `json:"error,omitempty"`
	Since   *time.Time `json:"since,omitempty"`

	Invite  *RelayInviteInfo  `json:"invite,omitempty"`
	Invites []RelayInviteInfo `json:"invites,omitempty"`
	Devices []RelayDeviceInfo `json:"devices,omitempty"`
	Device  *RelayDeviceInfo  `json:"device,omitempty"`
	Rekey   *RelayRekeyInfo   `json:"rekey,omitempty"`
}
