package daemon

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"

	"github.com/digiogithub/agentd/internal/acpinstall"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

// newEpoch returns an identifier unique to one daemon start
// ("<unix>-<pid>-<random>"); revisions and sequence numbers reset with it.
func newEpoch() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%d-%d-%s", time.Now().Unix(), os.Getpid(), hex.EncodeToString(b[:]))
}

// Epoch returns the server's start epoch (reported by ping and info).
func (s *Server) Epoch() string { return s.epoch }

// currentAliases returns the aliases to resolve with. When AliasesLoader is
// set (the daemon binary) the file/env are re-read on every call, so editing
// aliases.toml takes effect without restarting the daemon (the CLI used to
// read the file on each `run`). With a non-empty envBase (the caller's
// environment from run/info) AGENTD_ALIASES, AGENTD_ALIASES_FILE,
// XDG_CONFIG_HOME and HOME are read from it, as when the CLI loaded aliases
// itself; otherwise from the daemon's own environment. A failing reload is
// returned as an error.
func (s *Server) currentAliases(envBase []string) (*config.Aliases, error) {
	if s.AliasesLoader == nil {
		return s.Aliases, nil
	}
	getenv := os.Getenv
	if len(envBase) > 0 {
		getenv = config.EnvLookup(envBase)
	}
	return s.AliasesLoader(getenv)
}

func (s *Server) ping() proto.PingResult {
	return proto.PingResult{Version: Version, Pid: os.Getpid(), Epoch: s.epoch}
}

// infoOp answers the info op.
func (s *Server) infoOp(a proto.InfoArgs) proto.InfoResult {
	host, _ := os.Hostname()
	res := proto.InfoResult{
		Host: host, Version: Version, Pid: os.Getpid(), Epoch: s.epoch,
		Harnesses: []string{}, Profiles: []proto.ProfileInfo{}, Aliases: []proto.AliasInfo{},
		AgentView: s.Cfg.Security.AgentView,
		Features: []string{proto.FeatureUpload, proto.FeatureUpgrade, proto.FeatureChat, proto.FeatureRestore, proto.FeatureConfigEdit,
			proto.FeatureHarnessBins, proto.FeatureRunShell, proto.FeatureTeamUnlink, proto.FeatureTeamAgents, proto.FeatureTeamProjects, proto.FeatureTeamAssign, proto.FeatureACP,
			proto.FeatureApproval, proto.FeatureExternal, proto.FeatureWatch},
	}
	builtin := map[string]bool{}
	for _, n := range config.BuiltinProfileNames() {
		builtin[n] = true
	}
	for _, n := range s.Cfg.ProfileNames() {
		p := s.Cfg.Profile(n)
		res.Profiles = append(res.Profiles, proto.ProfileInfo{Name: n, Builtin: builtin[n], Cols: p.Cols, Rows: p.Rows})
		if n != config.DefaultProfile {
			res.Harnesses = append(res.Harnesses, n)
		}
	}
	res.HarnessBins = harnessBins(s.Cfg, s.ACPDir, res.Harnesses, a.EnvBase)
	aliases, err := s.currentAliases(a.EnvBase)
	if err != nil {
		s.Log.Warn("load aliases", "err", err)
		aliases = s.Aliases // last good set
	}
	for _, al := range aliases.List() {
		res.Aliases = append(res.Aliases, proto.AliasInfo{Name: al.Name, Dir: al.Dir, Source: al.Source})
	}
	return res
}

// KnownAgentCLIs are agent CLIs info always reports in HarnessBins, profile
// or not, so the apps can tell which ones a launch would find.
var KnownAgentCLIs = []string{"claude", "codex", "pando", "opencode", "gemini", "grok", "agy"}

