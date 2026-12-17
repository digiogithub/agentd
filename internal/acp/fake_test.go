package acp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/testutil"
)

func TestMain(m *testing.M) {
	code := m.Run()
	testutil.CleanupFakeAgent()
	os.Exit(code)
}

// fakeSession runs fakeacp with env and connects to it; updates are folded
// into the returned state and permission requests are recorded in it and
// handed to perm.
type fakeSession struct {
	c     *Conn
	cmd   *exec.Cmd
	mu    sync.Mutex
	state *State
	perm  chan Request
}

func startFake(t *testing.T, env ...string) *fakeSession {
	t.Helper()
	bin := testutil.BuildFakeACP(t)
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	f := &fakeSession{cmd: cmd, state: NewState(), perm: make(chan Request, 4)}
	f.c = NewConn(stdout, stdin, Options{
		OnNotification: func(method string, params json.RawMessage) {
			if method == MethodSessionUpdate {
				f.mu.Lock()
				_, _ = f.state.ApplyNotification(params)
				f.mu.Unlock()
			}
		},
		OnRequest: func(req Request) error {
			if req.Method != MethodRequestPermission {
				return ErrMethodNotFound
			}
			f.mu.Lock()
			err := f.state.SetPermission(req)
			f.mu.Unlock()
			if err != nil {
				return err
			}
			f.perm <- req
			return nil
		},
	})
	t.Cleanup(func() {
		_ = f.c.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return f
}

func (f *fakeSession) items() []proto.ChatItem {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state.Items()
}

func script(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return "FAKEACP_SCRIPT=" + p
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), testutil.Scale(20*time.Second))
	t.Cleanup(cancel)
	return c
}

