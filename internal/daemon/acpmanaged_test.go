package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/acpinstall"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/testutil"
)

// fakeManaged lays out a managed claude adapter install of version v under
// dir whose bin is the fake ACP agent, and points current at it.
func fakeManaged(t *testing.T, dir, v string) string {
	t.Helper()
	vdir := filepath.Join(dir, "claude", v)
	bin := filepath.Join(vdir, "node_modules", "@agentclientprotocol", "claude-agent-acp", "dist", "index.js")
	if err := os.MkdirAll(filepath.Dir(bin), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(testutil.BuildFakeACP(t), bin); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(acpinstall.Manifest{Harness: "claude", Package: "@agentclientprotocol/claude-agent-acp", Version: v,
		Integrity: "sha512-x", Bin: bin, InstalledAt: time.Now()})
	if err := os.WriteFile(filepath.Join(vdir, "agentd-acp.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := acpinstall.Use(dir, "claude", v); err != nil {
		t.Fatal(err)
	}
	return bin
}

// The built-in claude profile runs the managed adapter, reports it in
// harness_bins and SessionInfo.acp, saves its version, and restore falls back
// to the current install when that version is gone.
func TestACPManagedAdapter(t *testing.T) {
	acpDir := t.TempDir()
	bin1 := fakeManaged(t, acpDir, "1.0.0")
	cfg := config.Default()
	e := startServer(t, cfg, func(s *daemon.Server) { withLastSessions(s); s.ACPDir = acpDir })
	path, _ := config.LastSessionsPath()
	c := e.dial(t)

	inf, err := c.Info()
	if err != nil {
		t.Fatal(err)
	}
	var hb proto.HarnessBin
	for _, h := range inf.HarnessBins {
		if h.Name == "claude" {
			hb = h
		}
	}
	if !hb.ACPAvailable || hb.ACPSource != config.ACPSourceManaged || hb.ACPVersion != "1.0.0" || hb.ACPPath != bin1 || hb.ACPWarning != "" {
		t.Fatalf("harness_bins claude: %+v", hb)
	}

	info, err := c.Run(proto.RunArgs{Name: "m1", Harness: "claude", Cwd: t.TempDir(), Mode: proto.RunModeACP})
	if err != nil {
		t.Fatal(err)
	}
	if info.Cmd[0] != bin1 || info.ACP == nil || info.ACP.AdapterVersion != "1.0.0" {
		t.Fatalf("run: cmd %v acp %+v", info.Cmd, info.ACP)
	}
	waitACPStatus(t, c, "m1", "idle")
	shutdownWithin(t, e.srv, 15*time.Second)
	raw, _ := os.ReadFile(path)
	var f daemon.LastSessionsFile
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Sessions) != 1 || f.Sessions[0].ACPAdapterVersion != "1.0.0" {
		t.Fatalf("saved: %s %v", raw, err)
	}

	// 1.1.0 becomes current and 1.0.0 is removed: restore uses 1.1.0.
	bin2 := fakeManaged(t, acpDir, "1.1.0")
	if _, err := acpinstall.Remove(acpDir, "claude", "1.0.0", false); err != nil {
		t.Fatal(err)
	}
	e2 := startServer(t, cfg, func(s *daemon.Server) { s.LastSessionsFile = path; s.ACPDir = acpDir })
	c2 := e2.dial(t)
	res, err := c2.Restore(proto.RestoreArgs{})
	if err != nil || len(res.Sessions) != 1 || !res.Sessions[0].Started || res.Sessions[0].Cmd[0] != bin2 ||
		!strings.Contains(res.Sessions[0].Warning, "1.0.0 is no longer installed") {
		t.Fatalf("restore: %+v %v", res, err)
	}
	if s := findSession(t, c2, "m1"); s.ACP == nil || s.ACP.AdapterVersion != "1.1.0" {
		t.Fatalf("restored: %+v", s.ACP)
	}
}

// Without a managed install the npx fallback is reported with a hint.
func TestACPHarnessBinsNPXWarning(t *testing.T) {
	npxDir := t.TempDir()
	npx := filepath.Join(npxDir, "npx")
	if err := os.WriteFile(npx, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	e := startServer(t, config.Default(), func(s *daemon.Server) { s.ACPDir = t.TempDir() })
	c := e.dial(t)
	inf, err := c.InfoFor([]string{"PATH=" + npxDir, "HOME=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range inf.HarnessBins {
		if h.Name != "codex" {
			continue
		}
		if h.ACPAvailable && h.ACPSource == config.ACPSourceNPX && !strings.Contains(h.ACPWarning, "agentd acp install codex") {
			t.Fatalf("npx warning: %+v", h)
		}
		if h.ACPAvailable && h.ACPSource == "" {
			t.Fatalf("no source: %+v", h)
		}
		return
	}
	t.Fatal("codex not listed")
}
