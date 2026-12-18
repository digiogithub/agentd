package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// ACP launch keys of a profile (plan docs/plans/agentd/plans/acp-sessions_plan.md):
//
//   - acp_cmd: the argv that starts the harness as an ACP agent (JSON-RPC
//     on its stdio), e.g. ["opencode", "acp"]. [] = the harness has no ACP
//     mode.
//   - acp_fallback: the argv used when acp_cmd's program does not resolve
//     on the host, e.g. ["npx", "-y", "@agentclientprotocol/claude-agent-acp"]
//     when the claude-agent-acp binary is not installed. [] = none.
//   - run_mode: "terminal" (PTY + screen reading, the default) or "acp": the
//     mode of a run that does not name one.
//
// ResolveACP picks between acp_cmd and acp_fallback.

// Run modes (profile key run_mode; same values as proto.RunModeTerminal and
// proto.RunModeACP).
const (
	RunModeTerminal = "terminal"
	RunModeACP      = "acp"
)

// ACPConfig holds the ACP keys as written in config.toml (nil = unset).
type ACPConfig struct {
	ACPCmd      *[]string `toml:"acp_cmd"`
	ACPFallback *[]string `toml:"acp_fallback"`
	RunMode     *string   `toml:"run_mode"`
}

// ACPProfile is the resolved form of ACPConfig.
type ACPProfile struct {
	// Cmd starts the agent in ACP mode (nil = no ACP mode).
	Cmd []string
	// Fallback is used when Cmd[0] does not resolve (nil = none).
	Fallback []string
	// RunMode is RunModeTerminal or RunModeACP.
	RunMode string
}

// ACPDefault is a built-in ACP command of a harness.
type ACPDefault struct {
	Cmd      []string
	Fallback []string
}

// BuiltinACP are the ACP commands of the known agent CLIs (registry
// https://agentclientprotocol.com/get-started/agents). claude and codex speak
// ACP through adapter packages: their binary when installed, else npx
// (which downloads the package on first use).
var BuiltinACP = map[string]ACPDefault{
	"claude":   {Cmd: []string{"claude-agent-acp"}, Fallback: []string{"npx", "-y", "@agentclientprotocol/claude-agent-acp"}},
	"codex":    {Cmd: []string{"codex-acp"}, Fallback: []string{"npx", "-y", "@agentclientprotocol/codex-acp"}},
	"pando":    {Cmd: []string{"pando", "acp"}},
	"opencode": {Cmd: []string{"opencode", "acp"}},
	"gemini":   {Cmd: []string{"gemini", "--acp"}},
	"grok":     {Cmd: []string{"grok", "agent", "stdio"}},
	"agy":      {Cmd: []string{"agy", "acp"}},
}

func (d ACPDefault) config() ACPConfig {
	return ACPConfig{ACPCmd: strsp(cloneStrs(d.Cmd)), ACPFallback: strsp(cloneStrs(d.Fallback))}
}

func defaultACPConfig() ACPConfig {
	return ACPConfig{ACPCmd: strsp(nil), ACPFallback: strsp(nil), RunMode: strp(RunModeTerminal)}
}

func (a *ACPConfig) merge(o ACPConfig) {
	if o.ACPCmd != nil {
		a.ACPCmd = o.ACPCmd
	}
	if o.ACPFallback != nil {
		a.ACPFallback = o.ACPFallback
	}
	if o.RunMode != nil {
		a.RunMode = o.RunMode
	}
}

func validArgv(key string, v *[]string) error {
	if v == nil {
		return nil
	}
	for i, s := range *v {
		if s == "" && i == 0 {
			return fmt.Errorf("%s: empty program name", key)
		}
		if strings.ContainsRune(s, 0) {
			return fmt.Errorf("%s: NUL in argument", key)
		}
	}
	return nil
}

func (a ACPConfig) validate() error {
	if err := validArgv("acp_cmd", a.ACPCmd); err != nil {
		return err
	}
	if err := validArgv("acp_fallback", a.ACPFallback); err != nil {
		return err
	}
	if a.RunMode != nil && *a.RunMode != RunModeTerminal && *a.RunMode != RunModeACP {
		return fmt.Errorf("run_mode must be %q or %q, got %q", RunModeTerminal, RunModeACP, *a.RunMode)
	}
	return nil
}

func (a ACPConfig) resolve() (ACPProfile, error) {
	p := ACPProfile{RunMode: RunModeTerminal}
	if a.ACPCmd != nil {
		p.Cmd = cloneStrs(*a.ACPCmd)
	}
	if a.ACPFallback != nil {
		p.Fallback = cloneStrs(*a.ACPFallback)
	}
	if a.RunMode != nil {
		p.RunMode = *a.RunMode
	}
	return p, nil
}

