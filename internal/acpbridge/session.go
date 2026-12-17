package acpbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/digiogithub/agentd/internal/acp"
)

// session is one ACP session = one claude conversation. Its claude process
// lives while it works; when it exits (cancel, crash) the next prompt starts
// a new one with --resume.
type session struct {
	a         *Agent
	id        string // ACP sessionId = claude session id
	cwd       string
	mcpConfig string

	promptMu sync.Mutex // one prompt at a time

	mu      sync.Mutex
	proc    *proc
	started bool // the conversation exists on disk: start with --resume
	turn    *turn
	allow   map[string]bool // allow_always, per tool name
	closed  bool
}

type proc struct {
	// interrupted: SIGINT was sent (cancel). claude may exit after it; the
	// next prompt waits a moment for that before reusing the process.
	interrupted atomic.Bool
	cmd         *exec.Cmd
	stdin       io.WriteCloser
	done        chan struct{}
	stderr      *tailBuffer
}

// interruptSettle is how long a prompt after a cancel waits for an
// interrupted claude to exit before it writes to it again.
var interruptSettle = time.Second

type turnEnd struct {
	stop string
	err  error
}

type turn struct {
	ctx       context.Context
	cancelCtx context.CancelFunc
	end       chan turnEnd  // buffered 1
	fin       chan struct{} // closed when the turn ended
	once      sync.Once
	cancelled atomic.Bool
	authErr   string
	streamed  map[string]bool // message ids whose text came as partials
	blocks    map[int]string  // stream content block index -> type
	todo      map[string]bool // TodoWrite tool_use ids (shown as plan)
	tools     map[string]bool // tool_use ids announced as tool_call
	msgID     string          // current streamed message id
}

func (t *turn) finish(e turnEnd) {
	t.once.Do(func() {
		t.end <- e
		close(t.fin)
		t.cancelCtx()
	})
}

func (s *session) claudeArgs() []string {
	o := s.a.opt
	args := append([]string(nil), o.Claude[1:]...)
	args = append(args, "-p",
		"--input-format", "stream-json",
		"--output-format", "stream-json",
		"--verbose",
		"--include-partial-messages",
		"--permission-prompt-tool", PermissionTool,
		"--mcp-config", s.mcpConfig,
	)
	if s.started {
		args = append(args, "--resume", s.id)
	} else {
		args = append(args, "--session-id", s.id)
	}
	return append(args, o.ExtraArgs...)
}

// ensureProc starts claude when it is not running. s.mu must not be held.
func (s *session) ensureProc() error {
	s.mu.Lock()
	if p := s.proc; p != nil && p.interrupted.Load() {
		s.mu.Unlock()
		select {
		case <-p.done:
		case <-time.After(interruptSettle):
			p.interrupted.Store(false)
		}
		s.mu.Lock()
	}
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("session closed")
	}
	if s.proc != nil {
		select {
		case <-s.proc.done:
		default:
			return nil
		}
	}
	cmd := exec.Command(s.a.opt.Claude[0], s.claudeArgs()...)
	cmd.Dir, cmd.Env = s.cwd, s.a.opt.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	tb := &tailBuffer{max: 4 << 10}
	cmd.Stderr = tb
	if err := cmd.Start(); err != nil {
		return &acp.Error{Code: acp.CodeInternalError, Message: "cannot start claude: " + err.Error()}
	}
	p := &proc{cmd: cmd, stdin: stdin, done: make(chan struct{}), stderr: tb}
	s.proc = p
	go s.read(p, stdout)
	return nil
}

