package config

import (
	"errors"
	"slices"
	"testing"
)

func TestBuiltinACP(t *testing.T) {
	c := Default()
	for h, want := range map[string][]string{
		"claude":   {"claude-agent-acp"},
		"codex":    {"codex-acp"},
		"pando":    {"pando", "acp"},
		"opencode": {"opencode", "acp"},
		"gemini":   {"gemini", "--acp"},
		"grok":     {"grok", "agent", "stdio"},
		"agy":      {"agy", "acp"},
	} {
		a := c.ACP(h)
		if !slices.Equal(a.Cmd, want) || a.RunMode != RunModeTerminal {
			t.Errorf("%s: %+v", h, a)
		}
	}
	if a := c.ACP("claude"); !slices.Equal(a.Fallback, []string{"npx", "-y", "@agentclientprotocol/claude-agent-acp"}) {
		t.Errorf("claude fallback %v", a.Fallback)
	}
	if a := c.Profile("codex").ACP; !slices.Equal(a.Fallback, []string{"npx", "-y", "@agentclientprotocol/codex-acp"}) {
		t.Errorf("codex profile fallback %v", a.Fallback)
	}
	if a := c.ACP("unknown-xyz"); a.HasACP() || a.RunMode != RunModeTerminal {
		t.Errorf("unknown harness: %+v", a)
	}
	// The returned slices are copies.
	a := c.ACP("pando")
	a.Cmd[0] = "x"
	if c.ACP("pando").Cmd[0] != "pando" || BuiltinACP["pando"].Cmd[0] != "pando" {
		t.Error("ACP leaked its slice")
	}
}

func TestACPConfigFile(t *testing.T) {
	c, err := Load(writeConfig(t, `
[profiles.default]
run_mode = "acp"

[profiles.claude]
acp_cmd = ["/opt/claude-acp", "--x"]
acp_fallback = []

[profiles.opencode]
idle_ms = 10

[profiles.plain]
idle_ms = 10
`))
	if err != nil {
		t.Fatal(err)
	}
	if a := c.ACP("claude"); !slices.Equal(a.Cmd, []string{"/opt/claude-acp", "--x"}) || a.Fallback != nil || a.RunMode != RunModeACP {
		t.Errorf("claude: %+v", a)
	}
	// A file profile keeps the built-in ACP command of its harness.
	if a := c.ACP("opencode"); !slices.Equal(a.Cmd, []string{"opencode", "acp"}) || a.RunMode != RunModeACP {
		t.Errorf("opencode: %+v", a)
	}
	if a := c.ACP("gemini"); !slices.Equal(a.Cmd, []string{"gemini", "--acp"}) || a.RunMode != RunModeACP {
		t.Errorf("gemini (no profile): %+v", a)
	}
	// run_mode acp without an ACP command stays terminal.
	if a := c.ACP("plain"); a.HasACP() || a.RunMode != RunModeTerminal {
		t.Errorf("plain: %+v", a)
	}

	for _, bad := range []string{
		"[profiles.claude]\nrun_mode = \"pty\"\n",
		"[profiles.claude]\nacp_cmd = [\"\"]\n",
		"[profiles.claude]\nacp_fallback = [\"\", \"x\"]\n",
	} {
		if _, err := Load(writeConfig(t, bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestResolveACP(t *testing.T) {
	a := Default().ACP("claude")
	look := func(have ...string) func(string) (string, bool) {
		return func(n string) (string, bool) {
			if slices.Contains(have, n) {
				return "/bin/" + n, true
			}
			return "", false
		}
	}
	got, err := ResolveACP(a, look("claude-agent-acp", "npx"))
	if err != nil || !slices.Equal(got, []string{"/bin/claude-agent-acp"}) {
		t.Fatalf("binary: %v %v", got, err)
	}
	got, err = ResolveACP(a, look("npx"))
	if err != nil || !slices.Equal(got, []string{"/bin/npx", "-y", "@agentclientprotocol/claude-agent-acp"}) {
		t.Fatalf("npx fallback: %v %v", got, err)
	}
	if _, err := ResolveACP(a, look()); !errors.Is(err, ErrNoACP) {
		t.Fatalf("nothing: %v", err)
	}
	if _, err := ResolveACP(ACPProfile{}, look("x")); !errors.Is(err, ErrNoACP) {
		t.Fatalf("no acp: %v", err)
	}
	got, err = ResolveACP(Default().ACP("grok"), look("grok"))
	if err != nil || !slices.Equal(got, []string{"/bin/grok", "agent", "stdio"}) {
		t.Fatalf("grok: %v %v", got, err)
	}
}

func TestResolveACPFromManaged(t *testing.T) {
	look := func(n string) (string, bool) {
		if n == "npx" || n == "claude-agent-acp" {
			return "/bin/" + n, true
		}
		return "", false
	}
	managed := func(program string) ([]string, string, bool) {
		if program == "claude-agent-acp" {
			return []string{"/usr/bin/node", "/data/claude/1.2.3/x/index.js"}, "1.2.3", true
		}
		return nil, "", false
	}
	a := Default().ACP("claude")
	a.Cmd = append(a.Cmd, "--flag")
	r, err := ResolveACPFrom(a, managed, look)
	if err != nil || r.Source != ACPSourceManaged || r.Version != "1.2.3" ||
		!slices.Equal(r.Argv, []string{"/usr/bin/node", "/data/claude/1.2.3/x/index.js", "--flag"}) {
		t.Fatalf("managed: %+v %v", r, err)
	}
	r, err = ResolveACPFrom(Default().ACP("claude"), nil, look)
	if err != nil || r.Source != ACPSourcePath || r.Version != "" {
		t.Fatalf("path: %+v %v", r, err)
	}
	r, err = ResolveACPFrom(Default().ACP("codex"), managed, look)
	if err != nil || r.Source != ACPSourceNPX || r.Argv[0] != "/bin/npx" {
		t.Fatalf("npx: %+v %v", r, err)
	}
	// A custom acp_cmd (the bridge) is never replaced by a managed install.
	r, err = ResolveACPFrom(ACPProfile{Cmd: []string{"claude-agent-acp-bridge"}, Fallback: []string{"npx"}}, managed, look)
	if err != nil || r.Source != ACPSourceNPX {
		t.Fatalf("custom: %+v %v", r, err)
	}
}

func TestACPAdaptersDir(t *testing.T) {
	t.Setenv(EnvACPDir, "")
	t.Setenv("XDG_DATA_HOME", "/xdg")
	if d, _ := ACPAdaptersDir(); d != "/xdg/agentd/acp" {
		t.Fatalf("xdg: %s", d)
	}
	t.Setenv(EnvACPDir, "/o")
	if d, _ := ACPAdaptersDir(); d != "/o" {
		t.Fatalf("override: %s", d)
	}
}
