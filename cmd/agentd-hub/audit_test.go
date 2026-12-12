package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditVerifyCommand(t *testing.T) {
	dir := t.TempDir()
	var out, errw bytes.Buffer
	if err := run([]string{"init", "--state", dir, "--team", "acme", "--relay", "https://relay.example.org"}, &out, &errw); err != nil {
		t.Fatalf("init: %v", err)
	}
	out.Reset()
	if err := run([]string{"audit", "verify", "--state", dir}, &out, &errw); err != nil || !strings.Contains(out.String(), "1 entries") {
		t.Fatalf("verify: %q %v", out.String(), err)
	}
	p := filepath.Join(dir, "audit.log")
	b, _ := os.ReadFile(p)
	// A second line whose prev is wrong breaks the chain.
	_ = os.WriteFile(p, append(b, []byte(`{"event":"x","prev":"deadbeef"}`+"\n")...), 0o600)
	if err := run([]string{"audit", "verify", "--state", dir}, &out, &errw); err == nil || !strings.Contains(err.Error(), "chain broken") {
		t.Fatalf("broken chain not reported: %v", err)
	}
}

// TestSeveralTeamsInOneState: init with another team adds it beside the first.
func TestSeveralTeamsInOneState(t *testing.T) {
	dir := t.TempDir()
	do := func(args ...string) (string, error) {
		var out, errw bytes.Buffer
		err := run(args, &out, &errw)
		return out.String(), err
	}
	for _, tm := range []string{"acme", "zeta", "acme"} { // acme again: a fresh invite, not another dir
		if _, err := do("init", "--state", dir, "--team", tm, "--relay", "https://relay.example.org"); err != nil {
			t.Fatalf("init %s: %v", tm, err)
		}
	}
	if _, err := do("init", "--state", dir, "--team", "..", "--relay", "https://relay.example.org"); err == nil {
		t.Fatal("team name that is no directory name accepted")
	}
	out, err := do("ls", "--state", dir, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var ls []struct{ Dir, Team, Route string }
	if err := json.Unmarshal([]byte(out), &ls); err != nil || len(ls) != 2 || ls[0].Dir != dir || ls[0].Team != "acme" ||
		ls[1].Dir != filepath.Join(dir, "teams", "zeta") || ls[1].Team != "zeta" || ls[0].Route == ls[1].Route {
		t.Fatalf("ls %s %v", out, err)
	}
	if out, err := do("status", "--state", dir, "--team", "zeta"); err != nil || !strings.Contains(out, "zeta") || strings.Contains(out, "acme") {
		t.Fatalf("status --team: %q %v", out, err)
	}
	if out, err := do("status", "--state", dir); err != nil || !strings.Contains(out, "zeta") || !strings.Contains(out, "acme") {
		t.Fatalf("status: %q %v", out, err)
	}
	if _, err := do("status", "--state", dir, "--json"); err == nil {
		t.Fatal("status --json of several teams")
	}
	if _, err := do("status", "--state", dir, "--team", "nope"); err == nil {
		t.Fatal("unknown team")
	}
	if out, err := do("audit", "verify", "--state", dir); err != nil || !strings.Contains(out, "zeta: audit chain ok") {
		t.Fatalf("audit: %q %v", out, err)
	}
}
