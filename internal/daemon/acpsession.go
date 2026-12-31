package daemon

// ACP sessions (plan docs/plans/agentd/plans/acp-sessions_plan.md): an agent
// started with its profile's acp_cmd and driven over the Agent Client
// Protocol (JSON-RPC on its stdio) instead of a PTY. The daemon owns the
// process (own process group, pipes), the acp.Conn, the folded acp.State (chat
// items, plan, modes, open permission request) and a log of the JSON-RPC
// stream. There is no terminal: attach, type and act keys are refused; view,
// chat, act prompt/choose/interrupt/cancel and delivery work on the state.

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/digiogithub/agentd/internal/acp"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/screen"
	"github.com/digiogithub/agentd/internal/session"
)

// ACP session timings and limits.
const (
	// acpSetupTimeout bounds initialize and session/new|load|resume (npx may
	// download the adapter on first use).
	acpSetupTimeout = 10 * time.Minute
	// acpKillGrace is the wait between SIGTERM of the process group and
	// SIGKILL.
	acpKillGrace = 3 * time.Second
	// acpExitDrain bounds the wait for the last messages after the process
	// exited.
	acpExitDrain = 2 * time.Second
	// acpStderrTail is how much of the agent's stderr is kept for the exit
	// note.
	acpStderrTail = 2 << 10
	// acpOutputLines caps the tool output lines a flattened view shows.
	acpOutputLines = 20
)

// Setup phases of an ACP session.
const (
	acpStarting = "starting" // initialize / session/new not answered yet
	acpReady    = "ready"    // the ACP session exists: prompts are accepted
	acpFailed   = "failed"   // setup failed: the process is being stopped
)

// acpHooks connect a session to its registry entry (turns, tasks, delivery).
type acpHooks struct {
	input   func(kind string, stop bool) // entry.noteInput
	plan    func([]acp.PlanEntry)        // plan update -> task list
	ready   func()                       // setup done: kick delivery
	turnEnd func()                       // a prompt ended: kick delivery
}

// acpSession is one ACP agent process.
type acpSession struct {
	spec      session.Spec // Name, Cwd, Cmd (resolved argv), Env (AGENTD_*)
	pid       int
	proc      *os.Process
	startedAt time.Time
	stdin     *os.File // write end of the agent's stdin
	stdout    *os.File // read end of its stdout (the JSON-RPC stream)
	stderr    *os.File // read end of its stderr
	conn      *acp.Conn
	log       *acpLog
	hooks     acpHooks
	// mcp are the MCP servers given to session/new|load|resume.
	mcp []acp.McpServer

	stderrDone chan struct{}
	done       chan struct{} // closed once the process exited and was reaped
	detaching  atomic.Bool

	mu        sync.Mutex
	st        *acp.State
	phase     string
	sid       string
	agent     *proto.ACPAgent
	caps      acp.AgentCapabilities
	prompting bool
	promptSeq uint64 // prompts started (the view notices turns shorter than a refresh)
	// outSeq counts agent messages that arrived outside a turn (see
	// onNotification); turnEnded is when the last prompt was answered.
	outSeq     uint64
	turnEnded  time.Time
	resumed    bool
	lastOutput time.Time
	errTail    []byte
	changed    chan struct{}
	exited     bool
	exitCode   int
	// lines caches the flattened chat for st's revision linesRev.
	lines    []screen.Line
	linesRev uint64
	linesSet bool
}

// acpStart starts argv (absolute program) as an ACP agent. It does not talk
// to it yet: begin runs the setup once the entry is registered.
func acpStart(spec session.Spec, env []string, logMax int64, hooks acpHooks, mcp []acp.McpServer) (*acpSession, error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		closeFiles(inR, inW)
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		closeFiles(inR, inW, outR, outW)
		return nil, err
	}
	proc, err := os.StartProcess(spec.Cmd[0], spec.Cmd, &os.ProcAttr{
		Dir: spec.Cwd, Env: env, Files: []*os.File{inR, outW, errW},
		Sys: &syscall.SysProcAttr{Setpgid: true},
	})
	closeFiles(inR, outW, errW)
	if err != nil {
		closeFiles(inW, outR, errR)
		return nil, fmt.Errorf("start %s: %w", spec.Cmd[0], err)
	}
	a := &acpSession{
		spec: spec, pid: proc.Pid, proc: proc, startedAt: time.Now(),
		stdin: inW, stdout: outR, stderr: errR, hooks: hooks, mcp: mcp,
		log: openACPLog(spec.LogPath, logMax), st: acp.NewState(), phase: acpStarting,
		changed: make(chan struct{}), done: make(chan struct{}),
	}
	a.connect(acp.ConnState{NextID: 1})
	go a.readStderr()
	go a.wait()
	return a, nil
}