func (a ACPProfile) clone() ACPProfile {
	return ACPProfile{Cmd: cloneStrs(a.Cmd), Fallback: cloneStrs(a.Fallback), RunMode: a.RunMode}
}

// HasACP reports whether the profile has an ACP command.
func (a ACPProfile) HasACP() bool { return len(a.Cmd) > 0 || len(a.Fallback) > 0 }

func cloneStrs(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	return append([]string(nil), s...)
}

// ACP returns the ACP keys for a harness: those of its profile when the
// harness is a built-in or file profile, else its BuiltinACP entry (opencode
// and gemini have no screen profile) with the default profile's run_mode.
// RunMode is RunModeTerminal when the harness has no ACP command, whatever
// run_mode says.
// A nil *Config behaves like Default().
func (c *Config) ACP(harness string) ACPProfile {
	if c == nil || c.resolved == nil {
		c = Default()
	}
	var out ACPProfile
	if p, ok := c.resolved[harness]; ok {
		out = p.ACP.clone()
	} else {
		out = c.acpWithoutProfile(harness)
	}
	if out.RunMode == RunModeACP && !out.HasACP() {
		// run_mode = "acp" in [profiles.default] applies to the harnesses
		// that have an ACP mode; the others keep the terminal.
		out.RunMode = RunModeTerminal
	}
	return out
}

func (c *Config) acpWithoutProfile(harness string) ACPProfile {
	out := ACPProfile{RunMode: c.resolved[DefaultProfile].ACP.RunMode}
	if d, ok := BuiltinACP[harness]; ok {
		out.Cmd, out.Fallback = cloneStrs(d.Cmd), cloneStrs(d.Fallback)
	} else {
		def := c.resolved[DefaultProfile].ACP
		out.Cmd, out.Fallback = cloneStrs(def.Cmd), cloneStrs(def.Fallback)
	}
	return out
}

// ErrNoACP: the harness has no ACP command, or none of its commands resolve.
var ErrNoACP = errors.New("no acp command")

// ACP command sources (ACPResolved.Source, proto.HarnessBin.ACPSource).
const (
	// ACPSourceManaged: an adapter installed by `agentd acp install`.
	ACPSourceManaged = "managed"
	// ACPSourcePath: acp_cmd's program found on the host (PATH or the user
	// bin directories).
	ACPSourcePath = "path"
	// ACPSourceNPX: acp_fallback through npx (downloads the package on use).
	ACPSourceNPX = "npx"
	// ACPSourceFallback: another acp_fallback program.
	ACPSourceFallback = "fallback"
)

// ACPResolved is a resolved ACP command.
type ACPResolved struct {
	Argv   []string
	Source string
	// Version is the managed adapter's version (Source managed only).
	Version string
}

// ManagedACP returns the argv and version of a managed adapter serving
// program (an acp_cmd program name), ok false when none is installed.
type ManagedACP func(program string) (argv []string, version string, ok bool)

// ResolveACP returns the argv that starts the agent in ACP mode, with its
// program resolved by lookPath (a bare name → absolute path; the daemon
// passes the same lookup as for a run command): acp_cmd when its program
// resolves, else acp_fallback when its program (npx) resolves. The error
// wraps ErrNoACP and names what was tried.
func ResolveACP(a ACPProfile, lookPath func(name string) (string, bool)) ([]string, error) {
	r, err := ResolveACPFrom(a, nil, lookPath)
	return r.Argv, err
}

// ResolveACPFrom is ResolveACP with managed adapters first: when acp_cmd's
// program is served by a managed install (managed != nil), its argv plus
// acp_cmd's arguments; then acp_cmd on the host; then acp_fallback.
func ResolveACPFrom(a ACPProfile, managed ManagedACP, lookPath func(name string) (string, bool)) (ACPResolved, error) {
	if !a.HasACP() {
		return ACPResolved{}, fmt.Errorf("%w: profile has no acp_cmd", ErrNoACP)
	}
	if managed != nil && len(a.Cmd) > 0 {
		if argv, v, ok := managed(a.Cmd[0]); ok && len(argv) > 0 {
			return ACPResolved{Argv: append(cloneStrs(argv), a.Cmd[1:]...), Source: ACPSourceManaged, Version: v}, nil
		}
	}
	var tried []string
	for i, argv := range [][]string{a.Cmd, a.Fallback} {
		if len(argv) == 0 {
			continue
		}
		tried = append(tried, argv[0])
		if p, ok := lookPath(argv[0]); ok {
			src := ACPSourcePath
			if i == 1 {
				src = ACPSourceFallback
				if filepath.Base(argv[0]) == "npx" {
					src = ACPSourceNPX
				}
			}
			return ACPResolved{Argv: append([]string{p}, argv[1:]...), Source: src}, nil
		}
	}
	return ACPResolved{}, fmt.Errorf("%w: %s not found", ErrNoACP, strings.Join(tried, ", "))
}
