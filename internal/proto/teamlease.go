package proto

import "encoding/json"

// Team shared resources (leases), member daemon side (design
// docs/design/team-channels.md §12, §16.1), story AGED-US-0062. proto stays
// free of the team package: signed force_release statements and the hub's
// lease listings travel as raw JSON (team.SignedForceRelease, team.LeaseInfo,
// team.LeaseQueue) and are passed through unchanged.
//
// Leases are advisory: the hub grants and orders them and hands out fencing
// tokens; nothing stops a program that ignores them. A resource that cares
// checks the token (higher = newer holder).

// Team lease ops.
const (
	// Sessions only (a joined session with cap resources); the daemon fills
	// the session. Back agentd_lease_* and `agentd lease`.
	OpTeamLeaseAcquire    = "team_lease_acquire"     // TeamLeaseAcquireArgs → TeamLease
	OpTeamLeaseAcquireAll = "team_lease_acquire_all" // TeamLeaseAcquireAllArgs → TeamLeaseAllResult
	OpTeamLeaseRenew      = "team_lease_renew"       // TeamLeaseRefArgs → TeamLease
	OpTeamLeaseRelease    = "team_lease_release"     // TeamLeaseRefArgs → TeamLeaseStateResult
	OpTeamLeaseRespond    = "team_lease_respond"     // TeamLeaseRespondArgs → TeamLeaseStateResult (sessions; owners with Name)
	// OpTeamLeases lists held leases and queues (humans, owner relay devices
	// with scope >= operate not limited to sessions, and joined sessions):
	// TeamLeasesArgs → TeamLeasesResult.
	OpTeamLeases = "team_leases"
	// OpTeamLeaseForce force-releases a lease with an app-signed
	// force_release statement (humans and owner relay devices >= operate not
	// limited to sessions; audited): TeamLeaseForceArgs → TeamLeaseStateResult.
	OpTeamLeaseForce = "team_lease_force"
)

// EvTeamLease is the team.lease bus event (humans only, no session):
// TeamLeaseEventData.
const EvTeamLease = "team.lease"

// MaxLeaseWait caps TeamLeaseAcquireArgs.Wait (seconds).
const MaxLeaseWait = 3600

// TeamLeaseReq is one resource of an acquire. Mode: "" (the resource's mode;
// write on rw resources), exclusive, shared, read or write. Duration: Go or
// day duration, "" = the resource's max_lease.
type TeamLeaseReq struct {
	Resource string `json:"resource"`
	Mode     string `json:"mode,omitempty"`
	Purpose  string `json:"purpose"`
	Duration string `json:"duration,omitempty"`
}

// TeamLeaseAcquireArgs acquires one resource. Wait > 0 (seconds, at most
// MaxLeaseWait) waits for a queued request to be granted; when it is not
// granted in time the answer is the queued request (still queued: release it
// to give up).
type TeamLeaseAcquireArgs struct {
	Team string `json:"team,omitempty"`
	TeamLeaseReq
	Wait int `json:"wait,omitempty"`
}

// TeamLeaseAcquireAllArgs acquires every resource or none (one group: the
// requests queue together and are granted together).
type TeamLeaseAcquireAllArgs struct {
	Team      string         `json:"team,omitempty"`
	Resources []TeamLeaseReq `json:"resources"`
	Wait      int            `json:"wait,omitempty"`
}

// TeamLease is a held or queued lease. Holder ("user/session") and ETA
// describe the current holder of a queued request's resource.
type TeamLease struct {
	Team     string `json:"team"`
	Lease    string `json:"lease"`
	Resource string `json:"resource"`
	Mode     string `json:"mode,omitempty"`
	Token    uint64 `json:"token,omitempty"`
	Expires  string `json:"expires,omitempty"`
	Queued   bool   `json:"queued,omitempty"`
	Position int    `json:"position,omitempty"`
	Holder   string `json:"holder,omitempty"`
	ETA      string `json:"eta,omitempty"`
}

// TeamLeaseAllResult answers team_lease_acquire_all.
type TeamLeaseAllResult struct {
	Team   string      `json:"team"`
	Leases []TeamLease `json:"leases"`
	Queued bool        `json:"queued,omitempty"`
}

// TeamLeaseRefArgs names a lease of the calling session (renew: Duration ""
// = the resource's max_lease; release of a queued request cancels it and the
// rest of its acquire_all group).
type TeamLeaseRefArgs struct {
	Team     string `json:"team,omitempty"`
	Lease    string `json:"lease"`
	Duration string `json:"duration,omitempty"`
}

// TeamLeaseRespondArgs answers a request to give a held lease up: release,
// eta (ETAMinutes 1..1440) or refuse. A joined session answers for itself
// (Name empty or its own name). The owner may answer for its session: a human
// on the socket or an owner relay device (scope >= operate, Name within its
// session globs) names the local running session that holds the lease in
// Name (audited as team_lease_respond_by_owner; the session gets a notice).
type TeamLeaseRespondArgs struct {
	Team       string `json:"team,omitempty"`
	Name       string `json:"name,omitempty"`
	Lease      string `json:"lease"`
	Answer     string `json:"answer"`
	ETAMinutes int    `json:"eta_minutes,omitempty"`
}

// TeamLeaseStateResult answers release, respond and force.
type TeamLeaseStateResult struct {
	Team     string `json:"team"`
	Lease    string `json:"lease"`
	Resource string `json:"resource"`
	State    string `json:"state"`
}

// TeamLeasesArgs filters team_leases by resource; Name (humans) narrows the
// listing to one local session's leases (a session always sees every lease).
type TeamLeasesArgs struct {
	Team     string `json:"team,omitempty"`
	Resource string `json:"resource,omitempty"`
	Name     string `json:"name,omitempty"`
}

// TeamLeasesResult answers team_leases: team.LeaseInfo and team.LeaseQueue
// objects as the hub sent them.
type TeamLeasesResult struct {
	Team   string            `json:"team"`
	Leases []json.RawMessage `json:"leases"`
	Queues []json.RawMessage `json:"queues"`
}

// TeamLeaseForceArgs carries an app-signed force_release statement
// (team.SignedForceRelease) by this daemon's user.
type TeamLeaseForceArgs struct {
	Team      string          `json:"team,omitempty"`
	Statement json.RawMessage `json:"statement"`
}

// TeamLeaseEventData is the data of team.lease. State: queued, held
// (granted), requested, released, expired, forced, cancelled. Session is the
// local session concerned (holder or requester), "" when the lease belongs to
// another member (escalations to stewards). Reason: deadlock, refused,
// unanswered, eta_passed, or why a lease ended.
type TeamLeaseEventData struct {
	Team     string `json:"team"`
	Resource string `json:"resource"`
	State    string `json:"state"`
	Lease    string `json:"lease,omitempty"`
	Session  string `json:"session,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// HolderUser and ByUser are the users of the lease's holder and of the
	// waiter it was requested for (escalations; ids only, no texts).
	HolderUser string `json:"holder_user,omitempty"`
	ByUser     string `json:"by_user,omitempty"`
}

// PushTeamLease is the push reason sent to the owner of a held lease and to
// the stewards of its resource when a request to give it up is escalated
// (refused, unanswered, eta_passed or deadlock) ([push] on; not in the
// default list).
const PushTeamLease = "team_lease"
