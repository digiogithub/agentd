package client

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDialAutoNoAutostart(t *testing.T) {
	t.Setenv(NoAutostartEnv, "1")
	sock := filepath.Join(t.TempDir(), "agentd.sock")
	// Exe points at a program that must never run: autostart is off.
	_, err := DialAuto(sock, AutoOptions{Exe: "/nonexistent/agentd-must-not-start"})
	if err == nil || !strings.Contains(err.Error(), "autostart is off") {
		t.Fatalf("err = %v, want autostart is off", err)
	}
	for v, want := range map[string]bool{"": false, "0": false, "true": true, "YES": true, "on": true, "no": false} {
		t.Setenv(NoAutostartEnv, v)
		if got := NoAutostart(); got != want {
			t.Fatalf("NoAutostart(%q) = %v, want %v", v, got, want)
		}
	}
}