func (s *session) read(p *proc, stdout io.Reader) {
	br := bufio.NewReaderSize(stdout, 256<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			s.handleLine(line)
		}
		if err != nil {
			break
		}
	}
	werr := p.cmd.Wait()
	close(p.done)
	s.mu.Lock()
	if s.proc == p {
		s.proc = nil
	}
	t := s.turn
	s.mu.Unlock()
	if t == nil {
		return
	}
	if t.cancelled.Load() {
		t.finish(turnEnd{stop: acp.StopCancelled})
		return
	}
	if t.authErr != "" || isAuthText(p.stderr.String()) {
		t.finish(turnEnd{err: authError(firstNonEmpty(t.authErr, p.stderr.String()))})
		return
	}
	msg := "claude exited"
	if werr != nil {
		msg += ": " + werr.Error()
	}
	if tail := strings.TrimSpace(p.stderr.String()); tail != "" {
		msg += ": " + tail
	}
	t.finish(turnEnd{err: &acp.Error{Code: acp.CodeInternalError, Message: msg}})
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return strings.TrimSpace(b)
}

// prompt runs one turn: writes the user message and waits for its result.
func (s *session) prompt(blocks []acp.ContentBlock) (string, error) {
	s.promptMu.Lock()
	defer s.promptMu.Unlock()
	if err := s.ensureProc(); err != nil {
		return "", err
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &turn{ctx: ctx, cancelCtx: cancel, end: make(chan turnEnd, 1), fin: make(chan struct{}),
		streamed: map[string]bool{}, blocks: map[int]string{}, todo: map[string]bool{}, tools: map[string]bool{}}
	line, _ := json.Marshal(map[string]any{
		"type":               "user",
		"message":            map[string]any{"role": "user", "content": promptContent(blocks)},
		"parent_tool_use_id": nil,
	})
	s.mu.Lock()
	p := s.proc
	s.turn = t
	s.started = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.turn == t {
			s.turn = nil
		}
		s.mu.Unlock()
	}()
	if p == nil {
		return "", errors.New("claude is not running")
	}
	if _, err := p.stdin.Write(append(line, '\n')); err != nil {
		select {
		case e := <-t.end: // it exited meanwhile and the reader ended the turn
			return e.stop, e.err
		case <-time.After(2 * time.Second):
		}
		return "", fmt.Errorf("write prompt to claude: %w", err)
	}
	e := <-t.end
	return e.stop, e.err
}

// cancel ends the current turn: SIGINT to claude (documented: it ends the
// turn), open permission asks are denied, and after CancelGrace the
// process is killed.
func (s *session) cancel() {
	s.mu.Lock()
	t, p := s.turn, s.proc
	s.mu.Unlock()
	if t == nil {
		return
	}
	t.cancelled.Store(true)
	t.cancelCtx()
	if p == nil {
		t.finish(turnEnd{stop: acp.StopCancelled})
		return
	}
	p.interrupted.Store(true)
	_ = p.cmd.Process.Signal(syscall.SIGINT)
	go func() {
		select {
		case <-p.done:
		case <-time.After(s.a.opt.CancelGrace):
			select {
			case <-t.fin: // the turn ended; the process may go on
			default:
				_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
			}
		}
	}()
}

func (s *session) shutdown() {
	s.mu.Lock()
	s.closed = true
	p, t := s.proc, s.turn
	s.mu.Unlock()
	if t != nil {
		t.finish(turnEnd{stop: acp.StopCancelled})
	}
	if p == nil {
		return
	}
	_ = p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		}
	}
}

// ---- stream-json output ----

type streamMsg struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	SessionID string          `json:"session_id"`
	Message   json.RawMessage `json:"message"`
	Event     json.RawMessage `json:"event"`
	Error     string          `json:"error"`
	// result
	IsError    bool     `json:"is_error"`
	Result     string   `json:"result"`
	StopReason string   `json:"stop_reason"`
	Errors     []string `json:"errors"`
	APIStatus  *int     `json:"api_error_status"`
}

type msgBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type apiMessage struct {
	ID      string          `json:"id"`
	Content json.RawMessage `json:"content"`
}

func (m apiMessage) blocks() []msgBlock {
	var bs []msgBlock
	if json.Unmarshal(m.Content, &bs) == nil {
		return bs
	}
	var s string
	if json.Unmarshal(m.Content, &s) == nil && s != "" {
		return []msgBlock{{Type: "text", Text: s}}
	}
	return nil
}