func closeFiles(fs ...*os.File) {
	for _, f := range fs {
		_ = f.Close()
	}
}

// connect starts the JSON-RPC connection over the pipes (st: a handed-over
// connection state, or a fresh one).
func (a *acpSession) connect(st acp.ConnState) {
	a.stderrDone = make(chan struct{})
	r := &acpReader{f: a.stdout, ls: a.log.stream("< "), touch: a.touch}
	w := &acpWriter{f: a.stdin, ls: a.log.stream("> ")}
	a.conn = acp.NewConnFromState(r, w, st, acp.Options{
		OnNotification:   a.onNotification,
		OnRequest:        a.onRequest,
		OnOrphanResponse: a.onOrphan,
		MaxLine:          proto.MaxLineSize,
	})
}

// begin runs the ACP setup in the background: initialize, then
// session/resume or session/load when resumeID is set and the agent offers
// them, else session/new.
func (a *acpSession) begin(resumeID string) { go a.setup(resumeID) }

func (a *acpSession) setup(resumeID string) {
	ctx, cancel := context.WithTimeout(context.Background(), acpSetupTimeout)
	defer cancel()
	init, err := a.conn.Initialize(ctx, &acp.Implementation{Name: "agentd", Title: "agentd", Version: Version})
	if err != nil {
		a.fail("ACP initialize failed: " + errText(err))
		return
	}
	a.mu.Lock()
	if init.AgentInfo != nil {
		a.agent = &proto.ACPAgent{Name: init.AgentInfo.Name, Title: init.AgentInfo.Title, Version: init.AgentInfo.Version}
	}
	a.caps = init.AgentCapabilities
	a.signalLocked()
	a.mu.Unlock()

	var sid string
	var modes *acp.SessionModeState
	if resumeID != "" {
		p := acp.LoadSessionParams{SessionID: resumeID, Cwd: a.spec.Cwd, McpServers: a.mcp}
		switch {
		case init.AgentCapabilities.SessionCapabilities.CanResume():
			if r, err := a.conn.ResumeSession(ctx, p); err == nil {
				sid, modes = resumeID, r.Modes
			}
		case init.AgentCapabilities.LoadSession:
			// The agent replays the conversation as session/update
			// notifications before it answers: they fold into the chat.
			if r, err := a.conn.LoadSession(ctx, p); err == nil {
				sid, modes = resumeID, r.Modes
			}
		}
		if sid == "" {
			a.note("Could not resume ACP session " + resumeID + "; starting a new one")
		}
	}
	if sid == "" {
		r, err := a.conn.NewSession(ctx, a.spec.Cwd, a.mcp)
		if err != nil {
			if authNeeded(err, init) {
				a.fail(authMessage(err, init))
			} else {
				a.fail("ACP session/new failed: " + errText(err))
			}
			return
		}
		sid, modes = r.SessionID, r.Modes
	}
	a.mu.Lock()
	if a.phase == acpStarting {
		a.sid, a.phase = sid, acpReady
		a.resumed = resumeID != "" && sid == resumeID
		a.st.SetModes(modes)
	}
	a.signalLocked()
	a.mu.Unlock()
	if a.hooks.ready != nil {
		a.hooks.ready()
	}
}

