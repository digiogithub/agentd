package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

// Session account (plan docs/plans/agentd/plans/session-account_plan.md):
// which account (harness profile) a session runs under, for clients to
// paint. First layer that answers wins: the agentd.account label, a marker
// variable in the session's process tree (CMA_ACTIVE_PROFILE...), a config
// dir variable (CLAUDE_CONFIG_DIR, CODEX_HOME), a --profile flag of the
// command. Only the named variables are read; values are never logged.

var (
	accountSweep = 10 * time.Second // refresh of running sessions
	accountLate  = 3 * time.Second  // extra refresh after a start (the wrapper execs the harness)
)

// harnessDefaultDirs are config dir base names that mean "no profile".
var harnessDefaultDirs = map[string]bool{".claude": true, ".codex": true}

// accountInput is what detection looks at. envs holds, nearest process
// first, the marker and dir variables of each process of the session's tree
// (only the configured names), then the session spec's own.
type accountInput struct {
	label string
	envs  []map[string]string
	argv  []string
}

// detectAccount applies the layers to in (pure).
func detectAccount(cfg *config.AccountsConfig, in accountInput) *proto.SessionAccount {
	mk := func(id, dir, source string) *proto.SessionAccount {
		rid, ac, _ := cfg.Resolve(id, dir)
		return &proto.SessionAccount{ID: rid, Label: ac.Label, Color: ac.Color, Source: source}
	}
	if id := strings.TrimSpace(in.label); config.ValidAccountID(id) {
		return mk(id, "", proto.AccountSourceLabel)
	}
	for _, k := range cfg.EnvVars() {
		for _, env := range in.envs {
			if id := strings.TrimSpace(env[k]); config.ValidAccountID(id) {
				return mk(id, "", proto.AccountSourceEnv)
			}
		}
	}
	for _, k := range cfg.DirVars() {
		for _, env := range in.envs {
			d := env[k]
			if !filepath.IsAbs(d) {
				continue
			}
			if id := dirAccountID(d); id != "" {
				return mk(id, filepath.Clean(d), proto.AccountSourceDir)
			}
		}
	}
	for _, f := range cfg.Flags() {
		for i, a := range in.argv {
			var v string
			switch {
			case a == "--":
				i = len(in.argv) // flags of the wrapper only come before "--"
			case a == f && i+1 < len(in.argv):
				v = in.argv[i+1]
			case strings.HasPrefix(a, f+"="):
				v = strings.TrimPrefix(a, f+"=")
			}
			if i == len(in.argv) {
				break
			}
			if config.ValidAccountID(v) {
				return mk(v, "", proto.AccountSourceArgv)
			}
		}
	}
	return nil
}

// dirAccountID names the account of a config dir: <id> of .../profiles/<id>,
// x of .claude-x / .codex-x, else the base name without a leading dot; ""
// for a harness default dir.
func dirAccountID(dir string) string {
	dir = filepath.Clean(dir)
	base := filepath.Base(dir)
	if filepath.Base(filepath.Dir(dir)) == "profiles" {
		return validOr(base)
	}
	if harnessDefaultDirs[base] {
		return ""
	}
	for p := range harnessDefaultDirs {
		if rest, ok := strings.CutPrefix(base, p+"-"); ok {
			return validOr(rest)
		}
	}
	return validOr(strings.TrimPrefix(base, "."))
}

func validOr(id string) string {
	if config.ValidAccountID(id) {
		return id
	}
	return ""
}

func (s *Server) accountsCfg() *config.AccountsConfig {
	if s.Cfg == nil {
		return &config.AccountsConfig{}
	}
	return &s.Cfg.Accounts
}

// accountInputOf gathers e's detection input. children may be nil (one
// /proc scan is then done for this entry only).
func (s *Server) accountInputOf(e *entry, children map[int][]int) accountInput {
	cfg := s.accountsCfg()
	keys := append(append([]string{}, cfg.EnvVars()...), cfg.DirVars()...)
	sp := e.spec()
	in := accountInput{argv: sp.Cmd}
	e.mu.Lock()
	in.label = e.labels[config.AccountLabel]
	e.mu.Unlock()
	if pid := e.pid(); pid > 0 && e.exitedAt.Load() == 0 && len(keys) > 0 {
		if children == nil {
			children = procChildren()
		}
		for _, p := range descendantsIn(children, pid, chatMaxProcs) {
			if env := procEnvValues(p, keys); len(env) > 0 {
				in.envs = append(in.envs, env)
			}
		}
	}
	spec := envMap(sp)
	own := map[string]string{}
	for _, k := range keys {
		if v := spec[k]; v != "" {
			own[k] = v
		}
	}
	in.envs = append(in.envs, own)
	return in
}

// refreshAccount recomputes e's account and publishes session.account when
// it changed. Exited sessions keep the last one.
func (s *Server) refreshAccount(e *entry, children map[int][]int) {
	if e.exitedAt.Load() != 0 && e.accountDone.Load() {
		return
	}
	acc := detectAccount(s.accountsCfg(), s.accountInputOf(e, children))
	old := e.account.Swap(acc)
	first := !e.accountDone.Swap(true)
	if sameAccount(old, acc) || (first && acc == nil) {
		return
	}
	s.publish(proto.EvSessionAccount, e.name(), proto.AccountData{Account: acc})
}

// accountOf is e's account for SessionInfo (computed on first use).
func (s *Server) accountOf(e *entry) *proto.SessionAccount {
	if !e.accountDone.Load() {
		s.refreshAccount(e, nil)
	}
	if a := e.account.Load(); a != nil {
		c := *a
		return &c
	}
	return nil
}

func sameAccount(a, b *proto.SessionAccount) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// startAccounts refreshes the accounts of running sessions until ctx
// ends: new sessions on the next accountLate ticks (the wrapper execs the
// harness after the start; three refreshes each), all of them every
// accountSweep. No bus subscription: one /proc scan per tick with work.
func (s *Server) startAccounts(ctx context.Context) {
	late, sweep := accountLate, accountSweep
	go func() {
		tl := time.NewTicker(late)
		defer tl.Stop()
		ts := time.NewTicker(sweep)
		defer ts.Stop()
		young := map[*entry]int{} // refreshes done by the late ticker
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.done:
				return
			case <-tl.C:
				var todo []*entry
				live := map[*entry]bool{}
				for _, e := range s.sortedEntries() {
					live[e] = true
					if e.exitedAt.Load() == 0 && young[e] < 3 {
						young[e]++
						todo = append(todo, e)
					}
				}
				for e := range young {
					if !live[e] {
						delete(young, e)
					}
				}
				if len(todo) > 0 {
					children := procChildren()
					for _, e := range todo {
						s.refreshAccount(e, children)
					}
				}
			case <-ts.C:
				children := procChildren()
				for _, e := range s.sortedEntries() {
					if e.exitedAt.Load() == 0 {
						s.refreshAccount(e, children)
					}
				}
			}
		}
	}()
}
