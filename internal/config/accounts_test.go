package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadAccounts(t *testing.T, body string) (*Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(p)
}

func TestAccountsDefaults(t *testing.T) {
	c := Default()
	if got := strings.Join(c.Accounts.EnvVars(), ","); got != "CMA_ACTIVE_PROFILE,AGENTD_ACCOUNT" {
		t.Fatalf("env = %s", got)
	}
	if got := strings.Join(c.Accounts.DirVars(), ","); got != "CLAUDE_CONFIG_DIR,CODEX_HOME" {
		t.Fatalf("dirs = %s", got)
	}
	if id, _, ok := c.Accounts.Resolve("trabajo", ""); ok || id != "trabajo" {
		t.Fatalf("resolve unconfigured = %s %v", id, ok)
	}
}

func TestAccountsLoad(t *testing.T) {
	home, _ := os.UserHomeDir()
	c, err := loadAccounts(t, `
[accounts]
env = ["MY_PROFILE"]
argv_flags = []

[accounts.work]
match = ["trabajo", "~/.claude-accounts/profiles/*"]
label = "Trabajo"
color = "#E67E22"

[accounts.personal]
label = "Personal"
`)
	if err != nil {
		t.Fatal(err)
	}
	a := c.Accounts
	if got := strings.Join(a.EnvVars(), ","); got != "MY_PROFILE" {
		t.Fatalf("env = %s", got)
	}
	if len(a.Flags()) != 0 || len(a.DirVars()) != 2 {
		t.Fatalf("flags %v dirs %v", a.Flags(), a.DirVars())
	}
	if id, ac, ok := a.Resolve("trabajo", ""); !ok || id != "work" || ac.Color != "#E67E22" || ac.Label != "Trabajo" {
		t.Fatalf("by id: %s %+v %v", id, ac, ok)
	}
	if id, _, ok := a.Resolve("x", filepath.Join(home, ".claude-accounts/profiles/x")); !ok || id != "work" {
		t.Fatalf("by dir: %s %v", id, ok)
	}
	if id, ac, ok := a.Resolve("personal", ""); !ok || id != "personal" || ac.Label != "Personal" {
		t.Fatalf("by name: %s %+v %v", id, ac, ok)
	}
}

func TestAccountsInvalid(t *testing.T) {
	for _, body := range []string{
		"[accounts]\nenv = [\"CLAUDE_CODE_OAUTH_TOKEN\"]\n",
		"[accounts]\ndirs = [\"bad name\"]\n",
		"[accounts]\nargv_flags = [\"profile\"]\n",
		"[accounts.w]\ncolor = \"red\"\n",
		"[accounts.w]\nfoo = 1\n",
		"[accounts.\"bad id\"]\nlabel = \"x\"\n",
		"[accounts]\nfoo = 1\n",
	} {
		if _, err := loadAccounts(t, body); err == nil {
			t.Errorf("no error for %q", body)
		}
	}
}
