package proto

import "time"

// Project team memory (AGED-US-0079): the daemon remembers which project
// directories had agents joined to a team and asks the human whether a new
// agent started there joins too. Ops are for humans on the socket and owner
// relay devices (operate, not session-limited); a session is forbidden.

// FeatureTeamProjects (info.features): the daemon serves team_projects,
// team_project_set and team_project_forget.
const FeatureTeamProjects = "team_projects"

// Project memory ops.
const (
	OpTeamProjects      = "team_projects"       // TeamProjectsArgs → TeamProjectsResult
	OpTeamProjectSet    = "team_project_set"    // TeamProjectSetArgs → TeamProject
	OpTeamProjectForget = "team_project_forget" // TeamProjectForgetArgs → TeamProjectForgetResult
)

// Answers of the rejoin question (mailbox options, exact texts).
const (
	TeamRejoinYes         = "Sí"
	TeamRejoinYesRemember = "Sí y recordar"
	TeamRejoinNo          = "No"
)

// TeamProjectsArgs lists the remembered projects of a team (empty = all).
type TeamProjectsArgs struct {
	Team string `json:"team,omitempty"`
}

// TeamProject is one remembered project directory.
type TeamProject struct {
	Dir         string    `json:"dir"`
	Team        string    `json:"team"`
	Group       string    `json:"group,omitempty"`
	Channels    []string  `json:"channels"`
	Caps        []string  `json:"caps"`
	Delivery    string    `json:"delivery,omitempty"`
	Outbound    string    `json:"outbound,omitempty"`
	Remember    bool      `json:"remember"`
	LastSession string    `json:"last_session"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// TeamProjectsResult answers team_projects, ordered by dir.
type TeamProjectsResult struct {
	Projects []TeamProject `json:"projects"`
}

// TeamProjectSetArgs turns the automatic join of a project on or off.
type TeamProjectSetArgs struct {
	Dir      string `json:"dir"`
	Remember bool   `json:"remember"`
}

// TeamProjectForgetArgs drops a project's memory.
type TeamProjectForgetArgs struct {
	Dir string `json:"dir"`
}

// TeamProjectForgetResult answers team_project_forget.
type TeamProjectForgetResult struct {
	Dir string `json:"dir"`
}
