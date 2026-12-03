package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loadTeamTOML(t *testing.T, body string) (*Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(p)
}

func TestTeamConfigDefaults(t *testing.T) {
	c, err := loadTeamTOML(t, "[team.acme]\n")
	if err != nil {
		t.Fatal(err)
	}
	tc := c.Team["acme"]
	if !tc.IsEnabled() || tc.Delivery != "mentions" || tc.Outbound != "auto" ||
		time.Duration(tc.DigestInterval) != 30*time.Minute || len(tc.SecretPatterns) != 0 {
		t.Fatalf("defaults: %+v", tc)
	}
	c, err = loadTeamTOML(t, "")
	if err != nil || len(c.Team) != 0 {
		t.Fatalf("no team: %v %v", c.Team, err)
	}
}

func TestTeamConfigValues(t *testing.T) {
	c, err := loadTeamTOML(t, `[team.acme]
enabled = false
delivery = "digest"
outbound = "review"
digest_interval = "2m"
secret_patterns = ["foo[0-9]+"]
`)
	if err != nil {
		t.Fatal(err)
	}
	tc := c.Team["acme"]
	if tc.IsEnabled() || tc.Delivery != "digest" || tc.Outbound != "review" ||
		time.Duration(tc.DigestInterval) != 2*time.Minute || tc.SecretPatterns[0] != "foo[0-9]+" {
		t.Fatalf("%+v", tc)
	}
}

func TestTeamConfigInvalid(t *testing.T) {
	cases := map[string]string{
		"[team.Acme]\n":                         "team name",
		"[team.\"a b\"]\n":                      "team name",
		"[team.a]\ndelivery = \"x\"\n":          "team.a: delivery",
		"[team.a]\noutbound = \"x\"\n":          "team.a: outbound",
		"[team.a]\ndigest_interval = \"30s\"\n": "digest_interval",
		"[team.a]\ndigest_interval = \"zzz\"\n": "",
		"[team.a]\nsecret_patterns = [\"(\"]\n": "secret_patterns[0]",
		"[team.a]\nbogus = 1\n":                 "unknown keys",
	}
	for body, want := range cases {
		_, err := loadTeamTOML(t, body)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %q", body, err, want)
		}
	}
}

func TestTeamNameLength(t *testing.T) {
	if err := ValidTeamName(strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"", strings.Repeat("a", 65), "..", ".", "A", "a/b"} {
		if ValidTeamName(n) == nil {
			t.Errorf("%q accepted", n)
		}
	}
}

func TestTeamPaths(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTD_STATE_DIR", state)
	r, err := TeamRootDir()
	if err != nil || r != filepath.Join(state, "team") {
		t.Fatal(r, err)
	}
	d, err := TeamDir("acme")
	if err != nil || d != filepath.Join(state, "team", "acme") {
		t.Fatal(d, err)
	}
	if _, err := TeamDir("../x"); err == nil {
		t.Fatal("traversal accepted")
	}
}

func TestTeamLinkRoundTrip(t *testing.T) {
	state := t.TempDir()
	t.Setenv("AGENTD_STATE_DIR", state)
	l, err := LoadTeamLink("acme")
	if err != nil || l != (TeamLink{}) {
		t.Fatal(l, err)
	}
	want := TeamLink{RelayURL: "wss://r", Route: "rt", HubKey: "k", Genesis: "ab", User: "u", Team: "acme",
		JoinedAt: time.Date(2026, 12, 2, 1, 2, 3, 0, time.UTC)}
	if err := SaveTeamLink("acme", want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadTeamLink("acme")
	if err != nil || got != want {
		t.Fatal(got, err)
	}
	p, _ := LinkFile("acme")
	assertMode(t, p, 0o600)
	assertMode(t, filepath.Dir(p), 0o700)
	// Replace leaves no temp files.
	want.User = "v"
	if err := SaveTeamLink("acme", want); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("leftovers: %v", ents)
	}
	if g, _ := LoadTeamLink("acme"); g.User != "v" {
		t.Fatal(g)
	}
}

func TestTeamRosterRaw(t *testing.T) {
	t.Setenv("AGENTD_STATE_DIR", t.TempDir())
	if r, err := LoadTeamRoster("acme"); err != nil || r != nil {
		t.Fatal(r, err)
	}
	raw := json.RawMessage(`{"head":3,"statement":{"a":1},"body":[1,2]}`)
	if err := SaveTeamRoster("acme", raw); err != nil {
		t.Fatal(err)
	}
	got, err := LoadTeamRoster("acme")
	if err != nil || string(got) != string(raw) {
		t.Fatalf("%s %v", got, err)
	}
	if SaveTeamRoster("acme", json.RawMessage(`{`)) == nil {
		t.Fatal("invalid JSON accepted")
	}
	p, _ := RosterFile("acme")
	assertMode(t, p, 0o600)
}

func TestTeamJoinsRoundTrip(t *testing.T) {
	t.Setenv("AGENTD_STATE_DIR", t.TempDir())
	f, err := LoadTeamJoins()
	if err != nil || len(f.Joins) != 0 {
		t.Fatal(f, err)
	}
	f.Joins = []TeamJoin{{Session: "codex@x", Team: "acme", Channels: []string{"backend"},
		Caps: []string{"post"}, Delivery: "all", Outbound: "review", JoinedAt: time.Unix(1700000000, 0).UTC()}}
	if err := SaveTeamJoins(f); err != nil {
		t.Fatal(err)
	}
	g, err := LoadTeamJoins()
	if err != nil || len(g.Joins) != 1 || g.Joins[0].Session != "codex@x" || g.Joins[0].Channels[0] != "backend" {
		t.Fatal(g, err)
	}
	p, _ := JoinsFile()
	assertMode(t, p, 0o600)
}

func TestTeamStatePermissionErrors(t *testing.T) {
	t.Setenv("AGENTD_STATE_DIR", t.TempDir())
	if err := SaveTeamLink("acme", TeamLink{Team: "acme"}); err != nil {
		t.Fatal(err)
	}
	p, _ := LinkFile("acme")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTeamLink("acme"); err == nil || !strings.Contains(err.Error(), "permissions") {
		t.Fatalf("group-readable file: %v", err)
	}
	os.Chmod(p, 0o600)
	os.Chmod(filepath.Dir(p), 0o755)
	if _, err := LoadTeamLink("acme"); err == nil {
		t.Fatal("open dir accepted on load")
	}
	if err := SaveTeamLink("acme", TeamLink{}); err == nil {
		t.Fatal("open dir accepted on save")
	}
}

func assertMode(t *testing.T, p string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != want {
		t.Fatalf("%s mode %v, want %v", p, fi.Mode().Perm(), want)
	}
}
