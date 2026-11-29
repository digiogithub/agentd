package proto

// Op upgrade: the daemon replaces its own binary in place (exec with a handoff
// of every session, plan docs/plans/agentd/daemon-upgrade_plan.md) and reloads
// its configuration. Running agents keep running; client connections close and
// the epoch changes.

const OpUpgrade = "upgrade" // UpgradeArgs → UpgradeResult

// FeatureUpgrade is listed in InfoResult.Features by daemons that serve op upgrade.
const FeatureUpgrade = "upgrade"

// UpgradeArgs: Binary is the agentd binary to exec ("" = the path the daemon
// runs from, typically the file a package upgrade just replaced).
type UpgradeArgs struct {
	Binary string `json:"binary,omitempty"`
}

// UpgradeResult is sent before the daemon starts the handoff: Pid stays the
// same across it, Version is the running (old) version, Binary the file that
// will be exec'ed, Sessions the number of sessions handed over. A client waits
// for ping to answer with another epoch.
type UpgradeResult struct {
	Pid      int    `json:"pid"`
	Version  string `json:"version"`
	Binary   string `json:"binary"`
	Sessions int    `json:"sessions"`
	Epoch    string `json:"epoch"`
}
