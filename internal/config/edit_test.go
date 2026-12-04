package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const editSample = `# agentd config
[run]
log_max_mb = 10 # keep logs small

ghost = [
  [1, 2],
  [3],
]

[relay]
# the relay
enabled = true
url = "https://relay.example.com"
join_token = "inline-secret"

# Profiles below.
[profiles.claude]
idle_ms = 2000
note = """
[push]
not a header
"""

[team.acme]
delivery = "digest"
`

func TestScanHeadersIgnoresArraysAndStrings(t *testing.T) {
	hs, err := scanHeaders([]byte(editSample))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hs {
		got = append(got, strings.Join(h.keys, "."))
	}
	if strings.Join(got, ",") != "run,relay,profiles.claude,team.acme" {
		t.Fatalf("headers = %v", got)
	}
}

func TestRewriteTablesReplacesAndAppends(t *testing.T) {
	// The sample is not a loadable config (unknown keys); RewriteTables only
	// needs valid TOML.
	en := false
	out, err := RewriteTables([]byte(editSample), TableEdit{
		Relay: &RelayConfig{Enabled: true, URL: "https://r2.example.com", JoinTokenFile: "~/.config/agentd/relay-join-token"},
		Push:  &PushConfig{Enabled: true, On: []string{"question"}, Debounce: Duration(time.Minute)},
		Teams: map[string]TeamConfig{"acme": {Delivery: "all"}, "beta": {Enabled: &en}},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{
		"# agentd config\n[run]\nlog_max_mb = 10 # keep logs small\n",
		"[relay]\n# the relay\nenabled = true\nurl = \"https://r2.example.com\"\njoin_token_file = \"~/.config/agentd/relay-join-token\"\n\n# Profiles below.\n[profiles.claude]",
		"note = \"\"\"\n[push]\nnot a header\n\"\"\"\n",
		"[team.acme]\ndelivery = \"all\"\n\n[push]",
		"[push]\nenabled = true\non = [\"question\"]\ndebounce = \"1m0s\"\n",
		"[team.beta]\nenabled = false\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "inline-secret") || strings.Contains(s, "relay.example.com") {
		t.Errorf("old relay values kept:\n%s", s)
	}
}

func TestRewriteTablesRefusesOutsideKeys(t *testing.T) {
	for _, doc := range []string{
		"relay.url = \"https://x\"\n[run]\nlog_max_mb = 1\n",
		"relay = { url = \"https://x\" }\n",
		"[team]\nacme = { delivery = \"all\" }\n",
		"[team]\nacme.delivery = \"all\"\n",
	} {
		_, err := RewriteTables([]byte(doc), TableEdit{Relay: &RelayConfig{}, Teams: map[string]TeamConfig{"acme": {}}})
		if err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("doc %q: err = %v", doc, err)
		}
	}
	// Sub-tables of a managed table are refused too.
	if _, err := RewriteTables([]byte("[push]\nenabled = true\n[push.x]\na = 1\n"), TableEdit{Push: &PushConfig{}}); err == nil {
		t.Error("push sub-table accepted")
	}
	// A team table not edited may use any form.
	if _, err := RewriteTables([]byte("team.other.delivery = \"all\"\n"), TableEdit{Teams: map[string]TeamConfig{"acme": {}}}); err != nil {
		t.Errorf("other team: %v", err)
	}
}

func TestTomlStringRoundTrip(t *testing.T) {
	weird := "a\"b\\c\nd\te\x01ü"
	out, err := RewriteTables(nil, TableEdit{Relay: &RelayConfig{Label: weird}})
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "c.toml")
	if err := os.WriteFile(p, out, 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Relay.Label != weird {
		t.Fatalf("label = %q", c.Relay.Label)
	}
}

func TestEditFileBackupModeAndLoad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.toml")
	orig := "# mine\n[run]\nlog_max_mb = 7\n\n[push]\nenabled = false # old\n"
	if err := os.WriteFile(p, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}
	backup, cfg, err := EditFile(p, TableEdit{
		Push:  &PushConfig{Enabled: true, AndroidMode: "data"},
		Teams: map[string]TeamConfig{"acme": {Outbound: "review", SecretPatterns: []string{`sk-[a-z]+`}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if backup != p+".bak" {
		t.Fatalf("backup = %q", backup)
	}
	if b, _ := os.ReadFile(backup); string(b) != orig {
		t.Fatalf("backup content = %q", b)
	}
	if fi, _ := os.Stat(backup); fi.Mode().Perm() != 0o600 {
		t.Fatalf("backup mode = %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
	if !cfg.Push.Enabled || cfg.Push.AndroidMode != "data" || cfg.Run.LogMaxMB == nil || *cfg.Run.LogMaxMB != 7 {
		t.Fatalf("cfg = %+v", cfg.Push)
	}
	c2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c2.Team["acme"].Outbound != "review" || !c2.Team["acme"].IsEnabled() {
		t.Fatalf("team = %+v", c2.Team["acme"])
	}
	b, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(b), "# mine\n[run]\nlog_max_mb = 7\n\n[push]\nenabled = true # old\n") {
		t.Fatalf("file:\n%s", b)
	}
	// Second edit changes only the team; push stays as written.
	if _, _, err := EditFile(p, TableEdit{Teams: map[string]TeamConfig{"acme": {Delivery: "digest"}}}); err != nil {
		t.Fatal(err)
	}
	c3, _ := Load(p)
	if c3.Team["acme"].Delivery != "digest" || c3.Team["acme"].Outbound != "auto" || c3.Push.AndroidMode != "data" {
		t.Fatalf("after 2nd edit: %+v %+v", c3.Team["acme"], c3.Push)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("leftover files: %v", entries)
	}
}

func TestEditFileNewFileAndInvalid(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sub")
	p := filepath.Join(dir, "config.toml")
	backup, _, err := EditFile(p, TableEdit{Relay: &RelayConfig{Enabled: true, URL: "wss://relay.example.com", MaxScope: "admin"}})
	if err != nil || backup != "" {
		t.Fatalf("backup %q err %v", backup, err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(dir); fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v", fi.Mode().Perm())
	}
	before, _ := os.ReadFile(p)
	for _, e := range []TableEdit{
		{Relay: &RelayConfig{Enabled: true}},                                          // url missing
		{Relay: &RelayConfig{URL: "http://example.com"}},                              // plain http
		{Push: &PushConfig{On: []string{"nope"}}},                                     // reason
		{Push: &PushConfig{CredentialsFile: "rel/path.json"}},                         // not absolute
		{Teams: map[string]TeamConfig{"Bad": {}}},                                     // name
		{Teams: map[string]TeamConfig{"ok": {Delivery: "loud"}}},                      // delivery
		{Teams: map[string]TeamConfig{"ok": {SecretPatterns: []string{"("}}}},         // regexp
		{Teams: map[string]TeamConfig{"ok": {DigestInterval: Duration(time.Second)}}}, // < 1m
	} {
		if _, _, err := EditFile(p, e); err == nil {
			t.Errorf("edit %+v accepted", e)
		}
	}
	if after, _ := os.ReadFile(p); string(after) != string(before) {
		t.Fatal("file changed by a refused edit")
	}
}

func TestPushReasonsMatchValidation(t *testing.T) {
	if len(PushReasons()) != len(pushReasons) {
		t.Fatal("PushReasons out of sync")
	}
	for _, r := range PushReasons() {
		if !pushReasons[r] {
			t.Fatalf("%q not accepted", r)
		}
	}
}

func TestRewriteTablesKeepsComments(t *testing.T) {
	doc := `# top
[push]
# Push through FCM.
enabled = false   # off for now
credentials_file = "~/fcm.json" # service account
# Reasons that notify:
on = [
  "question", # agents asking
  "permission",
]
debounce = "30s"
custom_note = "unknown key stays"

# Teams below.
[team.acme]
# Acme team
delivery = "digest" # quiet
`
	out, err := RewriteTables([]byte(doc), TableEdit{
		Push:  &PushConfig{Enabled: true, CredentialsFile: "~/fcm.json", On: []string{"question", "permission"}, Debounce: Duration(30 * time.Second), AndroidMode: "notification", HostLabel: "estudio"},
		Teams: map[string]TeamConfig{"acme": {Delivery: "all", Outbound: "auto"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `# top
[push]
# Push through FCM.
enabled = true   # off for now
credentials_file = "~/fcm.json" # service account
# Reasons that notify:
on = [
  "question", # agents asking
  "permission",
]
debounce = "30s"
custom_note = "unknown key stays"
host_label = "estudio"

# Teams below.
[team.acme]
# Acme team
delivery = "all" # quiet
`
	if string(out) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
	// Removing a key drops only its line.
	out, err = RewriteTables(out, TableEdit{Push: &PushConfig{Enabled: true, CredentialsFile: "~/fcm.json", On: []string{"question"}}})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, w := range []string{"# Push through FCM.\n", "enabled = true   # off for now\n", "# Reasons that notify:\non = [\"question\"]\n", "custom_note", "# Acme team\n"} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in:\n%s", w, s)
		}
	}
	if strings.Contains(s, "debounce") && !strings.Contains(s, "debounce = \"30s\"") || strings.Contains(s, "host_label") {
		t.Errorf("removed keys kept:\n%s", s)
	}
}
