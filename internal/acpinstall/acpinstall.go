// Package acpinstall installs and pins the ACP adapters of harnesses that do
// not speak ACP themselves (claude, codex): npm packages fetched from the npm
// registry at a version pinned by this agentd build, checked against the
// package's dist.integrity (sha512 SRI) before anything else, installed with
// npm into <dir>/<harness>/<version>/ and selected by a `current` symlink
// (plan docs/plans/agentd/plans/acp-sessions_plan.md, decision B, AGED-US-0086).
//
// The package has no daemon dependency: the CLI (agentd acp install|update|ls|rm)
// manages installs and the daemon only reads them (Current, Owner, Command).
package acpinstall

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
)

// Adapter is one managed ACP adapter: the npm package that makes Harness
// speak ACP, the bin it installs and the version pinned by this build.
type Adapter struct {
	Harness string
	Package string
	// Bin is the package's bin name, also the program name of the
	// harness's default acp_cmd (config.BuiltinACP): an acp_cmd naming it is
	// served by the managed install.
	Bin string
	// Version and Integrity are the pin: the registry version and its npm
	// dist.integrity (sha512 SRI). An install of Version must match Integrity.
	Version   string
	Integrity string
}

// Adapters are the pinned adapters. Versions are those of the ACP registry
// (https://github.com/agentclientprotocol/registry, claude-acp/agent.json and
// codex-acp/agent.json, read 2026-12-18; listed at
// https://agentclientprotocol.com/get-started/agents), integrity from
// https://registry.npmjs.org/<package>/<version> dist.integrity. agentd
// releases bump them.
var Adapters = []Adapter{
	{
		Harness: "claude", Package: "@agentclientprotocol/claude-agent-acp", Bin: "claude-agent-acp",
		Version:   "0.118.1",
		Integrity: "sha512-n7NQAQufMt8U+TGohmFpx+0/fc4SOXblDUxc+PoDphCwYKKgjw+pdiHk5tpHmldLFnaUwhAOT5uXBFS3NnCDRA==",
	},
	{
		Harness: "codex", Package: "@agentclientprotocol/codex-acp", Bin: "codex-acp",
		Version:   "2.16.1",
		Integrity: "sha512-N37j29uZeTTd56RZEIkAAMUy8ptRGstpopBOQAg6dVdlJcdp2DLsNSfa+SUw4EFcalQhJg75ZOOxd8xjvpn7uw==",
	},
}

// ErrUnknownHarness: no managed adapter for the harness.
var ErrUnknownHarness = errors.New("no managed acp adapter")

// ErrNotInstalled: the harness (or that version of it) is not installed.
var ErrNotInstalled = errors.New("acp adapter not installed")

// Lookup returns the adapter of a harness.
func Lookup(harness string) (Adapter, error) {
	for _, a := range Adapters {
		if a.Harness == harness {
			return a, nil
		}
	}
	return Adapter{}, fmt.Errorf("%w for %q", ErrUnknownHarness, harness)
}

// ByBin returns the adapter whose bin is program's base name.
func ByBin(program string) (Adapter, bool) {
	base := filepath.Base(program)
	for _, a := range Adapters {
		if a.Bin == base {
			return a, true
		}
	}
	return Adapter{}, false
}

// Harnesses lists the managed harness names in table order.
func Harnesses() []string {
	out := make([]string, len(Adapters))
	for i, a := range Adapters {
		out[i] = a.Harness
	}
	return out
}

// versionRe: npm versions as directory names (semver, no path separators).
var versionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

// ValidVersion reports whether v is a plain semver version usable as a
// directory name.
func ValidVersion(v string) bool { return versionRe.MatchString(v) }