func (s *session) handleLine(line []byte) {
	var m streamMsg
	if err := json.Unmarshal(line, &m); err != nil {
		s.a.log.Warn("acpbridge: bad stream-json line", "bytes", len(line))
		return
	}
	s.mu.Lock()
	t := s.turn
	s.mu.Unlock()
	switch m.Type {
	case "system":
		if m.Subtype == "init" && m.SessionID != "" && m.SessionID != s.id {
			s.a.log.Warn("acpbridge: claude reports another session id", "want", s.id, "got", m.SessionID)
		}
	case "stream_event":
		if t != nil {
			s.streamEvent(t, m.Event)
		}
	case "assistant":
		if t != nil {
			s.assistant(t, m)
		}
	case "user":
		if t != nil {
			s.user(t, m)
		}
	case "result":
		if t != nil {
			s.result(t, m)
		}
	}
}

func (s *session) chunk(kind, text, msgID string) {
	if text == "" {
		return
	}
	u := map[string]any{"sessionUpdate": kind, "content": acp.TextBlock(text)}
	if msgID != "" {
		u["messageId"] = msgID
	}
	s.a.update(s.id, u)
}

func (s *session) streamEvent(t *turn, raw json.RawMessage) {
	var ev struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
		ContentBlock struct {
			Type string `json:"type"`
		} `json:"content_block"`
		Delta struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"delta"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	switch ev.Type {
	case "message_start":
		t.msgID = ev.Message.ID
		t.blocks = map[int]string{}
	case "content_block_start":
		t.blocks[ev.Index] = ev.ContentBlock.Type
	case "content_block_delta":
		switch ev.Delta.Type {
		case "text_delta":
			t.streamed[t.msgID] = true
			s.chunk(acp.UpdateAgentMessageChunk, ev.Delta.Text, t.msgID)
		case "thinking_delta":
			t.streamed[t.msgID] = true
			s.chunk(acp.UpdateAgentThoughtChunk, ev.Delta.Thinking, t.msgID)
		}
	}
}

func (s *session) assistant(t *turn, m streamMsg) {
	var am apiMessage
	_ = json.Unmarshal(m.Message, &am)
	if m.Error == "authentication_failed" {
		t.authErr = "authentication_failed"
	}
	for _, b := range am.blocks() {
		switch b.Type {
		case "text":
			if t.authErr != "" || isAuthTextIfError(m, b.Text) {
				t.authErr = firstNonEmpty(b.Text, t.authErr)
			}
			if !t.streamed[am.ID] {
				s.chunk(acp.UpdateAgentMessageChunk, b.Text, am.ID)
			}
		case "thinking":
			if !t.streamed[am.ID] {
				s.chunk(acp.UpdateAgentThoughtChunk, b.Thinking, am.ID)
			}
		case "tool_use":
			s.toolUse(t, b)
		}
	}
}

// isAuthTextIfError: an assistant message carrying an error field whose text
// is the login message.
func isAuthTextIfError(m streamMsg, text string) bool {
	return m.Error != "" && isAuthText(text)
}

func (s *session) toolUse(t *turn, b msgBlock) {
	if b.ID == "" || t.tools[b.ID] || t.todo[b.ID] {
		return
	}
	var input map[string]any
	_ = json.Unmarshal(b.Input, &input)
	if b.Name == "TodoWrite" {
		if entries, ok := planEntries(input); ok {
			t.todo[b.ID] = true
			s.a.update(s.id, map[string]any{"sessionUpdate": acp.UpdatePlan, "entries": entries})
			return
		}
	}
	t.tools[b.ID] = true
	u := map[string]any{
		"sessionUpdate": acp.UpdateToolCall,
		"toolCallId":    b.ID,
		"title":         toolTitle(b.Name, input),
		"kind":          toolKind(b.Name),
		"status":        acp.ToolPending,
	}
	if len(b.Input) > 0 {
		u["rawInput"] = b.Input
	}
	if locs := toolLocations(input); locs != nil {
		u["locations"] = locs
	}
	s.a.update(s.id, u)
}

