package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestDirAccountID(t *testing.T) {
	for dir, want := range map[string]string{
		"/home/u/.claude-accounts/profiles/trabajo": "trabajo",
		"/home/u/.claude-trabajo":                   "trabajo",
		"/home/u/.codex-personal/":                  "personal",
		"/home/u/.claude":                           "",
		"/home/u/.codex":                            "",
		"/srv/acme/claude-cfg":                      "claude-cfg",
		"/home/u/.work":                             "work",
		"/home/u/profiles/bad id":                   "",
	} {
		if got := dirAccountID(dir); got != want {
			t.Errorf("dirAccountID(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestDetectAccountLayers(t *testing.T) {
	def := &config.AccountsConfig{}
	cases := []struct {
		name string
		in   accountInput
		want *proto.SessionAccount
	}{
		{"none", accountInput{argv: []string{"claude"}}, nil},
		{"label wins", accountInput{
			label: "manual",
			envs:  []map[string]string{{"CMA_ACTIVE_PROFILE": "trabajo"}},
		}, &proto.SessionAccount{ID: "manual", Source: proto.AccountSourceLabel}},
		{"bad label ignored", accountInput{
			label: "no spaces allowed",
			envs:  []map[string]string{{"CMA_ACTIVE_PROFILE": "trabajo"}},
		}, &proto.SessionAccount{ID: "trabajo", Source: proto.AccountSourceEnv}},
		{"env nearest process first", accountInput{
			envs: []map[string]string{{"CLAUDE_CONFIG_DIR": "/h/.claude-x"}, {"CMA_ACTIVE_PROFILE": "deep"}},
		}, &proto.SessionAccount{ID: "deep", Source: proto.AccountSourceEnv}},
		{"marker var order", accountInput{
			envs: []map[string]string{{"AGENTD_ACCOUNT": "b"}, {"CMA_ACTIVE_PROFILE": "a"}},
		}, &proto.SessionAccount{ID: "a", Source: proto.AccountSourceEnv}},
		{"dir", accountInput{
			envs: []map[string]string{{"CLAUDE_CONFIG_DIR": "/h/.claude-accounts/profiles/trabajo"}},
		}, &proto.SessionAccount{ID: "trabajo", Source: proto.AccountSourceDir}},
		{"default dir skipped, codex next", accountInput{
			envs: []map[string]string{{"CLAUDE_CONFIG_DIR": "/h/.claude"}, {"CODEX_HOME": "/h/.codex-w"}},
		}, &proto.SessionAccount{ID: "w", Source: proto.AccountSourceDir}},
		{"relative dir ignored", accountInput{
			envs: []map[string]string{{"CLAUDE_CONFIG_DIR": "rel/.claude-x"}},
		}, nil},
		{"argv", accountInput{argv: []string{"cma", "claude", "--profile", "trabajo", "--", "--model", "x"}},
			&proto.SessionAccount{ID: "trabajo", Source: proto.AccountSourceArgv}},
		{"argv =", accountInput{argv: []string{"tool", "--profile=p2"}},
			&proto.SessionAccount{ID: "p2", Source: proto.AccountSourceArgv}},
		{"argv after -- ignored", accountInput{argv: []string{"cma", "claude", "--", "--profile", "x"}}, nil},
	}
	for _, c := range cases {
		got := detectAccount(def, c.in)
		if !sameAccount(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestDetectAccountConfigured(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(`
[accounts]
argv_flags = []
[accounts.work]
match = ["trabajo", "/h/.claude-accounts/profiles/*"]
label = "Trabajo"
color = "#E67E22"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	a := &c.Accounts
	got := detectAccount(a, accountInput{envs: []map[string]string{{"CMA_ACTIVE_PROFILE": "trabajo"}}})
	want := &proto.SessionAccount{ID: "work", Label: "Trabajo", Color: "#E67E22", Source: proto.AccountSourceEnv}
	if !sameAccount(got, want) {
		t.Fatalf("env: %+v", got)
	}
	got = detectAccount(a, accountInput{envs: []map[string]string{{"CLAUDE_CONFIG_DIR": "/h/.claude-accounts/profiles/zz"}}})
	if got == nil || got.ID != "work" || got.Source != proto.AccountSourceDir {
		t.Fatalf("dir glob: %+v", got)
	}
	if got := detectAccount(a, accountInput{argv: []string{"x", "--profile", "p"}}); got != nil {
		t.Fatalf("argv layer disabled: %+v", got)
	}
}
