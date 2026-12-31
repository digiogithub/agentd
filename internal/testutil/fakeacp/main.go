// Command fakeacp is a tiny ACP agent (Agent Client Protocol v1: JSON-RPC
// 2.0, one JSON object per line on stdin/stdout) used by tests. It never
// talks to any model. Build it with testutil.BuildFakeACP.
//
// Environment:
//
//   - FAKEACP_SESSION_ID: the id session/new returns (default "fake-1").
//   - FAKEACP_LOAD=1: advertise loadSession; session/load replays one
//     exchange ("previous prompt" / "previous answer") then answers {}.
//   - FAKEACP_RESUME=1: advertise sessionCapabilities.resume (session/resume
//     answers {} without replay).
//   - FAKEACP_IMAGE=1: advertise promptCapabilities.image.
//   - FAKEACP_MODES=1: session/new returns modes "default" (current) and
//     "plan"; session/set_mode answers {} and sends current_mode_update.
//   - FAKEACP_AUTH=1: advertise an auth method and refuse session/new with
//     error -32000 "Authentication required".
//   - FAKEACP_EXIT=N: print "fakeacp: exit N" on stderr and exit N at start.
//   - FAKEACP_LOG=<file>: append "<method>" (and for session/prompt the
//     prompt text) per message received, one per line.
//   - FAKEACP_SCRIPT=<file>: the steps run for every session/prompt (below);
//     default: "say GOT: {prompt}".
//
// Script (one step per line, "#" comments, {prompt} = the prompt's text,
// image blocks as "[image]"):
//
//	say TEXT            agent_message_chunk (sent in two chunks, one message id)
//	think TEXT          agent_thought_chunk
//	user TEXT           user_message_chunk
//	tool ID TITLE       tool_call pending, kind execute, rawInput {"command": TITLE}
//	running ID          tool_call_update in_progress
//	done ID OUTPUT      tool_call_update completed with a text content block
//	fail ID OUTPUT      tool_call_update failed with a text content block
//	diff ID PATH        tool_call_update completed with a diff of PATH (a→b)
//	permission ID       session/request_permission for tool ID (allow / reject
//	                    once), waits for the answer, then says "permission:
//	                    <optionId>" or ends the turn cancelled on "cancelled"
//	plan S:TEXT|...     plan (S = pending, in_progress, completed)
//	commands A,B        available_commands_update
//	mode ID             current_mode_update
//	sleep DURATION      wait (a session/cancel ends the turn cancelled)
//	unknown             send request "fake/unknown" and say "unknown: <code>"
//	stop REASON         end the turn with that stopReason
//	error CODE MSG      answer session/prompt with a JSON-RPC error
//	exit N              exit at once with code N (no answer)
//	later DURATION TEXT agent_message_chunk TEXT sent DURATION after this
//	                    step, in the background (the turn goes on and may
//	                    end first: output outside a turn)
//
// After the last step the turn ends with end_turn. A session/cancel at any
// step boundary ends it with cancelled.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type msg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type agent struct {
	wmu sync.Mutex
	out *bufio.Writer

	mu        sync.Mutex
	nextID    int
	waiting   map[string]chan msg // our requests to the client, by id
	cancelled chan struct{}       // closed by session/cancel for the turn
	sessionID string
	script    []string
	logf      *os.File
}

func main() {
	if n := os.Getenv("FAKEACP_EXIT"); n != "" {
		code, _ := strconv.Atoi(n)
		fmt.Fprintf(os.Stderr, "fakeacp: exit %d\n", code)
		os.Exit(code)
	}
	a := &agent{out: bufio.NewWriter(os.Stdout), waiting: map[string]chan msg{}, nextID: 1}
	a.sessionID = os.Getenv("FAKEACP_SESSION_ID")
	if a.sessionID == "" {
		a.sessionID = "fake-1"
	}
	a.script = []string{"say GOT: {prompt}"}
	if p := os.Getenv("FAKEACP_SCRIPT"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "fakeacp:", err)
			os.Exit(2)
		}
		a.script = nil
		for _, l := range strings.Split(string(b), "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
				a.script = append(a.script, l)
			}
		}
	}
	if p := os.Getenv("FAKEACP_LOG"); p != "" {
		f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			a.logf = f
		}
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var m msg
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		a.handle(m)
	}
}

func (a *agent) log(s string) {
	if a.logf != nil {
		fmt.Fprintln(a.logf, s)
	}
}

