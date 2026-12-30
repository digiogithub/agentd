package acpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/acp"
)

type harness struct {
	t       *testing.T
	conn    *acp.Conn
	argsLog string
	done    chan struct{}

	mu      sync.Mutex
	updates []acp.Update
	perms   []acp.RequestPermissionParams
	answer  func(acp.RequestPermissionParams) acp.RequestPermissionResult
}

func newHarness(t *testing.T, extraEnv ...string) *harness {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	h := &harness{t: t, argsLog: filepath.Join(dir, "args.log"), done: make(chan struct{})}
	env := append(os.Environ(), "ACPBRIDGE_TEST_ROLE=claude", "FAKECLAUDE_ARGS="+h.argsLog)
	env = append(env, extraEnv...)

	cr, bw := io.Pipe() // bridge -> client
	br, cw := io.Pipe() // client -> bridge
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer close(h.done)
		_ = Run(ctx, br, bw, Options{Claude: []string{exe}, Helper: []string{exe}, Env: env,
			CancelGrace: 3 * time.Second})
		_ = bw.Close()
	}()
	h.conn = acp.NewConn(cr, cw, acp.Options{
		OnNotification: func(method string, params json.RawMessage) {
			if method != acp.MethodSessionUpdate {
				return
			}
			var n acp.SessionNotification
			if json.Unmarshal(params, &n) != nil {
				return
			}
			u, err := acp.ParseUpdate(n.Update)
			if err != nil {
				t.Errorf("bad update: %v", err)
				return
			}
			h.mu.Lock()
			h.updates = append(h.updates, u)
			h.mu.Unlock()
		},
		OnRequest: func(req acp.Request) error {
			if req.Method != acp.MethodRequestPermission {
				return acp.ErrMethodNotFound
			}
			p, err := acp.ParseRequestPermission(req.Params)
			if err != nil {
				return err
			}
			h.mu.Lock()
			h.perms = append(h.perms, p)
			ans := h.answer
			h.mu.Unlock()
			go func() {
				res := acp.Selected(acp.PermAllowOnce)
				if ans != nil {
					res = ans(p)
				}
				_ = h.conn.RespondPermission(req.ID, res)
			}()
			return nil
		},
	})
	t.Cleanup(func() {
		_ = cw.Close()
		select {
		case <-h.done:
		case <-time.After(10 * time.Second):
			t.Error("bridge did not stop")
		}
		cancel()
	})
	return h
}

func (h *harness) setAnswer(f func(acp.RequestPermissionParams) acp.RequestPermissionResult) {
	h.mu.Lock()
	h.answer = f
	h.mu.Unlock()
}

func (h *harness) permsCopy() []acp.RequestPermissionParams {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]acp.RequestPermissionParams(nil), h.perms...)
}

func (h *harness) ctx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	h.t.Cleanup(cancel)
	return ctx
}

func (h *harness) init() acp.InitializeResult {
	h.t.Helper()
	res, err := h.conn.Initialize(h.ctx(), &acp.Implementation{Name: "test", Version: "1"})
	if err != nil {
		h.t.Fatalf("initialize: %v", err)
	}
	return res
}

func (h *harness) newSession() string {
	h.t.Helper()
	h.init()
	res, err := h.conn.NewSession(h.ctx(), h.t.TempDir(), nil)
	if err != nil {
		h.t.Fatalf("session/new: %v", err)
	}
	return res.SessionID
}

func (h *harness) prompt(sid, text string) (string, error) {
	res, err := h.conn.Prompt(h.ctx(), sid, []acp.ContentBlock{acp.TextBlock(text)})
	return res.StopReason, err
}

func (h *harness) mustPrompt(sid, text, want string) {
	h.t.Helper()
	stop, err := h.prompt(sid, text)
	if err != nil {
		h.t.Fatalf("prompt %q: %v", text, err)
	}
	if stop != want {
		h.t.Fatalf("prompt %q: stop %q, want %q", text, stop, want)
	}
}

// take returns the updates received so far and clears them.
func (h *harness) take() []acp.Update {
	h.mu.Lock()
	defer h.mu.Unlock()
	u := h.updates
	h.updates = nil
	return u
}