func (s *session) user(t *turn, m streamMsg) {
	var am apiMessage
	_ = json.Unmarshal(m.Message, &am)
	for _, b := range am.blocks() {
		if b.Type != "tool_result" || b.ToolUseID == "" || t.todo[b.ToolUseID] {
			continue
		}
		status := acp.ToolCompleted
		if b.IsError {
			status = acp.ToolFailed
		}
		u := map[string]any{
			"sessionUpdate": acp.UpdateToolCallUpdate,
			"toolCallId":    b.ToolUseID,
			"status":        status,
		}
		if text := resultText(b.Content); text != "" {
			tb := acp.TextBlock(text)
			u["content"] = []acp.ToolCallContent{{Type: acp.ToolContentContent, Content: &tb}}
		}
		s.a.update(s.id, u)
	}
}

func (s *session) result(t *turn, m streamMsg) {
	if t.cancelled.Load() {
		t.finish(turnEnd{stop: acp.StopCancelled})
		return
	}
	if stop, ok := stopReason(m.Subtype, m.StopReason, m.IsError); ok && t.authErr == "" {
		t.finish(turnEnd{stop: stop})
		return
	}
	text := firstNonEmpty(m.Result, strings.Join(m.Errors, "; "))
	if t.authErr != "" || isAuthText(text) || (m.APIStatus != nil && *m.APIStatus == 401) {
		t.finish(turnEnd{err: authError(firstNonEmpty(text, t.authErr))})
		return
	}
	if text == "" {
		text = m.Subtype
	}
	t.finish(turnEnd{err: &acp.Error{Code: acp.CodeInternalError, Message: "claude: " + text}})
}

// ---- permissions ----

// permission answers one permission prompt tool call: allow_always tools
// pass at once; otherwise the ACP client is asked.
func (s *session) permission(ctx context.Context, req approveRequest) Decision {
	s.mu.Lock()
	t := s.turn
	always := s.allow[req.ToolName]
	s.mu.Unlock()
	if always {
		return allow(req.Input)
	}
	if t == nil {
		return deny("no turn is running")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(t.ctx, cancel)
	defer stop()

	var input map[string]any
	_ = json.Unmarshal(req.Input, &input)
	id := req.ToolUseID
	if id == "" {
		id = "perm-" + newUUID()
	}
	title := toolTitle(req.ToolName, input)
	kind := toolKind(req.ToolName)
	status := acp.ToolPending
	tc := acp.ToolCall{ToolCallID: id, Title: &title, Kind: &kind, Status: &status}
	if len(req.Input) > 0 && string(req.Input) != "null" {
		tc.RawInput = req.Input
	}
	tc.Locations = toolLocations(input)
	params := acp.RequestPermissionParams{SessionID: s.id, ToolCall: tc, Options: []acp.PermissionOption{
		{OptionID: acp.PermAllowOnce, Name: "Allow", Kind: acp.PermAllowOnce},
		{OptionID: acp.PermAllowAlways, Name: "Always allow " + req.ToolName, Kind: acp.PermAllowAlways},
		{OptionID: acp.PermRejectOnce, Name: "Reject", Kind: acp.PermRejectOnce},
	}}
	var res acp.RequestPermissionResult
	if err := s.a.conn.Call(ctx, acp.MethodRequestPermission, params, &res); err != nil {
		if t.ctx.Err() != nil {
			return deny("The turn was cancelled.")
		}
		return deny("permission request failed: " + err.Error())
	}
	if res.Outcome.Outcome != acp.OutcomeSelected {
		return deny("The turn was cancelled.")
	}
	switch res.Outcome.OptionID {
	case acp.PermAllowAlways:
		s.mu.Lock()
		s.allow[req.ToolName] = true
		s.mu.Unlock()
		return allow(req.Input)
	case acp.PermAllowOnce:
		return allow(req.Input)
	}
	return deny("The user rejected this tool call.")
}

// ---- helpers ----

// tailBuffer keeps the last max bytes written (claude's stderr).
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