// authNeeded: session/new failed because the agent wants a login (agentd
// never drives one).
func authNeeded(err error, init acp.InitializeResult) bool {
	var e *acp.Error
	if !errors.As(err, &e) {
		return false
	}
	return e.Code == -32000 || strings.Contains(strings.ToLower(e.Message), "auth") ||
		(len(init.AuthMethods) > 0 && e.Code != acp.CodeMethodNotFound && e.Code != acp.CodeInvalidParams)
}

func authMessage(err error, init acp.InitializeResult) string {
	msg := "The agent needs a login: " + errText(err) + "."
	var ways []string
	for _, m := range init.AuthMethods {
		w := m.Name
		if m.Description != "" {
			w += " (" + m.Description + ")"
		}
		ways = append(ways, w)
	}
	if len(ways) > 0 {
		msg += " It offers: " + strings.Join(ways, "; ") + "."
	}
	return msg + " Log in with the agent's own CLI, then start the session again."
}

func errText(err error) string {
	var e *acp.Error
	if errors.As(err, &e) {
		return e.Message
	}
	return err.Error()
}

// fail ends a session whose setup failed: a note in the chat, then the
// process is stopped (the session exits).
func (a *acpSession) fail(msg string) {
	a.mu.Lock()
	if a.exited {
		a.mu.Unlock()
		return
	}
	a.phase = acpFailed
	a.st.AddSystem(msg)
	a.signalLocked()
	a.mu.Unlock()
	_ = a.Terminate(syscall.SIGTERM)
}

// note adds a system note to the chat.
func (a *acpSession) note(msg string) {
	a.mu.Lock()
	a.st.AddSystem(msg)
	a.signalLocked()
	a.mu.Unlock()
}

func (a *acpSession) touch() {
	a.mu.Lock()
	a.lastOutput = time.Now()
	a.mu.Unlock()
}

// signalLocked wakes the view watcher (a.mu held).
func (a *acpSession) signalLocked() {
	close(a.changed)
	a.changed = make(chan struct{})
}

// Changed is closed at the next change of the session's state.
func (a *acpSession) Changed() <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.changed
}

// ---- protocol handlers (read goroutine: never block) ----

func (a *acpSession) onNotification(method string, params json.RawMessage) {
	if method != acp.MethodSessionUpdate {
		return
	}
	a.mu.Lock()
	u, err := a.st.ApplyNotification(params)
	if err == nil {
		if a.outOfTurnLocked(u, time.Now()) {
			a.outSeq++
		}
		a.signalLocked()
	}
	a.mu.Unlock()
	if err == nil && u.Kind == acp.UpdatePlan && a.hooks.plan != nil {
		a.hooks.plan(u.Plan)
	}
}

// acpTrailGrace is how long after a prompt's answer agent text still counts
// as the tail of that turn (some agents flush chunks just behind it).
const acpTrailGrace = 2 * time.Second

// outOfTurnLocked reports whether u is agent text the agent wrote on its own:
// an agent_message_chunk with text, while no prompt is in flight, in a ready
// session (the history replayed by session/load arrives before it is ready),
// and not trailing just behind a prompt's answer. The view sets attention
// for it, as for a finished turn. Commands, plan, mode and usage updates,
// thoughts and tool calls never count.
func (a *acpSession) outOfTurnLocked(u acp.Update, now time.Time) bool {
	if u.Kind != acp.UpdateAgentMessageChunk || u.Chunk == nil || strings.TrimSpace(u.Chunk.Content.Text) == "" {
		return false
	}
	if a.prompting || a.phase != acpReady || a.exited {
		return false
	}
	return a.turnEnded.IsZero() || now.Sub(a.turnEnded) > acpTrailGrace
}

