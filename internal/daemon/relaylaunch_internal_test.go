package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestRelayGateLaunchOps(t *testing.T) {
	owner := func(scope string, sessions ...string) *relayDevice {
		return &relayDevice{ID: "o", Kind: relayDeviceKindOwner, Scope: scope, Sessions: sessions}
	}
	guest := &relayDevice{ID: "g", Kind: relayDeviceKindGuest, Scope: config.RelayScopeOperate, Sessions: []string{"web*"}}
	req := func(op, args string) *proto.Request { return &proto.Request{Op: op, Args: []byte(args)} }
	cases := []struct {
		name string
		d    *relayDevice
		req  *proto.Request
		code string // "" = allowed
	}{
		{"run operate", owner(config.RelayScopeOperate), req(proto.OpRun, `{"target":"/tmp","harness":"claude"}`), ""},
		{"run shell operate", owner(config.RelayScopeOperate), req(proto.OpRun, `{"target":"/tmp","harness":"shell"}`), ""},
		{"run acp operate", owner(config.RelayScopeOperate), req(proto.OpRun, `{"target":"/tmp","harness":"claude","mode":"acp"}`), ""},
		{"run acp view", owner(config.RelayScopeView), req(proto.OpRun, `{"target":"/tmp","harness":"claude","mode":"acp"}`), proto.CodeForbidden},
		{"run acp guest", guest, req(proto.OpRun, `{"name":"web1","harness":"claude","mode":"acp"}`), proto.CodeForbidden},
		{"run view", owner(config.RelayScopeView), req(proto.OpRun, `{"target":"/tmp","harness":"claude"}`), proto.CodeForbidden},
		{"run guest", guest, req(proto.OpRun, `{"name":"web1","target":"/tmp","harness":"claude"}`), proto.CodeForbidden},
		{"run cmd", owner(config.RelayScopeAdmin), req(proto.OpRun, `{"harness":"shell","cmd":["sh"]}`), proto.CodeForbidden},
		{"run limited no name", owner(config.RelayScopeOperate, "web*"), req(proto.OpRun, `{"harness":"claude"}`), proto.CodeForbidden},
		{"run limited name", owner(config.RelayScopeOperate, "web*"), req(proto.OpRun, `{"name":"web2","harness":"claude"}`), ""},
		{"kill operate", owner(config.RelayScopeOperate), req(proto.OpKill, `{"name":"web"}`), ""},
		{"rm operate", owner(config.RelayScopeOperate), req(proto.OpRm, `{"name":"web"}`), ""},
		{"kill view", owner(config.RelayScopeView), req(proto.OpKill, `{"name":"web"}`), proto.CodeForbidden},
		{"rm guest", guest, req(proto.OpRm, `{"name":"web"}`), proto.CodeForbidden},
		{"kill outside globs", owner(config.RelayScopeOperate, "api*"), req(proto.OpKill, `{"name":"web"}`), proto.CodeNotFound},
		{"label operate", owner(config.RelayScopeOperate), req(proto.OpLabel, `{"name":"web"}`), proto.CodeForbidden},
	}
	for _, tc := range cases {
		_, err := relayGate(tc.d, tc.req)
		if got := proto.CodeOf(err); got != tc.code {
			t.Errorf("%s: code %q (%v), want %q", tc.name, got, err, tc.code)
		}
	}
}

func TestRelayFilterInfo(t *testing.T) {
	info := proto.InfoResult{
		Aliases:     []proto.AliasInfo{{Name: "web", Dir: "/srv/web"}},
		HarnessBins: []proto.HarnessBin{{Name: "claude", Available: true, Path: "/usr/bin/claude", ACPAvailable: true, ACPPath: "/usr/bin/npx"}},
	}
	op := &relayDevice{ID: "o", Kind: relayDeviceKindOwner, Scope: config.RelayScopeOperate}
	got := relayFilterResult(op, proto.OpInfo, info).(proto.InfoResult)
	if hb := got.HarnessBins[0]; len(got.Aliases) != 1 || hb.Path != "" || !hb.Available || hb.ACPPath != "" || !hb.ACPAvailable {
		t.Fatalf("operate owner: %+v", got)
	}
	if info.HarnessBins[0].Path == "" {
		t.Fatal("filter changed the daemon's own slice")
	}
	for _, d := range []*relayDevice{
		{ID: "v", Kind: relayDeviceKindOwner, Scope: config.RelayScopeView},
		{ID: "g", Kind: relayDeviceKindGuest, Scope: config.RelayScopeOperate, Sessions: []string{"x"}},
	} {
		if got := relayFilterResult(d, proto.OpInfo, info).(proto.InfoResult); len(got.Aliases) != 0 {
			t.Errorf("%s sees aliases", d.ID)
		}
	}
}

