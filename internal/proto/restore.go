package proto

// Op restore: relaunch the sessions a normal daemon stop (SIGTERM, op
// shutdown, `systemctl restart`) ended. Before closing sessions the daemon
// writes $STATE/last-sessions.json; this op reads it and starts each entry
// through the same path as op run. Claude Code and Codex sessions resume
// their conversation. Humans on the socket only.

const OpRestore = "restore" // RestoreArgs → RestoreResult

// FeatureRestore is listed in InfoResult.Features by daemons that serve op restore.
const FeatureRestore = "restore"

// RestoreArgs: Names limits the restore to those sessions (empty = every
// entry of the file); DryRun reports what would start without starting
// anything or touching the file. EnvBase is the caller's environment, used as
// the sessions' base environment exactly like run.
type RestoreArgs struct {
	Names   []string `json:"names,omitempty"`
	DryRun  bool     `json:"dry_run,omitempty"`
	EnvBase []string `json:"env_base,omitempty"`
}

// RestoreEntry is the outcome for one saved session. Cmd is the command that
// was (or would be) started, after the resume rewrite. Resumed says the
// command carries the harness conversation id; Started says the session was
// started. Error holds the reason an entry was not started (a name that is
// already registered is Code "exists"); Warning is non-fatal (e.g. a team
// join that could not be redone).
type RestoreEntry struct {
	Name    string   `json:"name"`
	Cmd     []string `json:"cmd"`
	Cwd     string   `json:"cwd,omitempty"`
	Resumed bool     `json:"resumed"`
	Started bool     `json:"started"`
	Error   string   `json:"error,omitempty"`
	Code    string   `json:"code,omitempty"`
	Warning string   `json:"warning,omitempty"`
}

// RestoreResult is the answer of op restore (empty Sessions = no file or
// nothing matched).
type RestoreResult struct {
	Sessions []RestoreEntry `json:"sessions"`
}