func (a *acpSession) onRequest(req acp.Request) error {
	if req.Method != acp.MethodRequestPermission {
		return acp.ErrMethodNotFound // fs/*, terminal/*: not offered in initialize
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if old := a.st.Permission(); old != nil {
		// A new request replaces an unanswered one: that one is cancelled.
		_ = a.conn.RespondPermission(old.RequestID, acp.Cancelled())
	}
	if err := a.st.SetPermission(req); err != nil {
		return &acp.Error{Code: acp.CodeInvalidParams, Message: err.Error()}
	}
	a.signalLocked()
	return nil
}

// onOrphan gets answers to calls sent before a handoff: a prompt answer ends
// the turn that was in flight.
func (a *acpSession) onOrphan(_ int64, method string, result json.RawMessage, rerr *acp.Error) {
	if method != acp.MethodSessionPrompt {
		return
	}
	var res acp.PromptResult
	var err error
	if rerr != nil {
		err = rerr
	} else {
		_ = json.Unmarshal(result, &res)
	}
	a.endTurn(res.StopReason, err)
}

// ---- prompts and permissions ----

// readyErr is why a prompt cannot be sent now (nil = it can).
func (a *acpSession) readyErrLocked() error {
	switch {
	case a.exited:
		return proto.Errorf(proto.CodeExited, "session %q has exited", a.spec.Name)
	case a.phase != acpReady:
		return proto.Errorf(proto.CodeNotReady, "session %q is still starting (ACP setup)", a.spec.Name)
	case a.prompting:
		return busyErr(proto.BusyWorking, "session %q is working on a prompt; wait for the turn to end (force cancels it)", a.spec.Name)
	}
	return nil
}

// prompt sends blocks as a user turn (session/prompt, answered when the turn
// ends: that wait runs in the background). origin is the turn's input origin.
func (a *acpSession) prompt(blocks []acp.ContentBlock, origin string) error {
	a.mu.Lock()
	if err := a.readyErrLocked(); err != nil {
		a.mu.Unlock()
		return err
	}
	if a.hooks.input != nil {
		a.hooks.input(origin, false) // before the status turns working
	}
	a.prompting = true
	a.promptSeq++
	a.st.AddUser(blocks)
	sid := a.sid
	a.signalLocked()
	a.mu.Unlock()
	go func() {
		res, err := a.conn.Prompt(context.Background(), sid, blocks)
		if errors.Is(err, acp.ErrDetached) {
			return // handed over: the next daemon gets the answer (onOrphan)
		}
		a.endTurn(res.StopReason, err)
	}()
	return nil
}

// endTurn records the end of the prompt in flight.
func (a *acpSession) endTurn(stop string, err error) {
	if stop == acp.StopCancelled && a.hooks.input != nil {
		a.hooks.input(OriginAct, true) // the turn was aborted
	}
	a.mu.Lock()
	a.prompting = false
	a.turnEnded = time.Now()
	switch {
	case err == nil:
		a.st.EndTurn(stop)
	case a.exited || errors.Is(err, acp.ErrClosed):
		a.st.EndTurn("") // the exit note says why
	default:
		a.st.EndTurn("")
		a.st.AddSystem("Prompt failed: " + errText(err))
	}
	if p := a.st.Permission(); p != nil {
		a.st.ClearPermission() // a request of an ended turn cannot be answered any more
	}
	a.signalLocked()
	a.mu.Unlock()
	if a.hooks.turnEnd != nil {
		a.hooks.turnEnd()
	}
}

// cancel stops the current turn: the open permission request is answered
// cancelled and session/cancel is sent when a prompt is in flight. It
// reports whether there was anything to stop.
func (a *acpSession) cancel() bool {
	a.mu.Lock()
	did := false
	if p := a.st.Permission(); p != nil {
		_ = a.conn.RespondPermission(p.RequestID, acp.Cancelled())
		a.st.ClearPermission()
		a.signalLocked()
		did = true
	}
	prompting, sid := a.prompting, a.sid
	a.mu.Unlock()
	if prompting && sid != "" {
		_ = a.conn.Cancel(sid)
		did = true
	}
	if did && a.hooks.input != nil {
		a.hooks.input(OriginAct, true)
	}
	return did
}

// waitTurnEnd waits until no prompt is in flight (false on timeout or exit).
func (a *acpSession) waitTurnEnd(ctx context.Context, d time.Duration) bool {
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	for {
		a.mu.Lock()
		busy, ch := a.prompting, a.changed
		a.mu.Unlock()
		if !busy {
			return true
		}
		select {
		case <-ch:
		case <-a.done:
			return false
		case <-deadline.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// permOptionID is the view option id of a permission option: the agent's
// optionId hashed with the request id, so an option of another request never
// matches.
func permOptionID(reqID json.RawMessage, optionID string) string {
	h := sha1.Sum([]byte(string(reqID) + "\x00" + optionID))
	return "p" + hex.EncodeToString(h[:])[:12]
}

// permInstance is the menu instance of an open permission request.
func permInstance(p *acp.Permission) string {
	if p == nil {
		return ""
	}
	return "acp-perm:" + string(p.RequestID)
}

// answer selects option id (a view option id) of the open permission
// request. instance must be the request the client saw.
func (a *acpSession) answer(id, instance string) (label string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.st.Permission()
	if p == nil || permInstance(p) != instance {
		return "", errPermGone
	}
	for _, o := range p.Options {
		if permOptionID(p.RequestID, o.OptionID) == id {
			if err := a.conn.RespondPermission(p.RequestID, acp.Selected(o.OptionID)); err != nil {
				return "", err
			}
			a.st.ClearPermission()
			a.signalLocked()
			return o.Name, nil
		}
	}
	return "", errPermGone
}

var errPermGone = errors.New("permission request gone")

// ---- state for the view, chat and ls ----

// acpSnap is what the view needs, read under one lock.
type acpSnap struct {
	status     screen.Status
	perm       *acp.Permission
	lines      []screen.Line
	exitCode   *int
	lastOutput time.Time
	promptSeq  uint64
	outSeq     uint64
	agent      *proto.ACPAgent
}

func (a *acpSession) snapshot() acpSnap {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := acpSnap{perm: a.st.Permission(), lastOutput: a.lastOutput, promptSeq: a.promptSeq, outSeq: a.outSeq, agent: a.agent}
	switch {
	case a.exited:
		s.status = screen.StatusExited
		code := a.exitCode
		s.exitCode = &code
		s.perm = nil
	case a.phase != acpReady:
		s.status = screen.StatusStarting
	case s.perm != nil:
		s.status = screen.StatusWaiting
	case a.prompting:
		s.status = screen.StatusWorking
	default:
		s.status = screen.StatusIdle
	}
	if !a.linesSet || a.linesRev != a.st.Rev() {
		a.lines, a.linesRev, a.linesSet = flattenChat(a.st.Items()), a.st.Rev(), true
	}
	s.lines = a.lines
	return s
}

// items returns the chat items.
func (a *acpSession) items() []proto.ChatItem {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st.Items()
}

// info is SessionInfo.ACP.
func (a *acpSession) info() *proto.ACPInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := &proto.ACPInfo{SessionID: a.sid, Commands: a.st.Commands()}
	if a.agent != nil {
		ag := *a.agent
		out.Agent = &ag
	}
	out.Modes, out.Mode = a.st.Modes()
	return out
}

// imageCapable reports promptCapabilities.image.
func (a *acpSession) imageCapable() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.caps.PromptCapabilities.Image
}

// flattenChat renders chat items as view lines (agentd view, dump, preview).
func flattenChat(items []proto.ChatItem) []screen.Line {
	var out []screen.Line
	add := func(t string) { out = append(out, screen.Line{Text: t, Role: screen.RoleTranscript}) }
	for i, it := range items {
		if i > 0 {
			add("")
		}
		lines := strings.Split(strings.TrimRight(it.Text, "\n"), "\n")
		switch it.Kind {
		case proto.ChatUser:
			for j, l := range lines {
				if j == 0 {
					add("❯ " + l)
				} else {
					add("  " + l)
				}
			}
		case proto.ChatReasoning:
			add("∴ " + lines[0])
		case proto.ChatTool:
			head := "● " + it.Title
			switch {
			case it.Running:
				head += " …"
			case it.OK != nil && *it.OK:
				head += " ✓"
			case it.OK != nil:
				head += " ✗"
			}
			add(head)
			if strings.TrimSpace(it.Text) != "" {
				if len(lines) > acpOutputLines {
					add(fmt.Sprintf("  ⎿ … %d lines", len(lines)-acpOutputLines))
					lines = lines[len(lines)-acpOutputLines:]
				}
				for _, l := range lines {
					add("  ⎿ " + l)
				}
			}
		case proto.ChatSystem:
			for _, l := range lines {
				add("※ " + l)
			}
		default:
			for _, l := range lines {
				add(l)
			}
		}
	}
	return out
}

// ---- delivery.Target and delivery.Prompter ----

func (a *acpSession) Name() string { return a.spec.Name }

func (a *acpSession) State() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.exited {
		return session.StateExited
	}
	return session.StateRunning
}

func (a *acpSession) LastOutput() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastOutput
}

