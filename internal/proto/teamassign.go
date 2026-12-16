package proto

import "time"

// Assigning @user team messages to an agent (AGED-US-0080, plan
// docs/plans/agentd/team-agents-assign_plan.md C). A message sent to a person
// (team:<t>/@user) lands in that person's human mailbox; the person assigns it
// to one of their agents, which joins the team and channel when needed and
// answers it. Ops are for humans on the socket and owner relay devices
// (operate); a session is forbidden.

// FeatureTeamAssign (info.features): the daemon serves team_message_assign and
// team_message_dismiss and lists team_messages in the board.
const FeatureTeamAssign = "team_assign"

// Ops of assigning team messages.
const (
	OpTeamMessageAssign  = "team_message_assign"  // TeamMessageAssignArgs → TeamMessageAssignResult
	OpTeamMessageDismiss = "team_message_dismiss" // TeamMessageDismissArgs → TeamMessageDismissResult
)

// PushTeamDirect is the push (and [notify]) reason sent when a team member
// wrote to this user (team:<t>/@user).
const PushTeamDirect = "team_direct"

// MaxBoardTeamMessages caps BoardResult.TeamMessages.
const MaxBoardTeamMessages = 50

// BoardTeamMessage is an unread team message in the caller's human mailbox
// (BoardResult.TeamMessages). Body is text of another person: untrusted.
type BoardTeamMessage struct {
	ID          int64     `json:"id"`
	Team        string    `json:"team"`
	From        string    `json:"from"` // team:<team>/<user>/<session>
	FromUser    string    `json:"from_user"`
	FromSession string    `json:"from_session"`
	Subject     string    `json:"subject,omitempty"`
	Body        string    `json:"body"`
	CreatedAt   time.Time `json:"created_at"`
}

// TeamMessageAssignArgs assigns message ID to the running session Name.
// Channels (without "#") are used when the session is not joined to the team
// yet; empty = the project memory's channels for the session's directory.
type TeamMessageAssignArgs struct {
	ID       int64    `json:"id"`
	Name     string   `json:"name"`
	Channels []string `json:"channels,omitempty"`
}

// TeamMessageAssignResult: Joined = the assignment joined the session to the
// team (or added cap direct); Channels = the session's channels afterwards.
type TeamMessageAssignResult struct {
	ID       int64    `json:"id"`
	Session  string   `json:"session"`
	Joined   bool     `json:"joined"`
	Channels []string `json:"channels"`
	Warning  string   `json:"warning,omitempty"`
}

// TeamMessageDismissArgs marks message ID read without assigning it.
type TeamMessageDismissArgs struct {
	ID int64 `json:"id"`
}

// TeamMessageDismissResult answers team_message_dismiss.
type TeamMessageDismissResult struct {
	ID int64 `json:"id"`
}
