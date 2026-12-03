package main

import (
	"bytes"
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
