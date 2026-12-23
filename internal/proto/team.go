package proto

import "time"

// Team channels, member daemon side (design docs/design/team-channels.md
// §16.1): ops for apps and the CLI. Every op is for humans only (humans on the
// socket; owner relay devices with the operate scope that are not limited to
// some sessions); a session caller is forbidden. Team may be omitted when the
// daemon is linked to exactly one team.

// FeatureTeamUnlink (info.features): the daemon serves team_unlink.
const FeatureTeamUnlink = "team_unlink"

// Team ops.
const (
	OpTeamStatus        = "team_status"         // TeamArgs → TeamStatusResult
	OpTeamJoinLink      = "team_join_link"      // TeamJoinLinkArgs → TeamJoinLinkResult
	OpTeamMembers       = "team_members"        // TeamArgs → TeamMembersResult
	OpTeamInvite        = "team_invite"         // TeamInviteArgs → TeamInviteResult (admin)
	OpTeamPending       = "team_pending"        // TeamArgs → TeamPendingResult (admin)
	OpTeamRosterPropose = "team_roster_propose" // TeamRosterProposeArgs → TeamRosterProposeResult
	OpTeamDeviceAdd     = "team_device_add"     // TeamDeviceAddArgs → TeamDeviceAddResult
	OpTeamPause         = "team_pause"          // TeamArgs → TeamStatus
	OpTeamResume        = "team_resume"         // TeamArgs → TeamStatus
	// OpTeamUnlink removes this daemon's link to a team (feature team_unlink):
	// TeamUnlinkArgs → TeamUnlinkResult.
	OpTeamUnlink = "team_unlink"
	// Channels (AGED-US-0057).
	OpTeamJoin         = "team_join"          // TeamJoinArgs → TeamJoinResult (humans / owner devices)
	OpTeamLeave        = "team_leave"         // TeamLeaveArgs → TeamJoinResult
	OpTeamOutbox       = "team_outbox"        // TeamArgs → TeamOutboxResult
	OpTeamOutboxReview = "team_outbox_review" // TeamOutboxReviewArgs → TeamOutboxReviewResult
	// OpTeamRoster is the joined session's own view (sessions: their join;
	// humans name the session): TeamRosterArgs → TeamRosterResult. Pinned by
	// implementation: it backs the MCP tools agentd_team_roster and
	// agentd_team_send (relative targets).
	OpTeamRoster = "team_roster"
)

// Team bus events (no session: host-wide, humans only, never delivered to
// sessions).
const (
	EvTeamStatus = "team.status" // TeamEventData {team, state}
	EvTeamRoster = "team.roster" // TeamEventData {team, version}
	EvTeamOutbox = "team.outbox" // TeamOutboxEventData {id, team, team_state, reason?}
	EvTeamLoop   = "team.loop"   // TeamLoopEventData {team, a, b, until} (hub loop guard)
	// EvTeamPending: the pending lists of a team changed (a daemon redeemed an
	// invite, or a device was registered with team_device_add): data
	// TeamPendingEventData. Only daemons whose user is a team admin get it
	// (the hub sends member.changed {pending} to admins only). Clients call
	// team_pending again.
	EvTeamPending = "team.pending"
)

// TeamPendingEventData is the data of team.pending: the user the pending
// entry belongs to and, for a device, its kid.
type TeamPendingEventData struct {
	Team   string `json:"team"`
	User   string `json:"user,omitempty"`
	Device string `json:"device,omitempty"`
}

// Team link states.
const (
	TeamConnecting = "connecting"
	TeamOnline     = "online"
	TeamOffline    = "offline"
	TeamPaused     = "paused"
	TeamPending    = "pending" // linked, but this daemon's key is not in the roster yet
	// TeamUnlinked is only seen in the team.status event of team_unlink: the
	// team is gone from team_status.
	TeamUnlinked = "unlinked"
)

// TeamArgs names a team ("" = the only linked team).
type TeamArgs struct {
	Team string `json:"team,omitempty"`
}

// TeamStatus describes one linked team.
type TeamStatus struct {
	Team          string `json:"team"`
	User          string `json:"user"`
	Role          string `json:"role,omitempty"` // in the current roster; "" while pending
	State         string `json:"state"`
	RosterVersion uint64 `json:"roster_version"`
	HubRoute      string `json:"hub_route"`
	// RelayURL is the relay this team's hub is reached through (absent on
	// older daemons): with HubRoute it tells apart teams on different hubs.
	RelayURL  string `json:"relay_url,omitempty"`
	Members   int    `json:"members"`
	Since     string `json:"since,omitempty"` // RFC 3339, when the state was entered
	LastError string `json:"last_error,omitempty"`
	// HostKey is this daemon's relay X25519 public key (base64url): the key
	// the hub knows it by and the genesis roster lists under hosts[].key.
	// HostLabel is the default label of that host entry ([relay] label, else
	// the hostname). Both always present (pinned by implementation).
	HostKey   string `json:"host_key"`
	HostLabel string `json:"host_label"`
	// NextHostKey is the key prepared by a host key rotation (op relay
	// rekey_prepare), absent when none: an admin app adds it to this
	// member's hosts before the rotation is committed.
	NextHostKey string `json:"next_host_key,omitempty"`
}

