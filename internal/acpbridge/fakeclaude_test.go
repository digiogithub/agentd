package acpbridge

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The test binary plays three roles, chosen by ACPBRIDGE_TEST_ROLE:
// "claude" = a fake claude CLI speaking documented stream-json, "mcp" = the
// bridge's MCP helper (the real NewMCPServer), else the tests.
func TestMain(m *testing.M) {
	switch os.Getenv("ACPBRIDGE_TEST_ROLE") {
	case "claude":
		os.Exit(fakeClaude())
	case "mcp":
		var sock, session string
		for i, a := range os.Args {
			if i+1 < len(os.Args) {
				switch a {
				case "--sock":
					sock = os.Args[i+1]
				case "--session":
					session = os.Args[i+1]
				}
			}
		}
		if err := RunMCP(context.Background(), sock, session, "test"); err != nil {
			fmt.Fprintln(os.Stderr, "fake mcp:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeClaude: `auth status` exits 1 when FAKECLAUDE_NOAUTH=1. In print mode
// it appends its argv to $FAKECLAUDE_ARGS (one line, args joined by \x1f)
// and answers each stream-json user message according to its text:
//
//	hello     thinking + text as partial deltas, then the full message
//	nostream  a full assistant text message without partials
//	tool      Read tool_use + tool_result, then text
//	toolfail  Bash tool_use + an error tool_result
//	perm      Bash tool_use, asks the permission tool, tool_result per decision
//	todo      TodoWrite tool_use + tool_result
//	sleep     text, then waits for SIGINT: prints an error result and exits 130
//	args      text "session-id=ID" or "resume=ID"
//	maxtok    result stop_reason max_tokens
//	refuse    result stop_reason refusal
//	authfail  assistant error authentication_failed + is_error result
//	image     text "images=N"
func fakeClaude() int {
	args := os.Args[1:]
	if len(args) >= 2 && args[0] == "auth" && args[1] == "status" {
		if os.Getenv("FAKECLAUDE_NOAUTH") == "1" {
			fmt.Println(`{"loggedIn":false,"authMethod":"none"}`)
			return 1
		}
		fmt.Println(`{"loggedIn":true,"authMethod":"claude.ai"}`)
		return 0
	}
	if p := os.Getenv("FAKECLAUDE_ARGS"); p != "" {
		if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintln(f, strings.Join(args, "\x1f"))
			f.Close()
		}
	}
	var sessionID, sessionFlag, mcpConfig, permTool string
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--session-id", "--resume":
			sessionID, sessionFlag = args[i+1], strings.TrimPrefix(args[i], "--")
		case "--mcp-config":
			mcpConfig = args[i+1]
		case "--permission-prompt-tool":
			permTool = args[i+1]
		}
	}
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT)

	f := &fake{out: bufio.NewWriter(os.Stdout), sid: sessionID}
	defer f.closeMCP()
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	inited := false
	n := 0
	for sc.Scan() {
		var in struct {
			Type    string `json:"type"`
			Message struct {
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &in) != nil || in.Type != "user" {
			continue
		}
		if !inited {
			inited = true
			f.emit(map[string]any{"type": "system", "subtype": "init", "session_id": f.sid, "cwd": ".",
				"tools": []string{"Read", "Bash"}, "model": "fake"})
		}
		var text string
		images := 0
		for _, b := range in.Message.Content {
			switch b.Type {
			case "text":
				text += b.Text
			case "image":
				images++
			}
		}
		n++
		mid := fmt.Sprintf("msg_%d", n)
		stop := "end_turn"
		switch strings.TrimSpace(text) {
		case "hello":
			f.ev(map[string]any{"type": "message_start", "message": map[string]any{"id": mid}})
			f.ev(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "thinking"}})
			f.ev(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "thinking_delta", "thinking": "pondering"}})
			f.ev(map[string]any{"type": "content_block_start", "index": 1, "content_block": map[string]any{"type": "text"}})
			f.ev(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "text_delta", "text": "Hi "}})
			f.ev(map[string]any{"type": "content_block_delta", "index": 1, "delta": map[string]any{"type": "text_delta", "text": "there"}})
			f.assistant(mid, map[string]any{"type": "thinking", "thinking": "pondering"}, map[string]any{"type": "text", "text": "Hi there"})
		case "nostream":
			f.assistant(mid, map[string]any{"type": "text", "text": "full text"})
		case "tool":
			f.assistant(mid, map[string]any{"type": "tool_use", "id": "tu_read", "name": "Read", "input": map[string]any{"file_path": "/src/a.go"}})
			f.toolResult("tu_read", "package a", false)
			f.assistant(mid+"b", map[string]any{"type": "text", "text": "read it"})
		case "toolfail":
			f.assistant(mid, map[string]any{"type": "tool_use", "id": "tu_fail", "name": "Bash", "input": map[string]any{"command": "false"}})
			f.toolResult("tu_fail", "exit 1", true)
		case "perm":
			id := fmt.Sprintf("tu_perm_%d", n)
			input := map[string]any{"command": "rm -rf build"}
			f.assistant(mid, map[string]any{"type": "tool_use", "id": id, "name": "Bash", "input": input})
			dec := f.ask(mcpConfig, permTool, map[string]any{"tool_name": "Bash", "input": input, "tool_use_id": id})
			var d struct {
				Behavior string `json:"behavior"`
				Message  string `json:"message"`
			}
			_ = json.Unmarshal([]byte(dec), &d)
			if d.Behavior == "allow" {
				f.toolResult(id, "removed", false)
			} else {
				f.toolResult(id, d.Message, true)
			}
			f.assistant(mid+"b", map[string]any{"type": "text", "text": "decision: " + dec})
		case "todo":
			f.assistant(mid, map[string]any{"type": "tool_use", "id": "tu_todo", "name": "TodoWrite", "input": map[string]any{
				"todos": []any{
					map[string]any{"content": "Write tests", "status": "completed", "activeForm": "Writing tests"},
					map[string]any{"content": "Fix bug", "status": "in_progress", "activeForm": "Fixing bug"},
					map[string]any{"content": "Ship", "status": "pending", "activeForm": "Shipping"},
				}}})
			f.toolResult("tu_todo", "Todos have been modified successfully", false)
		case "sleep":
			f.assistant(mid, map[string]any{"type": "text", "text": "working"})
			<-sigs
			f.emit(map[string]any{"type": "result", "subtype": "error_during_execution", "is_error": true,
				"session_id": f.sid, "errors": []string{"interrupted"}, "stop_reason": nil})
			return 130
		case "args":
			f.assistant(mid, map[string]any{"type": "text", "text": sessionFlag + "=" + sessionID})
		case "maxtok":
			stop = "max_tokens"
		case "refuse":
			stop = "refusal"
		case "authfail":
			f.emit(map[string]any{"type": "assistant", "session_id": f.sid, "parent_tool_use_id": nil,
				"error": "authentication_failed", "message": map[string]any{"id": mid, "role": "assistant",
					"content": []any{map[string]any{"type": "text", "text": "Not logged in · Please run /login"}}}})
			f.emit(map[string]any{"type": "result", "subtype": "success", "is_error": true, "session_id": f.sid,
				"result": "Not logged in · Please run /login", "stop_reason": "stop_sequence"})
			continue
		case "image":
			f.assistant(mid, map[string]any{"type": "text", "text": fmt.Sprintf("images=%d", images)})
		default:
			f.assistant(mid, map[string]any{"type": "text", "text": "echo: " + text})
		}
		f.emit(map[string]any{"type": "result", "subtype": "success", "is_error": false, "session_id": f.sid,
			"result": "", "stop_reason": stop, "num_turns": 1})
	}
	return 0
}

