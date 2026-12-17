// Package acpbridge is a prototype ACP agent (Agent Client Protocol v1,
// server side, JSON-RPC over stdio) that drives the user's own `claude` CLI
// only through its documented print-mode interfaces (plan
// docs/plans/agentd/plans/acp-sessions_plan.md, "Decision 2026-12-18" item
// C; story AGED-US-0087). It is opt-in: a profile sets
// acp_cmd = ["agentd", "acp", "bridge", "claude"].
//
// Per ACP session it runs
//
//	claude -p --input-format stream-json --output-format stream-json --verbose
//	       --include-partial-messages --permission-prompt-tool mcp__agentd_bridge__approve
//	       --mcp-config <json> (--session-id ID | --resume ID)
//
// writes each prompt as one stream-json user message and maps the output
// (stream_event deltas, assistant/user messages, result) to session/update
// notifications. Permissions: the MCP config starts `agentd acp bridge-mcp`
// (NewMCPServer), whose approve tool forwards to this process over a unix
// socket; the bridge asks the ACP client with session/request_permission.
// Cancel = SIGINT to claude. The undocumented SDK control protocol
// (control_request, --permission-prompt-tool stdio) is never used.
package acpbridge

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/acp"
)

// AgentName is the agentInfo name the bridge reports.
const AgentName = "agentd-claude-bridge"

// CodeAuthRequired is the ACP error code for "authentication required".
const CodeAuthRequired = -32000

// Options configure an Agent.
type Options struct {
	// Claude is the claude command (default ["claude"]); the print-mode flags
	// are appended.
	Claude []string
	// ExtraArgs go after the bridge's flags (e.g. --model, --permission-mode).
	ExtraArgs []string
	// Helper is the command claude starts as the permission MCP server; the
	// bridge appends --sock S --session ID. Default: this executable with
	// "acp bridge-mcp".
	Helper []string
	// Env is the environment of claude (nil = this process's).
	Env []string
	// SkipAuthCheck skips `claude auth status` before a session starts.
	SkipAuthCheck bool
	// CancelGrace: after SIGINT, how long to wait for the turn to end before
	// the process is killed (default 10 s).
	CancelGrace time.Duration
	// Version is reported in agentInfo.
	Version string
	// Logger gets protocol and process problems (never prompt text). nil =
	// discard.
	Logger *slog.Logger
}

// Agent is one bridge process: an ACP connection on stdio, its sessions and
// the unix socket its MCP helpers call.
type Agent struct {
	opt   Options
	log   *slog.Logger
	conn  *acp.Conn
	ready chan struct{} // closed once conn is set

	sockDir string
	sock    string
	ln      net.Listener

	mu       sync.Mutex
	sessions map[string]*session
}

// Run serves ACP on r (the client's requests) and w until r ends, then stops
// every claude process.
func Run(ctx context.Context, r io.Reader, w io.Writer, opt Options) error {
	a, err := newAgent(opt)
	if err != nil {
		return err
	}
	defer a.close()
	a.conn = acp.NewConn(r, w, acp.Options{
		OnRequest: func(req acp.Request) error {
			<-a.ready
			return a.onRequest(req)
		},
		OnNotification: func(method string, params json.RawMessage) {
			<-a.ready
			a.onNotification(method, params)
		},
		Logger: a.log,
	})
	close(a.ready)
	go a.serveSocket()
	select {
	case <-a.conn.Done():
	case <-ctx.Done():
	}
	return nil
}

func newAgent(opt Options) (*Agent, error) {
	if len(opt.Claude) == 0 {
		opt.Claude = []string{"claude"}
	}
	if len(opt.Helper) == 0 {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("acpbridge: own executable: %w", err)
		}
		opt.Helper = []string{exe, "acp", "bridge-mcp"}
	}
	if opt.CancelGrace <= 0 {
		opt.CancelGrace = 10 * time.Second
	}
	a := &Agent{opt: opt, log: opt.Logger, sessions: map[string]*session{}, ready: make(chan struct{})}
	if a.log == nil {
		a.log = slog.New(slog.DiscardHandler)
	}
	dir, err := os.MkdirTemp(runtimeDir(), "agentd-acpbridge-")
	if err != nil {
		return nil, fmt.Errorf("acpbridge: socket dir: %w", err)
	}
	_ = os.Chmod(dir, 0o700)
	a.sockDir, a.sock = dir, filepath.Join(dir, "perm.sock")
	ln, err := net.Listen("unix", a.sock)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("acpbridge: listen: %w", err)
	}
	_ = os.Chmod(a.sock, 0o600)
	a.ln = ln
	return a, nil
}

// runtimeDir is $XDG_RUNTIME_DIR when it exists, else the temp dir (a unix
// socket path must stay under ~104 bytes).
func runtimeDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		if st, err := os.Stat(d); err == nil && st.IsDir() && len(d) < 60 {
			return d
		}
	}
	return os.TempDir()
}