// TeamUnlinkArgs: Team is required (a destructive op never picks one). Force
// unlinks even when this host is the only one of an admin in the roster.
type TeamUnlinkArgs struct {
	Team  string `json:"team"`
	Force bool   `json:"force,omitempty"`
}

// TeamUnlinkResult answers team_unlink: the sessions that left the team, how
// many unsent messages were dropped and open asks cancelled, and whether the
// roster still lists this daemon (an admin removes it with a signed roster).
type TeamUnlinkResult struct {
	Team            string   `json:"team"`
	Sessions        []string `json:"sessions"`
	DroppedMessages int      `json:"dropped_messages"`
	CancelledAsks   int      `json:"cancelled_asks"`
	InRoster        bool     `json:"in_roster"`
}

// TeamStatusResult answers team_status.
type TeamStatusResult struct {
	Teams []TeamStatus `json:"teams"`
}

// TeamJoinLinkArgs redeems a team invite link. User defaults to the daemon's
// user name mapped to [a-z0-9._-]{1,32}.
type TeamJoinLinkArgs struct {
	Link    string `json:"link"`
	User    string `json:"user,omitempty"`
	Display string `json:"display,omitempty"`
}

// TeamJoinLinkResult answers team_join_link (State is pending).
type TeamJoinLinkResult struct {
	Team  string `json:"team"`
	User  string `json:"user"`
	State string `json:"state"`
}

// TeamRosterStatement is a signed roster statement as on the wire: the
// statement fields plus kid and sig (team.SignedRoster).
type TeamRosterStatement struct {
	Team     string `json:"team"`
	Version  uint64 `json:"version"`
	Prev     string `json:"prev"`
	Body     string `json:"body"` // hex SHA-256 of the body bytes
	IssuedAt string `json:"issued_at"`
	KID      string `json:"kid"`
	Sig      string `json:"sig"`
}

// TeamMembersResult answers team_members: the accepted roster head. Body is
// the base64url (no padding) of the exact roster body bytes.
type TeamMembersResult struct {
	Team      string              `json:"team"`
	Version   uint64              `json:"version"`
	Statement TeamRosterStatement `json:"statement"`
	Body      string              `json:"body"`
}

// TeamInviteArgs asks the hub for a member invite. TTL is a Go duration
// ("10m"; empty = the hub's default).
type TeamInviteArgs struct {
	Team string `json:"team,omitempty"`
	Role string `json:"role,omitempty"`
	TTL  string `json:"ttl,omitempty"`
}

// TeamInviteResult answers team_invite. Expires is RFC 3339.
type TeamInviteResult struct {
	Link    string `json:"link"`
	Expires string `json:"expires"`
}

// TeamPendingMember is a daemon that redeemed an invite and waits for an
// admin-signed roster.
type TeamPendingMember struct {
	User        string `json:"user"`
	Display     string `json:"display,omitempty"`
	Role        string `json:"role,omitempty"`
	HostKey     string `json:"host_key"`
	HostLabel   string `json:"host_label,omitempty"`
	RequestedAt string `json:"requested_at,omitempty"`
}

// TeamPendingDevice is a device key registered with team_device_add.
type TeamPendingDevice struct {
	User        string `json:"user"`
	KID         string `json:"kid"`
	Pub         string `json:"pub"`
	Name        string `json:"name,omitempty"`
	HW          bool   `json:"hw"`
	Level       string `json:"level,omitempty"`
	RequestedAt string `json:"requested_at,omitempty"`
}

// TeamPendingResult answers team_pending.
type TeamPendingResult struct {
	Members []TeamPendingMember `json:"members"`
	Devices []TeamPendingDevice `json:"devices"`
}

// TeamRosterProposeArgs carries an app-signed roster version.
type TeamRosterProposeArgs struct {
	Team      string              `json:"team,omitempty"`
	Statement TeamRosterStatement `json:"statement"`
	Body      string              `json:"body"` // base64url of the exact body bytes
}

// TeamRosterProposeResult answers team_roster_propose.
type TeamRosterProposeResult struct {
	Version uint64 `json:"version"`
}

// TeamDeviceAddArgs registers an app's device key (SPKI DER, base64url).
type TeamDeviceAddArgs struct {
	Team  string `json:"team,omitempty"`
	Pub   string `json:"pub"`
	Name  string `json:"name,omitempty"`
	HW    bool   `json:"hw"`
	Level string `json:"level,omitempty"`
}

// TeamDeviceAddResult answers team_device_add (State pending or active).
type TeamDeviceAddResult struct {
	KID   string `json:"kid"`
	State string `json:"state"`
}

// TeamEventData is the data of team.status and team.roster.
type TeamEventData struct {
	Team    string `json:"team"`
	State   string `json:"state,omitempty"`
	Version uint64 `json:"version,omitempty"`
}