func (a *agent) send(m msg) {
	m.JSONRPC = "2.0"
	b, _ := json.Marshal(m)
	a.wmu.Lock()
	defer a.wmu.Unlock()
	a.out.Write(b)
	a.out.WriteByte('\n')
	a.out.Flush()
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (a *agent) reply(id json.RawMessage, result any) { a.send(msg{ID: id, Result: raw(result)}) }

func (a *agent) fail(id json.RawMessage, code int, text string) {
	a.send(msg{ID: id, Error: &rpcError{Code: code, Message: text}})
}

func (a *agent) update(u map[string]any) {
	a.send(msg{Method: "session/update", Params: raw(map[string]any{"sessionId": a.sessionID, "update": u})})
}

func env(k string) bool { return os.Getenv(k) == "1" }

func modes() map[string]any {
	return map[string]any{
		"currentModeId": "default",
		"availableModes": []map[string]any{
			{"id": "default", "name": "Default", "description": "Ask before edits"},
			{"id": "plan", "name": "Plan"},
		},
	}
}

func (a *agent) handle(m msg) {
	if m.Method == "" { // an answer to one of our requests
		a.mu.Lock()
		ch := a.waiting[string(m.ID)]
		delete(a.waiting, string(m.ID))
		a.mu.Unlock()
		if ch != nil {
			ch <- m
		}
		return
	}
	a.log(m.Method)
	isReq := len(m.ID) > 0 && string(m.ID) != "null"
	switch m.Method {
	case "initialize":
		caps := map[string]any{
			"loadSession":        env("FAKEACP_LOAD"),
			"promptCapabilities": map[string]any{"image": env("FAKEACP_IMAGE"), "audio": false, "embeddedContext": false},
		}
		sc := map[string]any{}
		if env("FAKEACP_RESUME") {
			sc["resume"] = map[string]any{}
		}
		caps["sessionCapabilities"] = sc
		auth := []map[string]any{}
		if env("FAKEACP_AUTH") {
			auth = append(auth, map[string]any{"id": "login", "name": "Log in", "description": "Run fakeacp login"})
		}
		a.reply(m.ID, map[string]any{
			"protocolVersion":   1,
			"agentCapabilities": caps,
			"agentInfo":         map[string]any{"name": "fakeacp", "title": "Fake ACP", "version": "0.1.0"},
			"authMethods":       auth,
		})
	case "session/new":
		if env("FAKEACP_AUTH") {
			a.fail(m.ID, -32000, "Authentication required")
			return
		}
		res := map[string]any{"sessionId": a.sessionID}
		if env("FAKEACP_MODES") {
			res["modes"] = modes()
		}
		a.reply(m.ID, res)
	case "session/load":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		a.sessionID = p.SessionID
		a.update(map[string]any{"sessionUpdate": "user_message_chunk", "content": map[string]any{"type": "text", "text": "previous prompt"}})
		a.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "previous answer"}})
		a.reply(m.ID, map[string]any{})
	case "session/resume":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		a.sessionID = p.SessionID
		a.reply(m.ID, map[string]any{})
	case "session/set_mode":
		var p struct {
			ModeID string `json:"modeId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		a.reply(m.ID, map[string]any{})
		a.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": p.ModeID})
	case "session/cancel":
		a.mu.Lock()
		if a.cancelled != nil {
			select {
			case <-a.cancelled:
			default:
				close(a.cancelled)
			}
		}
		a.mu.Unlock()
	case "session/prompt":
		var p struct {
			Prompt []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"prompt"`
		}
		_ = json.Unmarshal(m.Params, &p)
		var parts []string
		for _, b := range p.Prompt {
			if b.Type == "text" {
				parts = append(parts, b.Text)
			} else {
				parts = append(parts, "["+b.Type+"]")
			}
		}
		text := strings.Join(parts, " ")
		a.log("prompt: " + text)
		c := make(chan struct{})
		a.mu.Lock()
		a.cancelled = c
		a.mu.Unlock()
		go a.turn(m.ID, text, c)
	default:
		if isReq {
			a.fail(m.ID, -32601, "Method not found")
		}
	}
}

// request sends a request to the client and waits for its answer.
func (a *agent) request(method string, params any) msg {
	a.mu.Lock()
	id := fmt.Sprintf("\"fa-%d\"", a.nextID)
	a.nextID++
	ch := make(chan msg, 1)
	a.waiting[id] = ch
	a.mu.Unlock()
	a.send(msg{ID: json.RawMessage(id), Method: method, Params: raw(params)})
	return <-ch
}