func (a *Agent) close() {
	_ = a.ln.Close()
	a.mu.Lock()
	ss := make([]*session, 0, len(a.sessions))
	for _, s := range a.sessions {
		ss = append(ss, s)
	}
	a.mu.Unlock()
	for _, s := range ss {
		s.shutdown()
	}
	_ = os.RemoveAll(a.sockDir)
}

func (a *Agent) session(id string) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.sessions[id]
}

// update sends one session/update notification.
func (a *Agent) update(sessionID string, u any) {
	if err := a.conn.Notify(acp.MethodSessionUpdate, map[string]any{"sessionId": sessionID, "update": u}); err != nil {
		a.log.Warn("acpbridge: send update", "err", err)
	}
}

func (a *Agent) respond(id json.RawMessage, result any, err error) {
	var rerr *acp.Error
	if err != nil {
		if !errors.As(err, &rerr) {
			rerr = &acp.Error{Code: acp.CodeInternalError, Message: err.Error()}
		}
	}
	if werr := a.conn.Respond(id, result, rerr); werr != nil {
		a.log.Warn("acpbridge: answer", "err", werr)
	}
}

func authError(detail string) *acp.Error {
	msg := "Authentication required: claude is not logged in on this host. Run `claude auth login` " +
		"(or `claude` and /login) in a terminal, then retry."
	e := &acp.Error{Code: CodeAuthRequired, Message: msg}
	if detail != "" {
		e.Data, _ = json.Marshal(map[string]string{"detail": detail})
	}
	return e
}

func invalidParams(err error) *acp.Error {
	return &acp.Error{Code: acp.CodeInvalidParams, Message: "Invalid params: " + err.Error()}
}

func (a *Agent) onNotification(method string, params json.RawMessage) {
	if method != acp.MethodSessionCancel {
		return
	}
	var p acp.CancelParams
	if json.Unmarshal(params, &p) != nil {
		return
	}
	if s := a.session(p.SessionID); s != nil {
		s.cancel()
	}
}

// onRequest runs on the connection's read goroutine: anything that may
// block (spawning claude, a turn) answers later from its own goroutine.
func (a *Agent) onRequest(req acp.Request) error {
	switch req.Method {
	case acp.MethodInitialize:
		a.respond(req.ID, a.initializeResult(), nil)
	case acp.MethodSessionNew:
		go a.handleNew(req)
	case acp.MethodSessionLoad, acp.MethodSessionResume:
		go a.handleLoad(req)
	case acp.MethodSessionPrompt:
		go a.handlePrompt(req)
	default:
		return acp.ErrMethodNotFound
	}
	return nil
}

func (a *Agent) initializeResult() any {
	return map[string]any{
		"protocolVersion": acp.ProtocolVersion,
		"agentCapabilities": map[string]any{
			"loadSession": true,
			// stream-json user messages take Anthropic content blocks, images
			// included (Agent SDK reference, SDKUserMessage).
			"promptCapabilities":  map[string]any{"image": true, "audio": false, "embeddedContext": true},
			"mcpCapabilities":     map[string]any{"http": true, "sse": true},
			"sessionCapabilities": map[string]any{"resume": map[string]any{}},
		},
		"agentInfo":   map[string]any{"name": AgentName, "title": "Claude Code (agentd bridge)", "version": a.versionString()},
		"authMethods": []any{},
	}
}

func (a *Agent) versionString() string {
	if a.opt.Version == "" {
		return "dev"
	}
	return a.opt.Version
}

// sessionParams is session/new, session/load and session/resume: mcpServers
// are kept raw (stdio, http and sse shapes).
type sessionParams struct {
	SessionID  string            `json:"sessionId"`
	Cwd        string            `json:"cwd"`
	McpServers []json.RawMessage `json:"mcpServers"`
}

func (a *Agent) handleNew(req acp.Request) {
	var p sessionParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		a.respond(req.ID, nil, invalidParams(err))
		return
	}
	s, err := a.openSession(newUUID(), p, false)
	if err != nil {
		a.respond(req.ID, nil, err)
		return
	}
	a.respond(req.ID, map[string]any{"sessionId": s.id}, nil)
}

func (a *Agent) handleLoad(req acp.Request) {
	var p sessionParams
	if err := json.Unmarshal(req.Params, &p); err != nil || p.SessionID == "" {
		if err == nil {
			err = errors.New("sessionId required")
		}
		a.respond(req.ID, nil, invalidParams(err))
		return
	}
	if old := a.session(p.SessionID); old != nil {
		old.shutdown()
	}
	s, err := a.openSession(p.SessionID, p, true)
	if err != nil {
		a.respond(req.ID, nil, err)
		return
	}
	if req.Method == acp.MethodSessionLoad {
		a.replay(s)
	}
	a.respond(req.ID, map[string]any{}, nil)
}