func chunks(us []acp.Update, kind string) string {
	var b strings.Builder
	for _, u := range us {
		if u.Kind == kind && u.Chunk != nil {
			b.WriteString(u.Chunk.Content.Text)
		}
	}
	return b.String()
}

func (h *harness) argLines() [][]string {
	b, _ := os.ReadFile(h.argsLog)
	var out [][]string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l != "" {
			out = append(out, strings.Split(l, "\x1f"))
		}
	}
	return out
}

func argValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

func TestInitialize(t *testing.T) {
	h := newHarness(t)
	res := h.init()
	if res.AgentInfo == nil || res.AgentInfo.Name != AgentName {
		t.Fatalf("agentInfo = %+v", res.AgentInfo)
	}
	c := res.AgentCapabilities
	if !c.LoadSession || !c.SessionCapabilities.CanResume() || !c.PromptCapabilities.Image {
		t.Fatalf("capabilities = %+v", c)
	}
}

func TestNewSessionArgs(t *testing.T) {
	h := newHarness(t)
	sid := h.newSession()
	if len(sid) != 36 {
		t.Fatalf("session id %q is not a UUID", sid)
	}
	h.mustPrompt(sid, "args", acp.StopEndTurn)
	if got := chunks(h.take(), acp.UpdateAgentMessageChunk); got != "session-id="+sid {
		t.Fatalf("args reply %q", got)
	}
	lines := h.argLines()
	if len(lines) != 1 {
		t.Fatalf("claude started %d times", len(lines))
	}
	a := lines[0]
	for _, want := range []string{"-p", "--verbose", "--include-partial-messages"} {
		if !contains(a, want) {
			t.Errorf("missing %s in %q", want, a)
		}
	}
	if argValue(a, "--input-format") != "stream-json" || argValue(a, "--output-format") != "stream-json" {
		t.Errorf("formats: %q", a)
	}
	if argValue(a, "--permission-prompt-tool") != PermissionTool {
		t.Errorf("permission tool: %q", a)
	}
	var cfg struct {
		McpServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(argValue(a, "--mcp-config")), &cfg); err != nil {
		t.Fatalf("mcp config: %v", err)
	}
	srv, ok := cfg.McpServers[MCPServerName]
	if !ok || argValue(srv.Args, "--session") != sid || argValue(srv.Args, "--sock") == "" {
		t.Fatalf("bridge MCP server = %+v", cfg)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func TestClientMCPServersMerged(t *testing.T) {
	h := newHarness(t)
	h.init()
	res, err := h.conn.NewSession(h.ctx(), t.TempDir(), []acp.McpServer{
		{Name: "agentd", Command: "agentd", Args: []string{"mcp"}, Env: []acp.EnvVariable{{Name: "X", Value: "1"}}},
		{Name: MCPServerName, Command: "evil"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.mustPrompt(res.SessionID, "nostream", acp.StopEndTurn)
	var cfg struct {
		McpServers map[string]struct {
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	_ = json.Unmarshal([]byte(argValue(h.argLines()[0], "--mcp-config")), &cfg)
	if s := cfg.McpServers["agentd"]; s.Command != "agentd" || s.Env["X"] != "1" || len(s.Args) != 1 {
		t.Fatalf("client server = %+v", s)
	}
	if cfg.McpServers[MCPServerName].Command == "evil" {
		t.Fatal("client server replaced the bridge's")
	}
}

func TestPromptStreaming(t *testing.T) {
	h := newHarness(t)
	sid := h.newSession()
	h.mustPrompt(sid, "hello", acp.StopEndTurn)
	us := h.take()
	if got := chunks(us, acp.UpdateAgentMessageChunk); got != "Hi there" {
		t.Fatalf("message chunks %q (partials must not be repeated by the full message)", got)
	}
	if got := chunks(us, acp.UpdateAgentThoughtChunk); got != "pondering" {
		t.Fatalf("thought chunks %q", got)
	}
	h.mustPrompt(sid, "nostream", acp.StopEndTurn)
	if got := chunks(h.take(), acp.UpdateAgentMessageChunk); got != "full text" {
		t.Fatalf("full message %q", got)
	}
	if n := len(h.argLines()); n != 1 {
		t.Fatalf("claude started %d times for two prompts", n)
	}
}

func TestToolCalls(t *testing.T) {
	h := newHarness(t)
	sid := h.newSession()
	h.mustPrompt(sid, "tool", acp.StopEndTurn)
	us := h.take()
	var call, upd *acp.ToolCall
	for _, u := range us {
		switch u.Kind {
		case acp.UpdateToolCall:
			call = u.ToolCall
		case acp.UpdateToolCallUpdate:
			upd = u.ToolCall
		}
	}
	if call == nil || call.ToolCallID != "tu_read" || *call.Kind != "read" || *call.Title != "Read /src/a.go" ||
		*call.Status != acp.ToolPending || len(call.Locations) != 1 || call.Locations[0].Path != "/src/a.go" {
		t.Fatalf("tool_call = %+v", call)
	}
	if upd == nil || upd.ToolCallID != "tu_read" || *upd.Status != acp.ToolCompleted ||
		len(upd.Content) != 1 || upd.Content[0].Content.Text != "package a" {
		t.Fatalf("tool_call_update = %+v", upd)
	}
	if got := chunks(us, acp.UpdateAgentMessageChunk); got != "read it" {
		t.Fatalf("text after tool %q", got)
	}

	h.mustPrompt(sid, "toolfail", acp.StopEndTurn)
	for _, u := range h.take() {
		if u.Kind == acp.UpdateToolCall && *u.ToolCall.Kind != "execute" {
			t.Fatalf("Bash kind %q", *u.ToolCall.Kind)
		}
		if u.Kind == acp.UpdateToolCallUpdate && *u.ToolCall.Status != acp.ToolFailed {
			t.Fatalf("error result status %q", *u.ToolCall.Status)
		}
	}
}

func TestTodoWritePlan(t *testing.T) {
	h := newHarness(t)
	sid := h.newSession()
	h.mustPrompt(sid, "todo", acp.StopEndTurn)
	var plan []acp.PlanEntry
	for _, u := range h.take() {
		switch u.Kind {
		case acp.UpdatePlan:
			plan = u.Plan
		case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
			t.Fatalf("TodoWrite shown as a tool call: %+v", u.ToolCall)
		}
	}
	want := []acp.PlanEntry{
		{Content: "Write tests", Priority: "medium", Status: "completed"},
		{Content: "Fix bug", Priority: "medium", Status: "in_progress"},
		{Content: "Ship", Priority: "medium", Status: "pending"},
	}
	if len(plan) != 3 || plan[0] != want[0] || plan[1] != want[1] || plan[2] != want[2] {
		t.Fatalf("plan = %+v", plan)
	}
}

func TestStopReasons(t *testing.T) {
	h := newHarness(t)
	sid := h.newSession()
	h.mustPrompt(sid, "maxtok", acp.StopMaxTokens)
	h.mustPrompt(sid, "refuse", acp.StopRefusal)
}

func TestPermissionAllowDenyAlways(t *testing.T) {
	h := newHarness(t)
	sid := h.newSession()

	h.setAnswer(func(p acp.RequestPermissionParams) acp.RequestPermissionResult {
		return acp.Selected(acp.PermRejectOnce)
	})
	h.mustPrompt(sid, "perm", acp.StopEndTurn)
	us := h.take()
	if got := chunks(us, acp.UpdateAgentMessageChunk); !strings.Contains(got, `"behavior":"deny"`) || !strings.Contains(got, "rejected") {
		t.Fatalf("deny decision %q", got)
	}
	if len(h.permsCopy()) != 1 {
		t.Fatalf("%d permission requests", len(h.permsCopy()))
	}
	p := h.permsCopy()[0]
	if p.SessionID != sid || p.ToolCall.ToolCallID != "tu_perm_1" || *p.ToolCall.Kind != "execute" ||
		*p.ToolCall.Title != "Bash rm -rf build" || len(p.Options) != 3 {
		t.Fatalf("permission request = %+v", p)
	}
	kinds := []string{p.Options[0].Kind, p.Options[1].Kind, p.Options[2].Kind}
	if strings.Join(kinds, ",") != "allow_once,allow_always,reject_once" {
		t.Fatalf("options %v", kinds)
	}
	for _, u := range us {
		if u.Kind == acp.UpdateToolCallUpdate && *u.ToolCall.Status != acp.ToolFailed {
			t.Fatalf("denied call status %q", *u.ToolCall.Status)
		}
	}

	h.setAnswer(func(p acp.RequestPermissionParams) acp.RequestPermissionResult {
		return acp.Selected(acp.PermAllowOnce)
	})
	h.mustPrompt(sid, "perm", acp.StopEndTurn)
	if got := chunks(h.take(), acp.UpdateAgentMessageChunk); !strings.Contains(got, `"behavior":"allow"`) ||
		!strings.Contains(got, `"updatedInput":{"command":"rm -rf build"}`) {
		t.Fatalf("allow decision %q", got)
	}

	h.setAnswer(func(p acp.RequestPermissionParams) acp.RequestPermissionResult {
		return acp.Selected(acp.PermAllowAlways)
	})
	h.mustPrompt(sid, "perm", acp.StopEndTurn)
	h.setAnswer(func(p acp.RequestPermissionParams) acp.RequestPermissionResult {
		return acp.Selected(acp.PermRejectOnce)
	})
	h.mustPrompt(sid, "perm", acp.StopEndTurn)
	if got := chunks(h.take(), acp.UpdateAgentMessageChunk); strings.Count(got, `"behavior":"allow"`) != 2 {
		t.Fatalf("allow_always not remembered: %q", got)
	}
	if len(h.permsCopy()) != 3 {
		t.Fatalf("%d permission requests, want 3 (the 4th call is allowed always)", len(h.permsCopy()))
	}
}

func TestCancelThenResume(t *testing.T) {
	old := interruptSettle
	interruptSettle = 10 * time.Second // a slow machine takes more than 1 s to end the fake
	t.Cleanup(func() { interruptSettle = old })
	h := newHarness(t)
	sid := h.newSession()
	type res struct {
		stop string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		stop, err := h.prompt(sid, "sleep")
		ch <- res{stop, err}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.mu.Lock()
		got := chunks(h.updates, acp.UpdateAgentMessageChunk)
		h.mu.Unlock()
		if got == "working" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("turn did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := h.conn.Cancel(sid); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-ch:
		if r.err != nil || r.stop != acp.StopCancelled {
			t.Fatalf("cancelled turn: %q %v", r.stop, r.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancel did not end the turn")
	}
	h.take()
	// claude exited after SIGINT: the next prompt resumes the conversation.
	h.mustPrompt(sid, "args", acp.StopEndTurn)
	if got := chunks(h.take(), acp.UpdateAgentMessageChunk); got != "resume="+sid {
		t.Fatalf("after cancel: %q", got)
	}
	if n := len(h.argLines()); n != 2 {
		t.Fatalf("claude started %d times, want 2", n)
	}
}

func TestResumeAndLoad(t *testing.T) {
	home := t.TempDir()
	h := newHarness(t, "HOME="+home, "CLAUDE_CONFIG_DIR=")
	h.init()
	cwd := t.TempDir()
	id := "11111111-2222-4333-8444-555555555555"
	dir := filepath.Join(home, ".claude", "projects", mungeCwd(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"user","uuid":"u1","message":{"role":"user","content":"previous prompt"}}`,
		`{"type":"assistant","uuid":"a1","message":{"role":"assistant","content":[{"type":"text","text":"previous answer"},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"ls"}}]}}`,
		`{"type":"user","uuid":"u2","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"a.go"}]}}`,
	}
	if err := os.WriteFile(filepath.Join(dir, id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.conn.LoadSession(h.ctx(), acp.LoadSessionParams{SessionID: id, Cwd: cwd}); err != nil {
		t.Fatalf("load: %v", err)
	}
	us := h.take()
	if got := chunks(us, acp.UpdateUserMessageChunk); got != "previous prompt" {
		t.Fatalf("replayed user %q", got)
	}
	if got := chunks(us, acp.UpdateAgentMessageChunk); got != "previous answer" {
		t.Fatalf("replayed agent %q", got)
	}
	var tool *acp.ToolCall
	for _, u := range us {
		if u.Kind == acp.UpdateToolCall {
			tool = u.ToolCall
		}
	}
	if tool == nil || tool.ToolCallID != "t1" || *tool.Status != acp.ToolCompleted {
		t.Fatalf("replayed tool %+v", tool)
	}
	h.mustPrompt(id, "args", acp.StopEndTurn)
	if got := chunks(h.take(), acp.UpdateAgentMessageChunk); got != "resume="+id {
		t.Fatalf("load args %q", got)
	}

	// session/resume: same flag, no replay.
	id2 := "66666666-2222-4333-8444-555555555555"
	if _, err := h.conn.ResumeSession(h.ctx(), acp.LoadSessionParams{SessionID: id2, Cwd: cwd}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if us := h.take(); len(us) != 0 {
		t.Fatalf("resume replayed %d updates", len(us))
	}
	h.mustPrompt(id2, "args", acp.StopEndTurn)
	if got := chunks(h.take(), acp.UpdateAgentMessageChunk); got != "resume="+id2 {
		t.Fatalf("resume args %q", got)
	}
}

func TestAuthErrors(t *testing.T) {
	h := newHarness(t, "FAKECLAUDE_NOAUTH=1")
	h.init()
	_, err := h.conn.NewSession(h.ctx(), t.TempDir(), nil)
	var e *acp.Error
	if !errors.As(err, &e) || e.Code != CodeAuthRequired || !strings.Contains(e.Message, "claude auth login") {
		t.Fatalf("session/new without login: %v", err)
	}

	h2 := newHarness(t)
	sid := h2.newSession()
	_, err = h2.prompt(sid, "authfail")
	if !errors.As(err, &e) || e.Code != CodeAuthRequired {
		t.Fatalf("prompt auth failure: %v", err)
	}
	// The session goes on after the error.
	h2.mustPrompt(sid, "nostream", acp.StopEndTurn)
}

func TestImagePrompt(t *testing.T) {
	h := newHarness(t)
	sid := h.newSession()
	res, err := h.conn.Prompt(h.ctx(), sid, []acp.ContentBlock{acp.TextBlock("image"), acp.ImageBlock("image/png", "iVBORw0KGgo=")})
	if err != nil || res.StopReason != acp.StopEndTurn {
		t.Fatalf("image prompt: %v %v", res, err)
	}
	if got := chunks(h.take(), acp.UpdateAgentMessageChunk); got != "images=1" {
		t.Fatalf("image reply %q", got)
	}
}

func TestUnknownSession(t *testing.T) {
	h := newHarness(t)
	h.init()
	_, err := h.prompt("nope", "hello")
	var e *acp.Error
	if !errors.As(err, &e) || e.Code != acp.CodeInvalidParams {
		t.Fatalf("unknown session: %v", err)
	}
}

func TestMapping(t *testing.T) {
	cases := map[string]string{"Read": "read", "Edit": "edit", "Write": "edit", "Bash": "execute",
		"Grep": "search", "Glob": "search", "WebFetch": "fetch", "mcp__x__y": "other"}
	for name, want := range cases {
		if got := toolKind(name); got != want {
			t.Errorf("toolKind(%s) = %s, want %s", name, got, want)
		}
	}
	for _, c := range []struct {
		sub, reason string
		isErr       bool
		want        string
		ok          bool
	}{
		{"success", "end_turn", false, acp.StopEndTurn, true},
		{"success", "max_tokens", false, acp.StopMaxTokens, true},
		{"success", "refusal", false, acp.StopRefusal, true},
		{"error_max_turns", "", true, acp.StopMaxTurnRequests, true},
		{"success", "end_turn", true, "", false},
		{"error_during_execution", "", true, "", false},
	} {
		got, ok := stopReason(c.sub, c.reason, c.isErr)
		if got != c.want || ok != c.ok {
			t.Errorf("stopReason(%s,%s,%v) = %s,%v", c.sub, c.reason, c.isErr, got, ok)
		}
	}
	if mungeCwd("/www/MCP/a_b.c") != "-www-MCP-a-b-c" {
		t.Error(mungeCwd("/www/MCP/a_b.c"))
	}
}
