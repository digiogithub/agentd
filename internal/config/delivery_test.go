package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeliveryDefaultsAndFor(t *testing.T) {
	var d DeliveryConfig
	p := d.For("claude@x")
	if p.Immediate() || p.Spawns() || p.SpawnMax != DefaultSpawnMax {
		t.Fatalf("defaults: %+v", p)
	}
	d = DeliveryConfig{Mode: DeliveryModeImmediate, OnMessage: OnMessageSpawnIfBusy, Sessions: []string{"claude@*"}}
	if p := d.For("claude@x"); !p.Immediate() || !p.Spawns() {
		t.Fatalf("matching session: %+v", p)
	}
	if p := d.For("codex@x"); p.Immediate() || p.Spawns() {
		t.Fatalf("other session should get defaults: %+v", p)
	}
}

func TestDeliveryValidate(t *testing.T) {
	for _, bad := range []DeliveryConfig{{Mode: "now"}, {OnMessage: "fork"}, {SpawnMax: -1}, {SpawnMax: 99}, {Sessions: []string{"["}}} {
		if bad.validate() == nil {
			t.Errorf("%+v should be invalid", bad)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("[delivery]\nmode = \"later\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "delivery.mode") {
		t.Fatalf("Load: %v", err)
	}
}

func TestEditDelivery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	orig := "# mine\n[delivery]\n# keep me\nmode = \"idle\" # comment\n\n[run]\nlog_max_mb = 5\n"
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cfg, err := EditFile(path, TableEdit{Delivery: &DeliveryConfig{Mode: DeliveryModeImmediate, OnMessage: OnMessageSpawn, SpawnMax: 2, Sessions: []string{"claude@*"}}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	got := string(b)
	for _, want := range []string{"# keep me", `mode = "immediate" # comment`, `on_message = "spawn"`, "spawn_max = 2", `sessions = ["claude@*"]`, "log_max_mb = 5"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if cfg.Delivery.Mode != DeliveryModeImmediate {
		t.Fatalf("loaded %+v", cfg.Delivery)
	}
	// Back to the defaults: owned keys go away, the table and comments stay.
	if _, _, err := EditFile(path, TableEdit{Delivery: &DeliveryConfig{}}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if s := string(b); strings.Contains(s, "on_message") || strings.Contains(s, "mode =") || !strings.Contains(s, "# keep me") {
		t.Fatalf("after reset:\n%s", s)
	}
}