func (a *acpSession) LastHumanInput() time.Time  { return time.Time{} }
func (a *acpSession) StartedAt() time.Time       { return a.startedAt }
func (a *acpSession) HumanDraftSince() time.Time { return time.Time{} }
func (a *acpSession) ScreenFiltered(session.ScreenOpts) (string, string) {
	return "", ""
}
func (a *acpSession) Paste(string) error { return errors.New("acp session has no terminal") }
func (a *acpSession) Write([]byte, bool) (int, error) {
	return 0, errors.New("acp session has no terminal")
}

// PromptReady: set up, no prompt in flight, no permission request open.
func (a *acpSession) PromptReady() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.readyErrLocked() == nil && a.st.Permission() == nil
}

// Prompt sends a mailbox notice as a prompt (origin mail).
func (a *acpSession) Prompt(_ context.Context, text string) error {
	return a.prompt([]acp.ContentBlock{acp.TextBlock(text)}, OriginMail)
}

// Spec returns a copy of the launch spec.
func (a *acpSession) Spec() session.Spec {
	sp := a.spec
	sp.Cmd = slices.Clone(sp.Cmd)
	if sp.Env != nil {
		env := make(map[string]string, len(sp.Env))
		for k, v := range sp.Env {
			env[k] = v
		}
		sp.Env = env
	}
	return sp
}

