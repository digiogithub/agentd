package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/acp"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/testutil"
)

// An ACP session survives an in-place upgrade with a turn in flight: the
// prompt's answer reaches the next daemon (orphan response) and ends the turn.
func TestACPUpgradeHandoffTurnInFlight(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(config.EnvStateDir, filepath.Join(dir, "state"))
	t.Setenv(config.EnvSocket, filepath.Join(dir, "s.sock"))
	if err := config.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	bin := testutil.BuildFakeACP(t)
	cp := filepath.Join(dir, "config.toml")
	_ = os.WriteFile(cp, fmt.Appendf(nil, "[profiles.claude]\nacp_cmd = [%q]\n", bin), 0o600)
	cfg, err := config.Load(cp)
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "script")
	_ = os.WriteFile(script, []byte("say working on {prompt}\nsleep 1500ms\nsay late {prompt}\n"), 0o600)
	newServer := func(db string) *Server {
		st, err := mailbox.Open(filepath.Join(dir, db))
		if err != nil {
			t.Fatal(err)
		}
		return New(cfg, nil, st, nil)
	}
	s1 := newServer("m1.db")
	if _, err := s1.run(context.Background(), proto.RunArgs{Name: "u1", Harness: "claude", Cwd: dir, Mode: proto.RunModeACP,
		Env: map[string]string{"FAKEACP_SCRIPT": script}}); err != nil {
		t.Fatal(err)
	}
	e1, err := s1.lookup("u1")
	if err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 10*time.Second, func() bool { return e1.acp.snapshot().status == "idle" }, "ready", nil)
	// Identity by ancestry: the agent process (and so the agentd mcp server
	// it starts) is the session.
	if name, ok := s1.sessionByAncestry(e1.acp.pid); !ok || name != "u1" {
		t.Fatalf("ancestry: %q %v", name, ok)
	}
	if err := e1.acp.prompt([]acp.ContentBlock{acp.TextBlock("job")}, OriginAct); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 10*time.Second, func() bool {
		for _, it := range e1.acp.items() {
			if strings.Contains(it.Text, "working on job") {
				return true
			}
		}
		return false
	}, "turn started", nil)

	// Step 3 of upgrade for this entry, then the handoff through JSON.
	e1.view.shutdown()
	hs, err := s1.acpHandoffEntry(e1)
	if err != nil {
		t.Fatal(err)
	}
	if !hs.ACP.Prompting || len(hs.ACP.Conn.Pending) != 1 {
		t.Fatalf("handoff: prompting=%v pending=%v", hs.ACP.Prompting, hs.ACP.Conn.Pending)
	}
	raw, err := json.Marshal(handoff{Version: HandoffVersion, Sessions: []handoffSession{hs}})
	if err != nil {
		t.Fatal(err)
	}
	var h handoff
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	s1.mu.Lock()
	delete(s1.sessions, "u1") // the old daemon is gone after exec
	s1.mu.Unlock()
	t.Cleanup(s1.Shutdown)

	s2 := newServer("m2.db")
	t.Cleanup(s2.Shutdown)
	s2.restoreSessions(&h)
	e2, err := s2.lookup("u1")
	if err != nil {
		t.Fatal(err)
	}
	if st := e2.current().status; st != "working" {
		t.Fatalf("adopted status %q", st)
	}
	testutil.WaitFor(t, 10*time.Second, func() bool {
		v := e2.current()
		if v.status != "idle" {
			return false
		}
		for _, it := range e2.acp.items() {
			if strings.Contains(it.Text, "late job") {
				return true
			}
		}
		return false
	}, "turn ends in the new daemon", func() string { return fmt.Sprintf("%+v", e2.acp.items()) })
	e2.mu.Lock()
	n := len(e2.turns.records)
	e2.mu.Unlock()
	if n != 1 {
		t.Fatalf("turn records %d", n)
	}
	// The adopted session still takes prompts.
	if err := e2.acp.prompt([]acp.ContentBlock{acp.TextBlock("again")}, OriginAct); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 10*time.Second, func() bool {
		for _, it := range e2.acp.items() {
			if strings.Contains(it.Text, "late again") {
				return true
			}
		}
		return false
	}, "second prompt", nil)
}