func isCancelled(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func (a *agent) turn(id json.RawMessage, prompt string, cancel chan struct{}) {
	end := func(reason string) { a.reply(id, map[string]any{"stopReason": reason}) }
	msgN := 0
	for _, step := range a.script {
		if isCancelled(cancel) {
			end("cancelled")
			return
		}
		step = strings.ReplaceAll(step, "{prompt}", prompt)
		verb, rest, _ := strings.Cut(step, " ")
		switch verb {
		case "say", "think", "user":
			kind := map[string]string{"say": "agent_message_chunk", "think": "agent_thought_chunk", "user": "user_message_chunk"}[verb]
			msgN++
			mid := fmt.Sprintf("m%d-%d", time.Now().UnixNano(), msgN)
			half := len(rest) / 2
			for half > 0 && half < len(rest) && rest[half]&0xC0 == 0x80 {
				half--
			}
			for _, part := range []string{rest[:half], rest[half:]} {
				if part != "" {
					a.update(map[string]any{"sessionUpdate": kind, "messageId": mid, "content": map[string]any{"type": "text", "text": part}})
				}
			}
		case "tool":
			tid, title, _ := strings.Cut(rest, " ")
			a.update(map[string]any{"sessionUpdate": "tool_call", "toolCallId": tid, "title": title, "kind": "execute",
				"status": "pending", "rawInput": map[string]any{"command": title}})
		case "running":
			a.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": rest, "status": "in_progress"})
		case "done", "fail":
			tid, out, _ := strings.Cut(rest, " ")
			status := map[string]string{"done": "completed", "fail": "failed"}[verb]
			a.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": tid, "status": status,
				"content": []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": out}}}})
		case "diff":
			tid, path, _ := strings.Cut(rest, " ")
			a.update(map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": tid, "status": "completed",
				"content": []map[string]any{{"type": "diff", "path": path, "oldText": "a\nb\n", "newText": "a\nc\nd\n"}}})
		case "permission":
			ans := a.request("session/request_permission", map[string]any{
				"sessionId": a.sessionID,
				"toolCall":  map[string]any{"toolCallId": rest},
				"options": []map[string]any{
					{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
					{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
				},
			})
			var res struct {
				Outcome struct {
					Outcome  string `json:"outcome"`
					OptionID string `json:"optionId"`
				} `json:"outcome"`
			}
			_ = json.Unmarshal(ans.Result, &res)
			if ans.Error != nil || res.Outcome.Outcome == "cancelled" {
				end("cancelled")
				return
			}
			a.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "permission: " + res.Outcome.OptionID}})
		case "plan":
			var entries []map[string]any
			for _, e := range strings.Split(rest, "|") {
				st, txt, _ := strings.Cut(e, ":")
				entries = append(entries, map[string]any{"content": txt, "priority": "medium", "status": st})
			}
			a.update(map[string]any{"sessionUpdate": "plan", "entries": entries})
		case "commands":
			var cmds []map[string]any
			for _, n := range strings.Split(rest, ",") {
				cmds = append(cmds, map[string]any{"name": n, "description": "the " + n + " command"})
			}
			a.update(map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": cmds})
		case "mode":
			a.update(map[string]any{"sessionUpdate": "current_mode_update", "currentModeId": rest})
		case "sleep":
			d, _ := time.ParseDuration(rest)
			select {
			case <-time.After(d):
			case <-cancel:
				end("cancelled")
				return
			}
		case "unknown":
			ans := a.request("fake/unknown", map[string]any{})
			code := 0
			if ans.Error != nil {
				code = ans.Error.Code
			}
			a.update(map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": fmt.Sprintf("unknown: %d", code)}})
		case "stop":
			end(rest)
			return
		case "error":
			cs, text, _ := strings.Cut(rest, " ")
			code, _ := strconv.Atoi(cs)
			a.fail(id, code, text)
			return
		case "exit":
			code, _ := strconv.Atoi(rest)
			os.Exit(code)
		case "later":
			ds, text, _ := strings.Cut(rest, " ")
			d, _ := time.ParseDuration(ds)
			msgN++
			mid := fmt.Sprintf("m%d-%d", time.Now().UnixNano(), msgN)
			go func() {
				time.Sleep(d)
				a.update(map[string]any{"sessionUpdate": "agent_message_chunk", "messageId": mid, "content": map[string]any{"type": "text", "text": text}})
			}()
		}
	}
	if isCancelled(cancel) {
		end("cancelled")
		return
	}
	end("end_turn")
}