// openSession checks the login, builds the MCP config and starts claude
// (with --resume when resume, else --session-id).
func (a *Agent) openSession(id string, p sessionParams, resume bool) (*session, error) {
	if !filepath.IsAbs(p.Cwd) {
		return nil, invalidParams(errors.New("cwd must be absolute"))
	}
	if err := a.checkAuth(p.Cwd); err != nil {
		return nil, err
	}
	cfg, err := a.mcpConfig(id, p.McpServers)
	if err != nil {
		return nil, invalidParams(err)
	}
	s := &session{a: a, id: id, cwd: p.Cwd, mcpConfig: cfg, started: resume, allow: map[string]bool{}}
	if err := s.ensureProc(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.sessions[id] = s
	a.mu.Unlock()
	return s, nil
}

// checkAuth runs `claude auth status` (documented: exit 0 when logged in,
// 1 when not).
func (a *Agent) checkAuth(cwd string) error {
	if a.opt.SkipAuthCheck {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := append(append([]string(nil), a.opt.Claude[1:]...), "auth", "status")
	cmd := exec.CommandContext(ctx, a.opt.Claude[0], args...)
	cmd.Dir, cmd.Env = cwd, a.opt.Env
	out, err := cmd.Output()
	if err == nil {
		return nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 {
		var st struct {
			AuthMethod string `json:"authMethod"`
		}
		_ = json.Unmarshal(out, &st)
		return authError("claude auth status: not logged in (authMethod " + orDash(st.AuthMethod) + ")")
	}
	if errors.As(err, &ee) {
		// Another failure (an old CLI without the subcommand): go on, a turn
		// reports a real login problem.
		a.log.Warn("acpbridge: claude auth status failed", "code", ee.ExitCode())
		return nil
	}
	return &acp.Error{Code: acp.CodeInternalError, Message: "cannot run claude: " + err.Error()}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// mcpConfig is the --mcp-config JSON: the bridge's permission server plus
// the client's servers (stdio, http, sse). A client server named like the
// bridge's is dropped.
func (a *Agent) mcpConfig(sessionID string, servers []json.RawMessage) (string, error) {
	all := map[string]any{}
	for _, raw := range servers {
		var m struct {
			Type    string            `json:"type"`
			Name    string            `json:"name"`
			Command string            `json:"command"`
			Args    []string          `json:"args"`
			Env     []acp.EnvVariable `json:"env"`
			URL     string            `json:"url"`
			Headers []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"headers"`
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return "", fmt.Errorf("mcpServers: %w", err)
		}
		if m.Name == "" || m.Name == MCPServerName {
			a.log.Warn("acpbridge: MCP server skipped", "name", m.Name)
			continue
		}
		switch m.Type {
		case "http", "sse":
			h := map[string]string{}
			for _, kv := range m.Headers {
				h[kv.Name] = kv.Value
			}
			all[m.Name] = map[string]any{"type": m.Type, "url": m.URL, "headers": h}
		default:
			env := map[string]string{}
			for _, kv := range m.Env {
				env[kv.Name] = kv.Value
			}
			args := m.Args
			if args == nil {
				args = []string{}
			}
			all[m.Name] = map[string]any{"type": "stdio", "command": m.Command, "args": args, "env": env}
		}
	}
	h := a.opt.Helper
	args := append(append([]string(nil), h[1:]...), "--sock", a.sock, "--session", sessionID)
	all[MCPServerName] = map[string]any{"type": "stdio", "command": h[0], "args": args, "env": map[string]string{}}
	b, err := json.Marshal(map[string]any{"mcpServers": all})
	return string(b), err
}

// serveSocket answers the MCP helpers' permission requests.
func (a *Agent) serveSocket() {
	for {
		c, err := a.ln.Accept()
		if err != nil {
			return
		}
		go a.servePermission(c)
	}
}

func (a *Agent) servePermission(c net.Conn) {
	defer c.Close()
	line, err := bufio.NewReaderSize(c, 64<<10).ReadBytes('\n')
	if err != nil {
		return
	}
	var req approveRequest
	var dec Decision
	if err := json.Unmarshal(line, &req); err != nil {
		dec = deny("agentd bridge: bad request")
	} else if s := a.session(req.Session); s == nil {
		dec = deny("agentd bridge: unknown session")
	} else {
		// The helper closing its side (claude interrupted) cancels the ask.
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			var b [1]byte
			_, _ = c.Read(b[:])
			cancel()
		}()
		dec = s.permission(ctx, req)
		cancel()
	}
	b, _ := json.Marshal(dec)
	_, _ = c.Write(append(b, '\n'))
}

// newUUID returns a random (version 4) UUID: claude's --session-id needs a
// valid UUID, and it is the ACP sessionId too.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
