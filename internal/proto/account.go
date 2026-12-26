package proto

// Account sources: how the daemon learned a session's account.
const (
	AccountSourceLabel = "label" // session label agentd.account
	AccountSourceEnv   = "env"   // a marker variable (CMA_ACTIVE_PROFILE...)
	AccountSourceDir   = "dir"   // a config dir variable (CLAUDE_CONFIG_DIR...)
	AccountSourceArgv  = "argv"  // a command flag (--profile X)
)

// SessionAccount is the account (profile of the harness: a cma profile, a
// CODEX_HOME...) a session runs under (plan
// docs/plans/agentd/plans/session-account_plan.md). ID is [A-Za-z0-9._-]
// (at most 64); Label and Color ("#RRGGBB") come from [accounts.<id>] when
// configured. Never a path or an environment value other than the id.
type SessionAccount struct {
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	Color  string `json:"color,omitempty"`
	Source string `json:"source"`
}

// AccountData is the data of event session.account (Account nil = unknown).
type AccountData struct {
	Account *SessionAccount `json:"account"`
}