func TestFakeAgentTurn(t *testing.T) {
	f := startFake(t, "FAKEACP_MODES=1", "FAKEACP_IMAGE=1", script(t,
		"think planning {prompt}",
		"plan in_progress:Run tests|pending:Report",
		"tool t1 go test ./...",
		"permission t1",
		"running t1",
		"done t1 ok all",
		"tool t2 edit main.go",
		"diff t2 /src/main.go",
		"unknown",
		"say Done: {prompt}",
	))
	init, err := f.c.Initialize(ctx(t), &Implementation{Name: "agentd", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if init.AgentInfo == nil || init.AgentInfo.Name != "fakeacp" || !init.AgentCapabilities.PromptCapabilities.Image || init.AgentCapabilities.LoadSession {
		t.Fatalf("initialize: %+v", init)
	}
	ns, err := f.c.NewSession(ctx(t), "/tmp", nil)
	if err != nil {
		t.Fatal(err)
	}
	if ns.SessionID != "fake-1" || ns.Modes == nil || ns.Modes.CurrentModeID != "default" || len(ns.Modes.AvailableModes) != 2 {
		t.Fatalf("session/new: %+v", ns)
	}
	f.mu.Lock()
	f.state.SetModes(ns.Modes)
	f.state.AddUser([]ContentBlock{TextBlock("hello")})
	f.mu.Unlock()

	type res struct {
		r   PromptResult
		err error
	}
	done := make(chan res, 1)
	go func() {
		r, err := f.c.Prompt(ctx(t), ns.SessionID, []ContentBlock{TextBlock("hello")})
		done <- res{r, err}
	}()
	req := <-f.perm
	f.mu.Lock()
	p := f.state.Permission()
	f.mu.Unlock()
	if p == nil || p.ToolCallID != "t1" || p.Title != "go test ./..." || len(p.Options) != 2 {
		t.Fatalf("permission: %+v", p)
	}
	if err := f.c.RespondPermission(req.ID, Selected("allow")); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.state.ClearPermission()
	f.mu.Unlock()
	out := <-done
	if out.err != nil || out.r.StopReason != StopEndTurn {
		t.Fatalf("prompt: %+v %v", out.r, out.err)
	}
	f.mu.Lock()
	f.state.EndTurn(out.r.StopReason)
	plan := f.state.Plan()
	f.mu.Unlock()
	items := f.items()
	var texts []string
	for _, it := range items {
		texts = append(texts, string(it.Kind)+":"+it.Title+":"+it.Text)
	}
	got := strings.Join(texts, "\n")
	for _, want := range []string{
		"user::hello",
		"reasoning::planning hello",
		"tool:go test ./...:ok all",
		"tool:edit main.go:/src/main.go\n-b\n+c\n+d",
		"agent::permission: allow",
		"agent::unknown: -32601",
		"agent::Done: hello",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if len(plan) != 2 || plan[0].Status != PlanInProgress {
		t.Errorf("plan: %+v", plan)
	}
	if err := f.c.SetMode(ctx(t), ns.SessionID, "plan"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		_, m := f.state.Modes()
		return m == "plan"
	}, "current_mode_update")
}

func TestFakeAgentCancel(t *testing.T) {
	f := startFake(t, script(t, "say working", "sleep 30s", "say never"))
	if _, err := f.c.Initialize(ctx(t), nil); err != nil {
		t.Fatal(err)
	}
	ns, err := f.c.NewSession(ctx(t), "/tmp", nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan PromptResult, 1)
	go func() {
		r, _ := f.c.Prompt(ctx(t), ns.SessionID, []ContentBlock{TextBlock("x")})
		done <- r
	}()
	waitFor(t, func() bool { return len(f.items()) == 1 }, "first chunk")
	if err := f.c.Cancel(ns.SessionID); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.StopReason != StopCancelled {
			t.Fatalf("stop reason %q", r.StopReason)
		}
	case <-time.After(testutil.Scale(5 * time.Second)):
		t.Fatal("cancel not honoured")
	}

	// A cancelled permission request ends the turn cancelled too.
	f2 := startFake(t, script(t, "tool t1 rm -rf build", "permission t1", "say never"))
	if _, err := f2.c.Initialize(ctx(t), nil); err != nil {
		t.Fatal(err)
	}
	go func() {
		r, _ := f2.c.Prompt(ctx(t), "fake-1", []ContentBlock{TextBlock("x")})
		done <- r
	}()
	req := <-f2.perm
	_ = f2.c.Cancel("fake-1")
	_ = f2.c.RespondPermission(req.ID, Cancelled())
	if r := <-done; r.StopReason != StopCancelled {
		t.Fatalf("cancelled permission: %q", r.StopReason)
	}
}

func TestFakeAgentLoadResumeAuthExit(t *testing.T) {
	f := startFake(t, "FAKEACP_LOAD=1", "FAKEACP_RESUME=1")
	init, err := f.c.Initialize(ctx(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !init.AgentCapabilities.LoadSession || !init.AgentCapabilities.SessionCapabilities.CanResume() {
		t.Fatalf("caps: %+v", init.AgentCapabilities)
	}
	if _, err := f.c.LoadSession(ctx(t), LoadSessionParams{SessionID: "old-7", Cwd: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	// The replay arrives before the answer.
	items := f.items()
	if len(items) != 2 || items[0].Kind != proto.ChatUser || items[1].Text != "previous answer" {
		t.Fatalf("replay: %+v", items)
	}
	if _, err := f.c.ResumeSession(ctx(t), LoadSessionParams{SessionID: "old-8", Cwd: "/tmp"}); err != nil {
		t.Fatal(err)
	}
	if len(f.items()) != 2 {
		t.Error("resume replayed")
	}

	a := startFake(t, "FAKEACP_AUTH=1")
	init, err = a.c.Initialize(ctx(t), nil)
	if err != nil || len(init.AuthMethods) != 1 || init.AuthMethods[0].ID != "login" {
		t.Fatalf("auth init: %+v %v", init, err)
	}
	var e *Error
	if _, err := a.c.NewSession(ctx(t), "/tmp", nil); !errors.As(err, &e) || e.Message != "Authentication required" {
		t.Fatalf("auth new: %v", err)
	}

	x := startFake(t, "FAKEACP_EXIT=3")
	if _, err := x.c.Initialize(ctx(t), nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("exited agent: %v", err)
	}
	_ = x.cmd.Wait()
	if x.cmd.ProcessState.ExitCode() != 3 {
		t.Errorf("exit code %d", x.cmd.ProcessState.ExitCode())
	}
}
