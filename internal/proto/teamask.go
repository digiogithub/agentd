package proto

import "encoding/json"

// Team cross asks, member daemon side (design docs/design/team-channels.md
// §10, §16.1), story AGED-US-0058. proto stays free of the team package:
// signed statements and asks travel as raw JSON (team.SignedReview,
// team.SignedConfirm, team.AskInfo) and are passed through unchanged.

// Team ask ops.
const (
	// OpTeamAsk opens a cross ask from the calling joined session (cap ask):
	// TeamAskArgs → TeamAskResult. Sessions only (pinned by implementation;
	// backs agentd_team_ask and `agentd ask --team`).
	OpTeamAsk = "team_ask"
	// Humans only (socket humans; owner relay devices with scope >= operate
	// that are not limited to some sessions); a session is forbidden.
	OpTeamAsks       = "team_asks"        // TeamAsksArgs → TeamAsksResult
	OpTeamAskAnswer  = "team_ask_answer"  // TeamAskAnswerArgs → TeamAskStateResult (reviewer)
	OpTeamAskConfirm = "team_ask_confirm" // TeamAskConfirmArgs → TeamAskStateResult (owner)
	OpTeamAskForward = "team_ask_forward" // TeamAskForwardArgs → TeamAskResult (owner)
)

// EvTeamAsk is the team.ask bus event (humans only, no session):
// TeamAskEventData.
const EvTeamAsk = "team.ask"

// Team ask event states beyond the hub's ask states.
const TeamAskVerifyFailed = "verify_failed"

// Push reasons of team asks ([push] on).
const (
	PushTeamAsk     = "team_ask"     // this user reviews a new ask
	PushTeamConfirm = "team_confirm" // an answer (or an owner_first ask) awaits this user's confirmation
)

// TeamAskArgs opens a cross ask. To is "@user", "area:<area>" or a full
// "team:<team>/@user" / "team:<team>/area:<area>" address; Team may be
// omitted (the session's team).
type TeamAskArgs struct {
	Team     string   `json:"team,omitempty"`
	To       string   `json:"to"`
	Question string   `json:"question"`
	Options  []string `json:"options,omitempty"`
	Task     string   `json:"task,omitempty"`
}

// TeamAskResult answers team_ask and team_ask_forward. ID is the local
// mailbox id of the question record (the answer notice names it); Ask is the
// hub's ask id.
type TeamAskResult struct {
	ID        int64    `json:"id"`
	Team      string   `json:"team"`
	Ask       string   `json:"ask"`
	QHash     string   `json:"qhash"`
	Reviewers []string `json:"reviewers"`
	Expires   string   `json:"expires"`
	State     string   `json:"state"`
}

// TeamAsksArgs lists asks by role (reviewer | owner | agent); States filters
// (none = all); Name narrows owner/agent to one local session.
type TeamAsksArgs struct {
	Team   string   `json:"team,omitempty"`
	Role   string   `json:"role"`
	States []string `json:"states,omitempty"`
	Name   string   `json:"name,omitempty"`
}

// TeamAsksResult answers team_asks: team.AskInfo objects as the hub sent them.
type TeamAsksResult struct {
	Asks []json.RawMessage `json:"asks"`
}

// TeamAskAnswerArgs carries a reviewer's app-signed review (team.SignedReview).
type TeamAskAnswerArgs struct {
	Team   string          `json:"team,omitempty"`
	Ask    string          `json:"ask"`
	Review json.RawMessage `json:"review"`
	Text   string          `json:"text"`
}

// TeamAskConfirmArgs carries the owner's app-signed confirmation or
// owner_first pre-approval (team.SignedConfirm).
type TeamAskConfirmArgs struct {
	Team    string          `json:"team,omitempty"`
	Ask     string          `json:"ask"`
	Confirm json.RawMessage `json:"confirm"`
	Text    string          `json:"text,omitempty"`
}

// TeamAskForwardArgs re-opens an ask to another reviewer: the old ask is
// cancelled, a new one is opened from the same agent session with the same
// question, options and task.
type TeamAskForwardArgs struct {
	Team string `json:"team,omitempty"`
	Ask  string `json:"ask"`
	To   string `json:"to"`
}

// TeamAskStateResult answers team_ask_answer and team_ask_confirm.
type TeamAskStateResult struct {
	Ask   string `json:"ask"`
	State string `json:"state"`
}

// TeamAskEventData is the data of team.ask. Role is this daemon's user's part
// in the ask: reviewer, owner or agent (one of our sessions asked).
type TeamAskEventData struct {
	Team  string `json:"team"`
	Ask   string `json:"ask"`
	State string `json:"state"`
	Role  string `json:"role"`
}
