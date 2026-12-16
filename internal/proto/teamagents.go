package proto

// Team agents directory (design docs/design/team-channels.md §8; story
// AGED-US-0078). The shapes mirror internal/team's AgentInfo (proto cannot
// import team) with two fields the daemon adds.

// FeatureTeamAgents (info.features): the daemon serves team_agents.
const FeatureTeamAgents = "team_agents"

// OpTeamAgents lists the agents (joined sessions) of a team the caller may
// see: TeamAgentsArgs → TeamAgentsResult. Callers: joined sessions (any cap;
// the team is theirs), humans on the socket and owner relay devices (scope >=
// operate, not session-limited).
const OpTeamAgents = "team_agents"

// TeamAgentsArgs: Team may be omitted when the daemon is linked to one team
// (ignored for sessions: they see their own team).
type TeamAgentsArgs struct {
	Team string `json:"team,omitempty"`
}

// TeamAgent is one entry. Address is team:<team>/<user>/<session>. Self marks
// the caller session itself. CanDirect (session callers only) = the caller has
// cap direct and shares a channel with the entry, or the entry is of the
// caller's own user.
type TeamAgent struct {
	User      string   `json:"user"`
	Display   string   `json:"display,omitempty"`
	Session   string   `json:"session"`
	Address   string   `json:"address"`
	Channels  []string `json:"channels"`
	Caps      []string `json:"caps"`
	Group     string   `json:"group,omitempty"`
	Status    string   `json:"status,omitempty"`
	Attention bool     `json:"attention,omitempty"`
	UpdatedAt string   `json:"updated_at,omitempty"`
	Self      bool     `json:"self,omitempty"`
	CanDirect bool     `json:"can_direct,omitempty"`
}

// TeamAgentsResult answers team_agents. Partial = the hub predates op agents
// and the list comes from its board (sessions with cap board only; caps unknown).
type TeamAgentsResult struct {
	Team    string      `json:"team"`
	Agents  []TeamAgent `json:"agents"`
	Partial bool        `json:"partial,omitempty"`
}
