package daemon_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/testutil"
)

// encodeClaudeDir mirrors Claude Code's project directory naming.
func encodeClaudeDir(cwd string) string {
	b := []byte(cwd)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

// A claude session (a shell drawing Claude-like output, no real harness) gets
// its chat from a synthetic transcript file once agentd finds it; what the
// screen shows beyond the transcript is appended as live entries.
func TestChatFromClaudeTranscript(t *testing.T) {
	// The session inherits the daemon's environment: a CLAUDE_CONFIG_DIR of
	// the developer's (cma profiles) would move the transcript lookup out of
	// the temporary HOME.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	_ = os.Unsetenv("CLAUDE_CONFIG_DIR")
	e := startViewServer(t, "")
	c := e.dial(t)
	home, cwd := t.TempDir(), t.TempDir()
	script := `printf '❯ corre los tests\n\n● Lanzo los tests.\n\n● Bash(go test ./...)\n  ⎿  ok pkg/a\n\n● Escribiendo más\n\n────────────────────\n❯ \n────────────────────\n'; sleep 60`
	if _, err := c.Run(proto.RunArgs{Name: "claude@x", Cmd: []string{"sh", "-c", script}, Profile: "claude", Cwd: cwd,
		Env: map[string]string{"HOME": home}}); err != nil {
		t.Fatal(err)
	}
	// Before any transcript file: the screen.
	testutil.WaitFor(t, 10*time.Second, func() bool {
		r, err := c.Chat(proto.ChatArgs{Name: "claude@x"})
		return err == nil && r.Source == proto.ChatSourceScreen && len(r.Items) >= 3
	}, "screen chat", func() string {
		r, err := c.Chat(proto.ChatArgs{Name: "claude@x"})
		v, _ := c.View(proto.ViewArgs{Name: "claude@x"})
		return fmt.Sprintf("%+v %v\n%+v", r, err, v.Lines)
	})

	dir := filepath.Join(home, ".claude", "projects", encodeClaudeDir(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"user","uuid":"u1","message":{"role":"user","content":"corre los tests"}}
{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"Lanzo los tests."}]}}
{"type":"assistant","uuid":"a2","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"Bash","input":{"command":"go test ./..."}}]}}
`
	if err := os.WriteFile(filepath.Join(dir, "s1.jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	var r proto.ChatResult
	testutil.WaitFor(t, 10*time.Second, func() bool {
		var err error
		r, err = c.Chat(proto.ChatArgs{Name: "claude@x"})
		return err == nil && r.Source == proto.ChatSourceTranscript
	}, "transcript chat", func() string { return fmt.Sprintf("%+v", r) })
	if r.Format != "claude" || len(r.Items) != 4 {
		t.Fatalf("chat %+v", r)
	}
	tool := r.Items[2]
	if tool.ID != "toolu_1" || !tool.Running || tool.Text != "ok pkg/a" || !tool.Live {
		t.Fatalf("tool %+v", tool)
	}
	if last := r.Items[3]; last.Kind != proto.ChatAgent || last.Text != "Escribiendo más" || !last.Live {
		t.Fatalf("live tail %+v", last)
	}

	// Conditional: same answer = not_modified.
	nm, err := c.Chat(proto.ChatArgs{Name: "claude@x", SinceDigest: r.Digest})
	if err != nil || !nm.NotModified || len(nm.Items) != 0 || nm.Digest != r.Digest {
		t.Fatalf("not modified %+v %v", nm, err)
	}
	// Incremental from the prompt, tool output capped.
	part, err := c.Chat(proto.ChatArgs{Name: "claude@x", After: "u1", OutputMax: 3})
	if err != nil || !part.Partial || len(part.Items) != 3 || part.Items[0].ID != "a1" {
		t.Fatalf("partial %+v %v", part, err)
	}
	if tool := part.Items[1]; !tool.Truncated || tool.Text != "…g/a" {
		t.Fatalf("capped tool %+v", tool)
	}
	// A running entry is no anchor: full list.
	if full, _ := c.Chat(proto.ChatArgs{Name: "claude@x", After: "toolu_1"}); full.Partial || len(full.Items) != 4 {
		t.Fatalf("after running %+v", full)
	}
	// One entry in full.
	one, err := c.Chat(proto.ChatArgs{Name: "claude@x", ID: "toolu_1"})
	if err != nil || len(one.Items) != 1 || one.Items[0].Text != "ok pkg/a" {
		t.Fatalf("by id %+v %v", one, err)
	}
	if _, err := c.Chat(proto.ChatArgs{Name: "claude@x", ID: "nope"}); err == nil {
		t.Fatal("unknown id answered")
	}
}

// Other harnesses always use the screen.
func TestChatScreenForOtherHarness(t *testing.T) {
	e := startViewServer(t, "")
	c := e.dial(t)
	runView(t, c, "sh1", "fake", "sh", "-c", `printf '● Bash(ls)\n  ⎿  a.go\nb.go\n● Listo\n'; sleep 60`)
	var r proto.ChatResult
	testutil.WaitFor(t, 10*time.Second, func() bool {
		var err error
		r, err = c.Chat(proto.ChatArgs{Name: "sh1"})
		return err == nil && len(r.Items) == 2
	}, "screen chat", func() string { return fmt.Sprintf("%+v", r) })
	if r.Source != proto.ChatSourceScreen || r.Items[0].Text != "a.go\nb.go" {
		t.Fatalf("chat %+v", r)
	}
}

// writeClaudeTranscript writes a one-turn Claude Code transcript file.
func writeClaudeTranscript(t *testing.T, dir, file, prompt, answer string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := fmt.Sprintf(`{"type":"user","uuid":"u1","message":{"role":"user","content":%q}}
{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":%q}]}}
`, prompt, answer)
	if err := os.WriteFile(filepath.Join(dir, file), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A wrapper (a profile switcher) sets CLAUDE_CONFIG_DIR only for the claude
// it starts: the transcript is looked up where that process writes it, not in
// $HOME/.claude, where another session's file must not be taken.
func TestChatTranscriptUnderWrapperConfigDir(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	_ = os.Unsetenv("CLAUDE_CONFIG_DIR")
	e := startViewServer(t, "")
	c := e.dial(t)
	home, cwd, cfg := t.TempDir(), t.TempDir(), t.TempDir()
	// Another account's session in the same directory, under the default root.
	writeClaudeTranscript(t, filepath.Join(home, ".claude", "projects", encodeClaudeDir(cwd)), "other.jsonl",
		"otra sesión", "Respuesta ajena.")
	writeClaudeTranscript(t, filepath.Join(cfg, "projects", encodeClaudeDir(cwd)), "mine.jsonl",
		"corre los tests", "Lanzo los tests.")
	inner := `printf '❯ corre los tests\n\n● Lanzo los tests.\n\n────────────────────\n❯ \n────────────────────\n'; sleep 60`
	script := fmt.Sprintf("CLAUDE_CONFIG_DIR=%s sh -c %q; true", cfg, inner)
	if _, err := c.Run(proto.RunArgs{Name: "claude@w", Cmd: []string{"sh", "-c", script}, Profile: "claude", Cwd: cwd,
		Env: map[string]string{"HOME": home}}); err != nil {
		t.Fatal(err)
	}
	var r proto.ChatResult
	testutil.WaitFor(t, 10*time.Second, func() bool {
		var err error
		r, err = c.Chat(proto.ChatArgs{Name: "claude@w"})
		return err == nil && r.Source == proto.ChatSourceTranscript
	}, "transcript chat", func() string { return fmt.Sprintf("%+v", r) })
	if len(r.Items) < 2 || r.Items[0].Text != "corre los tests" || r.Items[1].Text != "Lanzo los tests." {
		t.Fatalf("chat from the wrong transcript: %+v", r.Items)
	}
}

// A bound file that holds none of the prompts on the screen is not the
// session's transcript: after a few scans the chat goes back to the screen
// and that file is not taken again by the lone-candidate rule.
func TestChatDropsTranscriptThatMatchesNoPrompt(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	_ = os.Unsetenv("CLAUDE_CONFIG_DIR")
	t.Cleanup(daemon.SetChatScanBoundForTest(50 * time.Millisecond))
	e := startViewServer(t, "")
	c := e.dial(t)
	home, cwd := t.TempDir(), t.TempDir()
	script := `printf '❯ revisa el canario\n\n● Lo reviso.\n\n────────────────────\n❯ \n────────────────────\n'; sleep 60`
	if _, err := c.Run(proto.RunArgs{Name: "claude@s", Cmd: []string{"sh", "-c", script}, Profile: "claude", Cwd: cwd,
		Env: map[string]string{"HOME": home}}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 10*time.Second, func() bool {
		r, err := c.Chat(proto.ChatArgs{Name: "claude@s"})
		return err == nil && len(r.Items) >= 2
	}, "screen chat", nil)
	// The only candidate, with no other session around: bound by the
	// lone-candidate rule although it is someone else's.
	writeClaudeTranscript(t, filepath.Join(home, ".claude", "projects", encodeClaudeDir(cwd)), "other.jsonl",
		"otra sesión", "Respuesta ajena.")
	testutil.WaitFor(t, 10*time.Second, func() bool {
		r, err := c.Chat(proto.ChatArgs{Name: "claude@s"})
		return err == nil && r.Source == proto.ChatSourceTranscript
	}, "bound", nil)
	var r proto.ChatResult
	testutil.WaitFor(t, 10*time.Second, func() bool {
		var err error
		r, err = c.Chat(proto.ChatArgs{Name: "claude@s"})
		time.Sleep(60 * time.Millisecond)
		return err == nil && r.Source == proto.ChatSourceScreen
	}, "back to the screen", func() string { return fmt.Sprintf("%+v", r) })
	// Stays on the screen.
	time.Sleep(2500 * time.Millisecond)
	if r, _ := c.Chat(proto.ChatArgs{Name: "claude@s"}); r.Source != proto.ChatSourceScreen || r.Items[0].Text != "revisa el canario" {
		t.Fatalf("rebound to the stale file: %+v", r)
	}
}
