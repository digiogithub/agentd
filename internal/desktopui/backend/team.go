package backend

import (
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// TeamStatus is a linked team as the daemon reports it, plus the daemon's own
// roster host entry (host_key: its relay X25519 public key, base64url;
// host_label: the default label for it). Both are empty on a daemon that does
// not send them yet (the genesis roster then needs a daemon update).
type TeamStatus struct {
	proto.TeamStatus
	HostKey   string `json:"host_key,omitempty"`
	HostLabel string `json:"host_label,omitempty"`
}

// HostTeam is one team linked on a host's daemon as the Panel and the session
// header see it: the status, and the team board while somebody watches boards
// (WatchTeams boards=true). Board is nil until the first answer or when the
// board cannot be had (Err says why; an older daemon without op team_board).
type HostTeam struct {
	HostID  string
	Status  TeamStatus
	Board   *proto.TeamBoardResult
	Updated time.Time
	Err     string
	// Asks are the cross asks waiting for this daemon's user: as reviewer
	// (pending_reviewer) and as owner of the asking agent (pending_owner_pre,
	// pending_owner), oldest first. Always kept while somebody watches teams.
	// AsksErr says why they could not be had (an older daemon without op
	// team_asks, a device without access); Asks is empty then.
	Asks    []HostAsk
	AsksErr string
}

// Roles of this user in a cross ask (the team_asks roles).
const (
	AskRoleReviewer = "reviewer"
	AskRoleOwner    = "owner"
)

// HostAsk is an open cross ask with the role this daemon's user plays in it.
type HostAsk struct {
	Role string
	team.AskInfo
}

// WaitingForMe reports whether the ask waits for a decision of this user:
// a reviewer's pending_reviewer, an owner's pending_owner or
// pending_owner_pre.
func (a HostAsk) WaitingForMe() bool {
	switch a.Role {
	case AskRoleReviewer:
		return a.State == team.AskPendingReviewer
	case AskRoleOwner:
		return a.State == team.AskPendingOwner || a.State == team.AskPendingOwnerPre
	}
	return false
}

// Decisions of the ask statements (team.Decision*), for the UI.
const (
	ReviewApprove = team.DecisionApprove
	ReviewChanges = team.DecisionChanges
	ReviewReject  = team.DecisionReject
	ConfirmYes    = team.DecisionConfirm
	ConfirmReject = team.DecisionReject
)

// Key identifies the team across hosts.
func (t HostTeam) Key() string { return t.HostID + "/" + t.Status.Team }