// harnessBins resolves every profile harness and known agent CLI the way run
// does (resolveCmd: the daemon's PATH, then envBase's PATH and the user bin
// directories), so "available" means a launch would find the binary.
// ACPAvailable/ACPPath/ACPSource/ACPVersion resolve the harness's ACP command
// the same way (resolveACP: managed adapter under acpDir, acp_cmd, then its
// fallback, e.g. npx, with ACPWarning).
func harnessBins(cfg *config.Config, acpDir string, profiles, envBase []string) []proto.HarnessBin {
	names := append(slices.Clone(KnownAgentCLIs), profiles...)
	out := []proto.HarnessBin{}
	seen := map[string]bool{}
	for _, n := range names {
		if n == "" || seen[n] || n == proto.HarnessShell {
			continue
		}
		seen[n] = true
		hb := proto.HarnessBin{Name: n}
		if p, ok := findHarness(n, envBase); ok {
			hb.Available, hb.Path = true, p
		}
		if r, err := resolveACP(cfg, acpDir, n, envBase); err == nil {
			hb.ACPAvailable, hb.ACPPath, hb.ACPSource, hb.ACPVersion = true, r.Argv[0], r.Source, r.Version
			if r.Source == config.ACPSourceNPX {
				hb.ACPWarning = "acp adapter runs through npx (downloaded on use)"
				if _, err := acpinstall.Lookup(n); err == nil {
					hb.ACPWarning += "; install it with: agentd acp install " + n
				}
			}
		}
		out = append(out, hb)
	}
	return out
}

// findHarness is resolveCmd's lookup for one bare name.
func findHarness(name string, envBase []string) (string, bool) {
	if p, err := exec.LookPath(name); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		return p, true
	}
	pathEnv := envLookup(envBase, "PATH")
	if pathEnv == "" {
		pathEnv = os.Getenv("PATH")
	} else {
		pathEnv += string(os.PathListSeparator) + os.Getenv("PATH")
	}
	home := envLookup(envBase, "HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return config.FindBinary(name, pathEnv, home)
}

// loginShell is the command of a HarnessShell session: the user's $SHELL
// (from envBase, else the daemon's environment) as a login shell, /bin/sh
// when it is unset or not an absolute executable.
func loginShell(envBase []string) []string {
	sh := envLookup(envBase, "SHELL")
	if sh == "" {
		sh = os.Getenv("SHELL")
	}
	if !filepath.IsAbs(sh) {
		sh = ""
	} else if st, err := os.Stat(sh); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		sh = ""
	}
	if sh == "" {
		sh = "/bin/sh"
	}
	return []string{sh, "-l"}
}

// resolveRun fills a RunArgs from Target/Harness with the CLI's rules
// (config.Aliases.ResolveRun). Without Target, only the harness defaults
// (command and profile) apply. Cwd keeps its meaning (absolute working
// directory) except that, with a Target, it is the base for a relative path.
func (s *Server) resolveRun(a proto.RunArgs) (proto.RunArgs, error) {
	defaulted := len(a.Cmd) == 0 && a.Harness != proto.HarnessShell
	a, err := s.resolveRunArgs(a)
	if err == nil && defaulted && len(a.Cmd) > 0 {
		// The harness binary alone: add the profile's harness_args (grok
		// --minimal). An explicit command is never changed.
		a.Cmd = append(a.Cmd, s.Cfg.Profile(a.Profile).HarnessArgs...)
	}
	return a, err
}

func (s *Server) resolveRunArgs(a proto.RunArgs) (proto.RunArgs, error) {
	if a.Harness == proto.HarnessShell && len(a.Cmd) == 0 {
		// A plain login shell (Solo terminal); "shell" is not a profile
		// unless the user made one, so the default profile applies.
		a.Cmd = loginShell(a.EnvBase)
	}
	if a.Target == "" {
		if a.Harness != "" {
			if len(a.Cmd) == 0 {
				a.Cmd = []string{a.Harness}
			}
			if a.Profile == "" {
				a.Profile = filepath.Base(a.Harness)
			}
		}
		return a, nil
	}
	aliases, err := s.currentAliases(a.EnvBase)
	if err != nil {
		return a, proto.WithCode(proto.CodeInvalid, err)
	}
	if a.Cwd != "" && !filepath.IsAbs(a.Cwd) {
		return a, proto.Errorf(proto.CodeInvalid, "run: cwd %q is not absolute", a.Cwd)
	}
	if _, isAlias := aliases.Lookup(a.Target); !isAlias && !filepath.IsAbs(a.Target) && a.Cwd == "" {
		return a, proto.Errorf(proto.CodeInvalid, "run: relative target %q needs the caller's cwd", a.Target)
	}
	spec, err := aliases.ResolveRun(config.RunRequest{
		Target: a.Target, Base: a.Cwd, Harness: a.Harness, Cmd: a.Cmd, Name: a.Name, Profile: a.Profile,
	})
	if err != nil {
		return a, proto.WithCode(proto.CodeInvalid, err)
	}
	a.Cwd, a.Name, a.Cmd, a.Profile = spec.Cwd, spec.Name, spec.Cmd, spec.Profile
	a.Target, a.Harness = "", ""
	return a, nil
}