func TestHarnessBinsAndLoginShell(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := "agentd-test-harness-xyz"
	if err := os.WriteFile(filepath.Join(bin, fake), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "PATH=/nonexistent", "SHELL=/bin/sh"}
	bins := harnessBins(config.Default(), "", []string{fake, "shell", fake}, env)
	var found *proto.HarnessBin
	for i := range bins {
		if bins[i].Name == fake {
			if found != nil {
				t.Fatal("duplicate entry")
			}
			found = &bins[i]
		}
		if bins[i].Name == "shell" {
			t.Fatal("shell listed as a harness binary")
		}
	}
	if found == nil || !found.Available || found.Path != filepath.Join(bin, fake) {
		t.Fatalf("user bin harness: %+v", found)
	}
	for _, n := range KnownAgentCLIs {
		if !slices.ContainsFunc(bins, func(b proto.HarnessBin) bool { return b.Name == n }) {
			t.Errorf("known CLI %s missing", n)
		}
	}
	if found.ACPAvailable {
		t.Errorf("harness without acp_cmd reported ACP: %+v", found)
	}

	// ACP commands resolve like the run command: the adapter binary, else
	// the fallback (npx for claude/codex). Unique names keep the host's own
	// binaries out of it.
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte(`[profiles.acph]
acp_cmd = ["agentd-test-acp-xyz", "acp"]
acp_fallback = ["agentd-test-npx-xyz", "-y", "pkg"]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	acpBin := func(bins []proto.HarnessBin, name string) proto.HarnessBin {
		i := slices.IndexFunc(bins, func(b proto.HarnessBin) bool { return b.Name == name })
		if i < 0 {
			t.Fatalf("%s missing", name)
		}
		return bins[i]
	}
	if hb := acpBin(harnessBins(cfg, "", []string{"acph"}, env), "acph"); hb.ACPAvailable || hb.ACPPath != "" {
		t.Errorf("nothing installed: %+v", hb)
	}
	if err := os.WriteFile(filepath.Join(bin, "agentd-test-npx-xyz"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if hb := acpBin(harnessBins(cfg, "", []string{"acph"}, env), "acph"); !hb.ACPAvailable || hb.ACPPath != filepath.Join(bin, "agentd-test-npx-xyz") {
		t.Errorf("fallback: %+v", hb)
	}
	if err := os.WriteFile(filepath.Join(bin, "agentd-test-acp-xyz"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if hb := acpBin(harnessBins(cfg, "", []string{"acph"}, env), "acph"); !hb.ACPAvailable || hb.ACPPath != filepath.Join(bin, "agentd-test-acp-xyz") {
		t.Errorf("adapter binary: %+v", hb)
	}

	if got := loginShell(env); !slices.Equal(got, []string{"/bin/sh", "-l"}) {
		t.Fatalf("login shell: %v", got)
	}
	t.Setenv("SHELL", "relative")
	if got := loginShell([]string{"SHELL=/does/not/exist"}); got[0] != "/bin/sh" {
		t.Fatalf("fallback: %v", got)
	}
}

func TestResolveRunShell(t *testing.T) {
	s := &Server{Cfg: config.Default()}
	a, err := s.resolveRun(proto.RunArgs{Harness: proto.HarnessShell, EnvBase: []string{"SHELL=/bin/sh"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.Cmd, []string{"/bin/sh", "-l"}) || a.Profile != "shell" {
		t.Fatalf("resolved %+v", a)
	}
	// An explicit command is kept (local callers).
	a, _ = s.resolveRun(proto.RunArgs{Harness: proto.HarnessShell, Cmd: []string{"bash"}})
	if !slices.Equal(a.Cmd, []string{"bash"}) {
		t.Fatalf("explicit cmd: %v", a.Cmd)
	}
}

// TestResolveRunHarnessArgs: a run with no command gets the profile's
// harness_args (grok --minimal); an explicit command is never changed.
func TestResolveRunHarnessArgs(t *testing.T) {
	s := &Server{Cfg: config.Default()}
	a, err := s.resolveRun(proto.RunArgs{Harness: "grok"})
	if err != nil || !slices.Equal(a.Cmd, []string{"grok", "--minimal"}) || a.Profile != "grok" {
		t.Fatalf("grok: %+v %v", a, err)
	}
	dir := t.TempDir()
	a, err = s.resolveRun(proto.RunArgs{Target: dir, Harness: "grok"})
	if err != nil || !slices.Equal(a.Cmd, []string{"grok", "--minimal"}) {
		t.Fatalf("grok with target: %+v %v", a, err)
	}
	a, _ = s.resolveRun(proto.RunArgs{Harness: "grok", Cmd: []string{"grok", "--resume"}})
	if !slices.Equal(a.Cmd, []string{"grok", "--resume"}) {
		t.Fatalf("explicit cmd: %v", a.Cmd)
	}
	a, _ = s.resolveRun(proto.RunArgs{Harness: "claude"})
	if !slices.Equal(a.Cmd, []string{"claude"}) {
		t.Fatalf("claude: %v", a.Cmd)
	}
}
