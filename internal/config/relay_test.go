package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTok(t *testing.T, content string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRelayTokenPrecedence(t *testing.T) {
	file := writeTok(t, "from-file\n", 0o600)
	env := func(k string) string {
		if k == "TOK" {
			return "from-env"
		}
		return ""
	}
	none := func(string) string { return "" }
	r := RelayConfig{JoinToken: "plain", JoinTokenEnv: "TOK", JoinTokenFile: file}
	if got, err := r.ResolveToken(env); got != "from-env" || err != nil {
		t.Fatalf("env set: %q %v", got, err)
	}
	if got, err := r.ResolveToken(none); got != "from-file" || err != nil {
		t.Fatalf("env unset: %q %v", got, err)
	}
	r.JoinTokenFile = ""
	if got, err := r.ResolveToken(none); got != "plain" || err != nil {
		t.Fatalf("plain: %q %v", got, err)
	}
	if got := (RelayConfig{JoinTokenFile: file}).Token(none); got != "from-file" {
		t.Fatalf("Token: %q", got)
	}
}

func TestRelayTokenFileRejected(t *testing.T) {
	none := func(string) string { return "" }
	loose := writeTok(t, "tok", 0o640)
	empty := writeTok(t, " \n", 0o600)
	cases := map[string]string{
		"group readable": loose,
		"empty":          empty,
		"missing":        filepath.Join(t.TempDir(), "nope"),
		"directory":      t.TempDir(),
		"relative":       "tok",
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			r := RelayConfig{JoinToken: "plain", JoinTokenFile: p}
			got, err := r.ResolveToken(none)
			if err == nil || !strings.Contains(err.Error(), "join_token_file") {
				t.Fatalf("want a join_token_file error, got %v", err)
			}
			if got != "plain" {
				t.Fatalf("falls back to join_token, got %q", got)
			}
		})
	}
}

func TestRelayTokenFileHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.WriteFile(filepath.Join(home, "relay-token"), []byte("tilde-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := RelayConfig{JoinTokenFile: "~/relay-token"}
	if got, err := r.ResolveToken(nil); got != "tilde-token" || err != nil {
		t.Fatalf("%q %v", got, err)
	}
}

func TestRelayValidateTokenFile(t *testing.T) {
	if err := (RelayConfig{JoinTokenFile: "rel/path"}).validate(); err == nil {
		t.Fatal("relative join_token_file must be rejected")
	}
	for _, ok := range []string{"/etc/x", "~/x"} {
		if err := (RelayConfig{JoinTokenFile: ok}).validate(); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
}
