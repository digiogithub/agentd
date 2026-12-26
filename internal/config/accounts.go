package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Default detection lists of [accounts] (plan
// docs/plans/agentd/plans/session-account_plan.md). cma exports
// CMA_ACTIVE_PROFILE (non-secret) to the claude it runs, also for token
// profiles that share one config dir.
var (
	DefaultAccountEnv       = []string{"CMA_ACTIVE_PROFILE", "AGENTD_ACCOUNT"}
	DefaultAccountDirs      = []string{"CLAUDE_CONFIG_DIR", "CODEX_HOME"}
	DefaultAccountArgvFlags = []string{"--profile"}
)

// AccountLabel is the session label that names the account explicitly
// (wins over detection).
const AccountLabel = "agentd.account"

var (
	accountIDRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	accountEnvRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	accountColor = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	// secretish env names are never read, whatever the config says.
	secretishEnv = regexp.MustCompile(`(?i)(TOKEN|SECRET|KEY|PASS|CRED|AUTH)`)
)

// AccountsConfig is [accounts]: how the daemon tells which account (profile
// of the harness) a session runs under. Env, Dirs and ArgvFlags replace the
// defaults when set ([] disables that layer); the other keys are
// [accounts.<id>] tables.
type AccountsConfig struct {
	Env       *[]string `toml:"env"`
	Dirs      *[]string `toml:"dirs"`
	ArgvFlags *[]string `toml:"argv_flags"`
	// Accounts maps an account id to its label, colour and matches.
	Accounts map[string]AccountConfig `toml:"-"`
}

// AccountConfig is [accounts.<id>].
type AccountConfig struct {
	// Match lists detected ids or config dir paths (~ expanded, path.Match
	// globs) that are this account.
	Match []string `toml:"match"`
	Label string   `toml:"label"`
	Color string   `toml:"color"`
}

// UnmarshalTOML splits the list keys from the [accounts.<id>] tables.
func (a *AccountsConfig) UnmarshalTOML(v any) error {
	m, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("[accounts] must be a table")
	}
	strs := func(k string, x any) (*[]string, error) {
		arr, ok := x.([]any)
		if !ok {
			return nil, fmt.Errorf("[accounts] %s must be an array of strings", k)
		}
		out := []string{}
		for _, e := range arr {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("[accounts] %s must be an array of strings", k)
			}
			out = append(out, s)
		}
		return &out, nil
	}
	for k, x := range m {
		var err error
		switch k {
		case "env":
			a.Env, err = strs(k, x)
		case "dirs":
			a.Dirs, err = strs(k, x)
		case "argv_flags":
			a.ArgvFlags, err = strs(k, x)
		default:
			t, ok := x.(map[string]any)
			if !ok {
				return fmt.Errorf("[accounts] unknown key %q", k)
			}
			var ac AccountConfig
			for tk, tv := range t {
				switch tk {
				case "match":
					p, err := strs("accounts."+k+".match", tv)
					if err != nil {
						return err
					}
					ac.Match = *p
				case "label", "color":
					s, ok := tv.(string)
					if !ok {
						return fmt.Errorf("[accounts.%s] %s must be a string", k, tk)
					}
					if tk == "label" {
						ac.Label = s
					} else {
						ac.Color = s
					}
				default:
					return fmt.Errorf("[accounts.%s] unknown key %q", k, tk)
				}
			}
			if a.Accounts == nil {
				a.Accounts = map[string]AccountConfig{}
			}
			a.Accounts[k] = ac
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (a *AccountsConfig) validate() error {
	for _, l := range []struct {
		k string
		v *[]string
	}{{"env", a.Env}, {"dirs", a.Dirs}} {
		if l.v == nil {
			continue
		}
		for _, n := range *l.v {
			if !accountEnvRe.MatchString(n) {
				return fmt.Errorf("[accounts] %s: %q is not an environment variable name", l.k, n)
			}
			if secretishEnv.MatchString(n) {
				return fmt.Errorf("[accounts] %s: %q looks like a secret; it is never read", l.k, n)
			}
		}
	}
	if a.ArgvFlags != nil {
		for _, f := range *a.ArgvFlags {
			if !strings.HasPrefix(f, "-") || strings.ContainsAny(f, "= \t") {
				return fmt.Errorf("[accounts] argv_flags: %q is not a flag", f)
			}
		}
	}
	for id, ac := range a.Accounts {
		if !accountIDRe.MatchString(id) {
			return fmt.Errorf("[accounts.%s] invalid id (use [A-Za-z0-9._-], at most 64)", id)
		}
		if ac.Color != "" && !accountColor.MatchString(ac.Color) {
			return fmt.Errorf("[accounts.%s] color %q is not #RRGGBB", id, ac.Color)
		}
		if len([]rune(ac.Label)) > 64 {
			return fmt.Errorf("[accounts.%s] label longer than 64 characters", id)
		}
		for _, m := range ac.Match {
			if _, err := filepath.Match(expandHome(m), "x"); err != nil {
				return fmt.Errorf("[accounts.%s] match %q: %v", id, m, err)
			}
		}
	}
	return nil
}

// EnvVars, DirVars and Flags return the effective detection lists.
func (a *AccountsConfig) EnvVars() []string { return orDefault(a.Env, DefaultAccountEnv) }

// DirVars returns the config dir variables of the dir layer.
func (a *AccountsConfig) DirVars() []string { return orDefault(a.Dirs, DefaultAccountDirs) }

// Flags returns the argv flags of the argv layer.
func (a *AccountsConfig) Flags() []string { return orDefault(a.ArgvFlags, DefaultAccountArgvFlags) }

func orDefault(v *[]string, def []string) []string {
	if v == nil {
		return def
	}
	return *v
}

// ValidAccountID reports whether id is a usable account id.
func ValidAccountID(id string) bool { return accountIDRe.MatchString(id) }

// Resolve maps a detected id (and, for the dir layer, the config dir it came
// from) to the configured account: an [accounts.<id>] whose match lists the
// id or a glob of the dir wins, then the table named like the id. ok false =
// not configured (id is returned unchanged with no label or colour).
func (a *AccountsConfig) Resolve(id, dir string) (rid string, ac AccountConfig, ok bool) {
	for cid, c := range a.Accounts {
		for _, m := range c.Match {
			if m == id {
				return cid, c, true
			}
			if dir != "" && strings.ContainsAny(m, "/~") {
				if hit, _ := filepath.Match(filepath.Clean(expandHome(m)), filepath.Clean(dir)); hit {
					return cid, c, true
				}
			}
		}
	}
	if c, found := a.Accounts[id]; found {
		return id, c, true
	}
	return id, AccountConfig{}, false
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, strings.TrimPrefix(p, "~"))
		}
	}
	return p
}