// TeamJoinSpec is a session's membership request (run's team field and the
// body of team_join without the name).
type TeamJoinSpec struct {
	Team     string   `json:"team,omitempty"`
	Channels []string `json:"channels"`
	Caps     []string `json:"caps,omitempty"`     // empty = post, board
	Delivery string   `json:"delivery,omitempty"` // mentions (default) | digest | all
	Outbound string   `json:"outbound,omitempty"` // auto (default) | review
	// Group is the one group the session joins ("" = none: team-wide
	// channels only). Channels must be team-wide or the group's (design §18.7).
	Group string `json:"group,omitempty"`
}

// TeamJoinArgs joins session Name to channels of a team. A session already
// joined gets the channels added; caps, delivery and outbound replace the
// old ones when given.
type TeamJoinArgs struct {
	Name string `json:"name"`
	TeamJoinSpec
}

// TeamLeaveArgs removes session Name from some channels (none = all). With
// Group (the session's current group, else conflict) it leaves only the
// group: that group's channels go, team-wide channels stay (design §18.7).
type TeamLeaveArgs struct {
	Name     string   `json:"name"`
	Team     string   `json:"team,omitempty"`
	Channels []string `json:"channels,omitempty"`
	Group    string   `json:"group,omitempty"`
}

// TeamJoinResult answers team_join / team_leave (Channels empty = left).
type TeamJoinResult struct {
	Name     string   `json:"name"`
	Team     string   `json:"team"`
	Channels []string `json:"channels"`
	Caps     []string `json:"caps"`
	Delivery string   `json:"delivery"`
	Outbound string   `json:"outbound"`
	Group    string   `json:"group,omitempty"`
}

// TeamSessionInfo is SessionInfo.team.
type TeamSessionInfo struct {
	Team     string   `json:"team"`
	Channels []string `json:"channels"`
	Caps     []string `json:"caps"`
	Group    string   `json:"group,omitempty"`
}

// TeamOutboxItem is an outbound team message held for the owner's review.
type TeamOutboxItem struct {
	ID        int64     `json:"id"`
	Team      string    `json:"team"`
	Name      string    `json:"name"` // the sending session
	To        string    `json:"to"`   // full team address
	Subject   string    `json:"subject,omitempty"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// TeamOutboxResult answers team_outbox.
type TeamOutboxResult struct {
	Items []TeamOutboxItem `json:"items"`
}

// Outbox review actions.
const (
	TeamReviewApprove = "approve"
	TeamReviewDrop    = "drop"
)

// TeamOutboxReviewArgs approves or drops a held message.
type TeamOutboxReviewArgs struct {
	ID     int64  `json:"id"`
	Action string `json:"action"`
}

// TeamOutboxReviewResult answers team_outbox_review (team_state pending
// after approve, failed after drop).
type TeamOutboxReviewResult struct {
	ID        int64  `json:"id"`
	TeamState string `json:"team_state"`
}

// TeamRosterArgs names the session (humans; a session caller gets its own).
type TeamRosterArgs struct {
	Name string `json:"name,omitempty"`
}

// TeamRosterMember is a roster member as agents see it (never keys).
type TeamRosterMember struct {
	User    string   `json:"user"`
	Display string   `json:"display,omitempty"`
	Role    string   `json:"role"`
	Areas   []string `json:"areas,omitempty"`
}

// TeamRosterResult answers team_roster.
type TeamRosterResult struct {
	Team         string             `json:"team"`
	User         string             `json:"user"` // this daemon's team user (the session's owner)
	Name         string             `json:"name"` // the session
	Channels     []string           `json:"channels"`
	Caps         []string           `json:"caps"`
	Delivery     string             `json:"delivery"`
	Outbound     string             `json:"outbound"`
	Members      []TeamRosterMember `json:"members"`
	TeamChannels []string           `json:"team_channels"` // every channel of the roster
	// FrozenChannels lists the channels an admin froze (roster `frozen: true`):
	// the hub refuses posts to them (forbidden), reading and joining still work.
	FrozenChannels []string `json:"frozen_channels,omitempty"`
	// Group is the session's group ("" = none) and GroupChannels that
	// group's channels (design §18.7).
	Group         string   `json:"group,omitempty"`
	GroupChannels []string `json:"group_channels,omitempty"`
}

// TeamOutboxEventData is the data of team.outbox. Reason is "secret" for a
// message blocked by the secret filter, "review" when held, "expired" after
// the TTL, "refused" when the hub refused it.
type TeamOutboxEventData struct {
	ID        int64  `json:"id"`
	Team      string `json:"team"`
	TeamState string `json:"team_state"`
	Reason    string `json:"reason,omitempty"`
}

// TeamLoopEventData is the data of team.loop.
type TeamLoopEventData struct {
	Team  string `json:"team"`
	A     string `json:"a"`
	B     string `json:"b"`
	Until string `json:"until"`
}