type fake struct {
	mu   sync.Mutex
	out  *bufio.Writer
	sid  string
	sess *mcp.ClientSession
}

func (f *fake) emit(v any) {
	b, _ := json.Marshal(v)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.out.Write(b)
	f.out.WriteByte('\n')
	f.out.Flush()
}

func (f *fake) ev(event map[string]any) {
	f.emit(map[string]any{"type": "stream_event", "session_id": f.sid, "parent_tool_use_id": nil, "event": event})
}

func (f *fake) assistant(id string, blocks ...any) {
	f.emit(map[string]any{"type": "assistant", "session_id": f.sid, "parent_tool_use_id": nil,
		"message": map[string]any{"id": id, "role": "assistant", "content": blocks}})
}

func (f *fake) toolResult(id, text string, isErr bool) {
	f.emit(map[string]any{"type": "user", "session_id": f.sid, "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "tool_use_id": id, "content": text, "is_error": isErr}}}})
}

// ask calls the permission prompt tool through the MCP server the config
// names (started once, like claude does) and returns its text answer.
func (f *fake) ask(config, tool string, args map[string]any) string {
	server, name, ok := strings.Cut(strings.TrimPrefix(tool, "mcp__"), "__")
	if !ok {
		return "bad tool " + tool
	}
	if f.sess == nil {
		var cfg struct {
			McpServers map[string]struct {
				Command string            `json:"command"`
				Args    []string          `json:"args"`
				Env     map[string]string `json:"env"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal([]byte(config), &cfg); err != nil {
			return "bad config"
		}
		srv, ok := cfg.McpServers[server]
		if !ok {
			return "no server " + server
		}
		cmd := exec.Command(srv.Command, srv.Args...)
		env := []string{}
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "ACPBRIDGE_TEST_ROLE=") {
				env = append(env, kv)
			}
		}
		env = append(env, "ACPBRIDGE_TEST_ROLE=mcp")
		for k, v := range srv.Env {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
		cmd.Stderr = os.Stderr
		c := mcp.NewClient(&mcp.Implementation{Name: "fakeclaude", Version: "0"}, nil)
		sess, err := c.Connect(context.Background(), &mcp.CommandTransport{Command: cmd}, nil)
		if err != nil {
			return "connect: " + err.Error()
		}
		f.sess = sess
	}
	res, err := f.sess.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "call: " + err.Error()
	}
	if res.StructuredContent != nil || len(res.Content) != 1 {
		return "invalid result"
	}
	tc, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		return "invalid result"
	}
	return tc.Text
}

func (f *fake) closeMCP() {
	if f.sess != nil {
		_ = f.sess.Close()
	}
}