func (a *acpSession) ExitCode() (int, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.exitCode, a.exited
}

// ---- process lifecycle ----

func (a *acpSession) readStderr() {
	defer close(a.stderrDone)
	ls := a.log.stream("stderr: ")
	buf := make([]byte, 8<<10)
	for {
		n, err := a.stderr.Read(buf)
		if n > 0 {
			ls.write(buf[:n])
			a.mu.Lock()
			a.errTail = append(a.errTail, buf[:n]...)
			if over := len(a.errTail) - acpStderrTail; over > 0 {
				a.errTail = a.errTail[over:]
			}
			a.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// wait reaps the process and marks the session exited.
func (a *acpSession) wait() {
	ps, err := a.proc.Wait()
	code := acpExitCode(ps, err)
	if a.detaching.Load() {
		return // handed over: the next daemon owns the process now
	}
	select {
	case <-a.conn.Done():
	case <-time.After(acpExitDrain):
	}
	_ = a.conn.Close()
	select {
	case <-a.stderrDone:
	case <-time.After(acpExitDrain):
	}
	_ = a.stderr.Close()
	a.markExited(code)
}

func (a *acpSession) markExited(code int) {
	a.mu.Lock()
	if a.exited {
		a.mu.Unlock()
		return
	}
	a.exited, a.exitCode = true, code
	if a.prompting {
		a.prompting = false
		a.st.EndTurn("")
	}
	a.st.ClearPermission()
	if code != 0 || a.phase != acpReady {
		msg := fmt.Sprintf("Agent exited (code %d)", code)
		if t := lastLine(string(a.errTail)); t != "" {
			msg += ": " + t
		}
		a.st.AddSystem(msg)
	}
	a.signalLocked()
	a.mu.Unlock()
	a.log.close()
	close(a.done)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(screen.Sanitize(lines[len(lines)-1], 300))
}

func acpExitCode(ps *os.ProcessState, _ error) int {
	if ps == nil {
		return -1
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

// Terminate stops the agent. SIGTERM (or 0) is the graceful stop: cancel the
// turn, close stdin, SIGTERM the process group, SIGKILL after acpKillGrace.
// Other signals go to the process group as they are.
func (a *acpSession) Terminate(sig syscall.Signal) error {
	select {
	case <-a.done:
		return session.ErrExited
	default:
	}
	if sig != 0 && sig != syscall.SIGTERM {
		return syscall.Kill(-a.pid, sig)
	}
	a.cancel()
	_ = a.stdin.Close()
	_ = syscall.Kill(-a.pid, syscall.SIGTERM)
	go func() {
		select {
		case <-a.done:
		case <-time.After(acpKillGrace):
			_ = syscall.Kill(-a.pid, syscall.SIGKILL)
		}
	}()
	return nil
}

// Close stops the agent (daemon shutdown) and waits for it to exit.
func (a *acpSession) Close() error {
	_ = a.Terminate(syscall.SIGTERM)
	select {
	case <-a.done:
	case <-time.After(acpKillGrace + 2*time.Second):
	}
	return nil
}

// ---- log of the JSON-RPC stream ----

// acpLog is logs/<session>.log of an ACP session: the JSON-RPC lines ("> "
// sent, "< " received) and the agent's stderr, capped like PTY logs (one
// rotation to .log.1).
type acpLog struct {
	mu   sync.Mutex
	path string
	max  int64
	f    *os.File
	size int64
}

func openACPLog(path string, max int64) *acpLog {
	l := &acpLog{path: path, max: max}
	if path == "" {
		return l
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		l.f = f
		if fi, err := f.Stat(); err == nil {
			l.size = fi.Size()
		}
	}
	return l
}

func (l *acpLog) writeLine(prefix string, line []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return
	}
	n := int64(len(prefix) + len(line) + 1)
	if l.max > 0 && l.size > 0 && l.size+n > l.max {
		_ = l.f.Close()
		l.f = nil
		_ = os.Rename(l.path, l.path+".1")
		f, err := os.OpenFile(l.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		l.f, l.size = f, 0
	}
	b := make([]byte, 0, n)
	b = append(append(append(b, prefix...), line...), '\n')
	m, _ := l.f.Write(b)
	l.size += int64(m)
}

func (l *acpLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		_ = l.f.Close()
		l.f = nil
	}
}

func (l *acpLog) stream(prefix string) *acpLogStream { return &acpLogStream{l: l, prefix: prefix} }

// acpLogStream cuts one direction of the stream into lines.
type acpLogStream struct {
	l      *acpLog
	prefix string
	mu     sync.Mutex
	buf    []byte
}

func (s *acpLogStream) write(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, p...)
	for {
		i := bytes.IndexByte(s.buf, '\n')
		if i < 0 {
			break
		}
		s.l.writeLine(s.prefix, s.buf[:i])
		s.buf = s.buf[i+1:]
	}
	if len(s.buf) > 64<<10 { // a huge line: log its head only
		s.l.writeLine(s.prefix, append(s.buf[:4<<10:4<<10], []byte(" …")...))
		s.buf = nil
	}
}

// acpReader is the agent's stdout as read by the Conn, copied to the log.
type acpReader struct {
	f     *os.File
	ls    *acpLogStream
	touch func()
}

func (r *acpReader) Read(p []byte) (int, error) {
	n, err := r.f.Read(p)
	if n > 0 {
		r.ls.write(p[:n])
		r.touch()
	}
	return n, err
}

func (r *acpReader) Close() error { return r.f.Close() }

// acpWriter is the agent's stdin, copied to the log.
type acpWriter struct {
	f  *os.File
	ls *acpLogStream
}

func (w *acpWriter) Write(p []byte) (int, error) {
	n, err := w.f.Write(p)
	if n > 0 {
		w.ls.write(p[:n])
	}
	return n, err
}

func (w *acpWriter) Close() error { return w.f.Close() }

var (
	_ io.ReadCloser  = (*acpReader)(nil)
	_ io.WriteCloser = (*acpWriter)(nil)
)

// mergeEnv is base with extra on top (extra wins; no duplicates: the child
// is started with os.StartProcess, which does not dedupe).
func mergeEnv(base []string, extra map[string]string) []string {
	out := make([]string, 0, len(base)+len(extra))
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if _, over := extra[k]; over {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(extra))
	for k := range extra {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, k+"="+extra[k])
	}
	return out
}
