package proto

// Team board (design docs/design/team-channels.md §13, §16.1; story
// AGED-US-0060). The shapes mirror internal/team's board types (proto cannot
// import team): the daemon passes the hub's answer through unchanged.

// OpTeamBoard proxies the hub board: TeamBoardArgs → TeamBoardResult
// (humans and owner relay devices with scope >= operate, not session-limited;
// sessions are forbidden).
const OpTeamBoard = "team_board"

// EvTeamBoard is the bus event TeamBoardEventData {team, digest} (the hub
// said board.changed; refetch with team_board). Host-wide, humans only.
const EvTeamBoard = "team.board"

// TeamBoardArgs asks for a team's board ("" team = the only linked team).
type TeamBoardArgs struct {
	Team        string `json:"team,omitempty"`
	SinceDigest string `json:"since_digest,omitempty"`
	// Scope (TeamBoardScopeGroups default | TeamBoardScopeTeam, admins) and
	// Group (one group the viewer belongs to) select rows (design §18.8).
	Scope string `json:"scope,omitempty"`
	Group string `json:"group,omitempty"`
}

// TeamBoardEventData is the data of team.board.
type TeamBoardEventData struct {
	Team   string `json:"team"`
	Digest string `json:"digest"`
}

// TeamBoardSession is one published session (never preview, cwd, title or
// screen text).
type TeamBoardSession struct {
	Name      string     `json:"name"`
	Status    string     `json:"status"`
	Attention bool       `json:"attention"`
	Turn      uint64     `json:"turn"`
	Tasks     []Task     `json:"tasks"`
	Counts    TaskCounts `json:"counts"`
	Channels  []string   `json:"channels,omitempty"`
	UpdatedAt string     `json:"updated_at,omitempty"`
	Group     string     `json:"group,omitempty"` // the session's group (design §18.8)
}

// TeamBoardMember is one person on the board.
type TeamBoardMember struct {
	User     string             `json:"user"`
	Display  string             `json:"display,omitempty"`
	Sessions []TeamBoardSession `json:"sessions"`
}

// TeamBoardAsk is an open cross ask on the board; Age is in seconds.
type TeamBoardAsk struct {
	Ask   string `json:"ask"`
	From  string `json:"from"`
	To    string `json:"to"`
	State string `json:"state"`
	Age   int64  `json:"age"`
}

// TeamBoardHolder names a lease holder or waiter.
type TeamBoardHolder struct {
	User    string `json:"user"`
	Session string `json:"session"`
}

// TeamBoardLease is one resource on the board (the leases story fills it).
type TeamBoardLease struct {
	Resource string            `json:"resource"`
	Holder   *TeamBoardHolder  `json:"holder,omitempty"`
	Queue    []TeamBoardHolder `json:"queue,omitempty"`
	Expires  string            `json:"expires,omitempty"`
}

// TeamBoardResult answers team_board. A matching since_digest answers
// {not_modified: true, digest} with empty lists.
type TeamBoardResult struct {
	Team string `json:"team,omitempty"`
	// Scope/Group echo the query, Groups lists the viewer's groups (design
	// §18.8; omitted by hubs without groups).
	Scope       string            `json:"scope,omitempty"`
	Group       string            `json:"group,omitempty"`
	Groups      []string          `json:"groups,omitempty"`
	Members     []TeamBoardMember `json:"members"`
	Asks        []TeamBoardAsk    `json:"asks"`
	Leases      []TeamBoardLease  `json:"leases"`
	Digest      string            `json:"digest"`
	NotModified bool              `json:"not_modified,omitempty"`
}
