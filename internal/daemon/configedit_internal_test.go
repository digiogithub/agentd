package daemon

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

// configTestServer returns a server whose config.toml is a temp file with
// content (none when ""), HOME in a temp dir and a temp team root.
func configTestServer(t *testing.T, content string) (*Server, string) {
	t.Helper()
	s := newTestServer(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := t.TempDir()
	s.ConfigFile = filepath.Join(dir, "config.toml")
	s.TeamRoot = filepath.Join(dir, "team")
	if content != "" {
		if err := os.WriteFile(s.ConfigFile, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return s, home
}

func fakeServiceAccount(t *testing.T, project string) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	b, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": project, "client_email": "fcm@" + project + ".iam",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "token_uri": "https://oauth2.example.com/token"})
	return b
}

var human = caller{id: "human:t"}

func TestConfigGetSetHuman(t *testing.T) {
	s, home := configTestServer(t, "# my config\n[run]\nlog_max_mb = 9\n")
	// A linked team without a table shows with defaults.
	if err := os.MkdirAll(filepath.Join(s.TeamRoot, "zeta"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.TeamRoot, "zeta", "link.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	v, err := s.configGetOp(human)
	if err != nil {
		t.Fatal(err)
	}
	if v.Path != s.ConfigFile || v.ApplyNeeded || !v.CanApply || !v.CanRelay || len(v.Options.PushReasons) == 0 || len(v.Options.Outbound) != 2 {
		t.Fatalf("view = %+v", v)
	}
	if z, ok := v.Teams["zeta"]; !ok || !z.Enabled || z.Delivery != "mentions" || z.DigestInterval != "30m0s" {
		t.Fatalf("linked team = %+v (%v)", z, ok)
	}
	if v.Push.CredentialsOK || v.Push.CredentialsErr == "" || v.Push.CredentialsFile != config.DefaultPushCredentials {
		t.Fatalf("push = %+v", v.Push)
	}

	res, err := s.configSetOp(human, proto.ConfigSetArgs{
		Push:  &proto.ConfigPush{Enabled: true, On: []string{"question", "team_ask"}, Debounce: "45s"},
		Teams: map[string]proto.ConfigTeam{"acme": {Enabled: true, Delivery: "digest", Outbound: "review", DigestInterval: "5m"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Backup != s.ConfigFile+".bak" || !res.View.ApplyNeeded {
		t.Fatalf("result = %+v", res)
	}
	if a := res.View.Teams["acme"]; a.Delivery != "digest" || a.Outbound != "review" || a.DigestInterval != "5m0s" {
		t.Fatalf("acme = %+v", a)
	}
	if res.View.Push.Debounce != "45s" || !res.View.Push.Enabled {
		t.Fatalf("push = %+v", res.View.Push)
	}
	b, _ := os.ReadFile(s.ConfigFile)
	if !strings.HasPrefix(string(b), "# my config\n[run]\nlog_max_mb = 9\n") {
		t.Fatalf("file:\n%s", b)
	}

	// Once the daemon runs with the file, nothing is left to apply.
	cfg, err := config.Load(s.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	s.Cfg = cfg
	if v, _ := s.configGetOp(human); v.ApplyNeeded {
		t.Fatal("apply_needed after reload")
	}

	// Relay + join token: written to the default token file, 0600, never inline.
	tok := "tok-SECRET-123"
	res, err = s.configSetOp(human, proto.ConfigSetArgs{
		Relay:     &proto.ConfigRelay{Enabled: true, URL: "https://relay.example.com", MaxScope: "admin", JoinTokenSet: true},
		JoinToken: &tok,
	})
	if err != nil {
		t.Fatal(err)
	}
	tf := filepath.Join(home, ".config", "agentd", "relay-join-token")
	fi, err := os.Stat(tf)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", fi, err)
	}
	if got, _ := os.ReadFile(tf); strings.TrimSpace(string(got)) != tok {
		t.Fatalf("token file content = %q", got)
	}
	b, _ = os.ReadFile(s.ConfigFile)
	if strings.Contains(string(b), tok) || !strings.Contains(string(b), `join_token_file = "~/.config/agentd/relay-join-token"`) {
		t.Fatalf("file:\n%s", b)
	}
	r := res.View.Relay
	if !r.JoinTokenFileOK || r.JoinTokenSet || r.JoinTokenFile != DefaultRelayJoinTokenFile || !res.View.ApplyNeeded {
		t.Fatalf("relay = %+v", r)
	}
	out, _ := json.Marshal(res)
	if strings.Contains(string(out), tok) {
		t.Fatal("token in the answer")
	}
}

func TestConfigSetInlineTokenAndErrors(t *testing.T) {
	orig := "[relay]\nenabled = false\nurl = \"https://relay.example.com\"\njoin_token = \"inline-x\"\n"
	s, _ := configTestServer(t, orig)
	v, err := s.configGetOp(human)
	if err != nil || !v.Relay.JoinTokenSet {
		t.Fatalf("view %+v err %v", v.Relay, err)
	}
	if strings.Contains(mustJSON(t, v), "inline-x") {
		t.Fatal("inline token in the view")
	}
	// A relay edit keeps the inline token unless asked to clear it.
	res, err := s.configSetOp(human, proto.ConfigSetArgs{Relay: &proto.ConfigRelay{URL: "https://relay.example.com", Label: "box"}})
	if err != nil || !res.View.Relay.JoinTokenSet || res.View.Relay.Label != "box" {
		t.Fatalf("res %+v err %v", res.View.Relay, err)
	}
	res, err = s.configSetOp(human, proto.ConfigSetArgs{ClearInlineJoinToken: true})
	if err != nil || res.View.Relay.JoinTokenSet || res.View.Relay.Label != "box" {
		t.Fatalf("res %+v err %v", res.View.Relay, err)
	}

	before, _ := os.ReadFile(s.ConfigFile)
	empty := ""
	for i, a := range []proto.ConfigSetArgs{
		{},
		{JoinToken: &empty},
		{Relay: &proto.ConfigRelay{Enabled: true}},
		{Relay: &proto.ConfigRelay{URL: "http://relay.example.com"}},
		{Relay: &proto.ConfigRelay{MaxScope: "root"}},
		{Push: &proto.ConfigPush{On: []string{"nope"}}},
		{Push: &proto.ConfigPush{AndroidMode: "loud"}},
		{Push: &proto.ConfigPush{Debounce: "soon"}},
		{Teams: map[string]proto.ConfigTeam{"Bad": {}}},
		{Teams: map[string]proto.ConfigTeam{"ok": {Delivery: "x"}}},
		{Teams: map[string]proto.ConfigTeam{"ok": {SecretPatterns: []string{"(("}}}},
		{PushCredentials: []byte(`{"type":"user"}`)},
		{PushCredentials: make([]byte, proto.MaxPushCredentialsBytes+1)},
	} {
		if _, err := s.configSetOp(human, a); proto.CodeOf(err) != proto.CodeInvalid {
			t.Errorf("case %d: err = %v", i, err)
		}
	}
	if after, _ := os.ReadFile(s.ConfigFile); string(after) != string(before) {
		t.Fatal("refused edits changed the file")
	}

	// Keys outside their table: conflict, file untouched.
	s2, _ := configTestServer(t, "push.enabled = true\n[run]\nlog_max_mb = 1\n")
	if _, err := s2.configSetOp(human, proto.ConfigSetArgs{Push: &proto.ConfigPush{Enabled: false}}); proto.CodeOf(err) != proto.CodeConflict {
		t.Fatalf("dotted keys: %v", err)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestConfigSetPushCredentials(t *testing.T) {
	s, home := configTestServer(t, "")
	sa := fakeServiceAccount(t, "proj-cfg")
	res, err := s.configSetOp(human, proto.ConfigSetArgs{PushCredentials: sa})
	if err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(home, ".config", "agentd", "fcm-service-account.json")
	if fi, err := os.Stat(def); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file: %v %v", fi, err)
	}
	if !res.View.Push.CredentialsOK || res.View.Push.CredentialsProject != "proj-cfg" || res.Backup != "" {
		t.Fatalf("view = %+v backup %q", res.View.Push, res.Backup)
	}
	if strings.Contains(mustJSON(t, res), "PRIVATE KEY") {
		t.Fatal("key in the answer")
	}
	if _, err := os.Stat(s.ConfigFile); !os.IsNotExist(err) {
		t.Fatal("credentials alone should not write config.toml")
	}

	// A chosen path, with [push]; a symlink destination is refused.
	custom := filepath.Join(home, "keys", "sa.json")
	res, err = s.configSetOp(human, proto.ConfigSetArgs{Push: &proto.ConfigPush{Enabled: true, CredentialsFile: custom}, PushCredentials: sa})
	if err != nil || !res.View.Push.CredentialsOK || res.View.Push.CredentialsFile != custom {
		t.Fatalf("custom: %+v %v", res.View.Push, err)
	}
	link := filepath.Join(home, "link.json")
	if err := os.Symlink(custom, link); err != nil {
		t.Fatal(err)
	}
	if _, err := s.configSetOp(human, proto.ConfigSetArgs{Push: &proto.ConfigPush{CredentialsFile: link}, PushCredentials: sa}); proto.CodeOf(err) != proto.CodeInvalid {
		t.Fatalf("symlink: %v", err)
	}
	// A loose file is reported, not accepted.
	if err := os.Chmod(custom, 0o644); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.configGetOp(human); v.Push.CredentialsOK || v.Push.CredentialsErr == "" {
		t.Fatalf("loose file: %+v", v.Push)
	}
}

func TestConfigPermissions(t *testing.T) {
	s, _ := configTestServer(t, "")
	sess := caller{id: "w", session: true}
	if _, err := s.configGetOp(sess); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("session get: %v", err)
	}
	if _, err := s.configSetOp(sess, proto.ConfigSetArgs{Push: &proto.ConfigPush{}}); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("session set: %v", err)
	}
	admin := &relayDevice{ID: "a", Kind: relayDeviceKindOwner, Scope: config.RelayScopeAdmin}
	dev := caller{id: "human:t", via: viaRelay, dev: admin}
	v, err := s.configGetOp(dev)
	if err != nil || v.CanApply || v.CanRelay {
		t.Fatalf("device get: %+v %v", v, err)
	}
	tok := "x"
	for _, a := range []proto.ConfigSetArgs{
		{Relay: &proto.ConfigRelay{}}, {JoinToken: &tok}, {ClearInlineJoinToken: true},
	} {
		if _, err := s.configSetOp(dev, a); proto.CodeOf(err) != proto.CodeForbidden {
			t.Errorf("device relay set %+v: %v", a, err)
		}
	}
	if _, err := s.configSetOp(dev, proto.ConfigSetArgs{Teams: map[string]proto.ConfigTeam{"acme": {Enabled: true}}}); err != nil {
		t.Fatalf("device team set: %v", err)
	}
	for _, d := range []*relayDevice{
		{ID: "o", Kind: relayDeviceKindOwner, Scope: config.RelayScopeOperate},
		{ID: "l", Kind: relayDeviceKindOwner, Scope: config.RelayScopeAdmin, Sessions: []string{"w*"}},
		{ID: "g", Kind: relayDeviceKindGuest, Scope: config.RelayScopeOperate, Sessions: []string{"w*"}},
	} {
		if _, err := s.configGetOp(caller{id: "human:t", via: viaRelay, dev: d}); proto.CodeOf(err) != proto.CodeForbidden {
			t.Errorf("device %s get: %v", d.ID, err)
		}
	}
}

func TestConfigRelayGate(t *testing.T) {
	admin := &relayDevice{ID: "a", Kind: relayDeviceKindOwner, Scope: config.RelayScopeAdmin}
	req := func(op, args string) *proto.Request { return &proto.Request{Op: op, Args: []byte(args)} }
	if _, err := relayGate(admin, req(proto.OpConfigGet, "")); err != nil {
		t.Fatalf("admin get: %v", err)
	}
	if _, err := relayGate(admin, req(proto.OpConfigSet, `{"push":{"enabled":true}}`)); err != nil {
		t.Fatalf("admin push set: %v", err)
	}
	for _, args := range []string{`{"relay":{"enabled":true}}`, `{"join_token":"x"}`, `{"clear_inline_join_token":true}`} {
		if _, err := relayGate(admin, req(proto.OpConfigSet, args)); proto.CodeOf(err) != proto.CodeForbidden {
			t.Errorf("admin set %s: %v", args, err)
		}
	}
	for _, d := range []*relayDevice{
		{ID: "o", Kind: relayDeviceKindOwner, Scope: config.RelayScopeOperate},
		{ID: "l", Kind: relayDeviceKindOwner, Scope: config.RelayScopeAdmin, Sessions: []string{"w*"}},
		{ID: "g", Kind: relayDeviceKindGuest, Scope: config.RelayScopeOperate, Sessions: []string{"w*"}},
	} {
		for _, op := range []string{proto.OpConfigGet, proto.OpConfigSet} {
			if _, err := relayGate(d, req(op, `{}`)); proto.CodeOf(err) != proto.CodeForbidden {
				t.Errorf("device %s %s: %v", d.ID, op, err)
			}
		}
	}
}
