package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// peer is the agent side of a test connection.
type peer struct {
	t  *testing.T
	in *bufio.Reader // what the Conn wrote
	w  *os.File      // what the Conn reads
}

func (p *peer) read() wireMsg {
	p.t.Helper()
	line, err := p.in.ReadBytes('\n')
	if err != nil {
		p.t.Fatalf("peer read: %v", err)
	}
	var m wireMsg
	if err := json.Unmarshal(line, &m); err != nil {
		p.t.Fatalf("peer decode %q: %v", line, err)
	}
	return m
}

func (p *peer) write(s string) {
	p.t.Helper()
	if _, err := p.w.WriteString(s); err != nil {
		p.t.Fatalf("peer write: %v", err)
	}
}

// pipes returns the Conn's ends (read: agent stdout, write: agent stdin) and
// the peer.
func pipes(t *testing.T) (r, w *os.File, p *peer) {
	t.Helper()
	cr, aw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	ar, cw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cr.Close(); aw.Close(); ar.Close(); cw.Close() })
	return cr, cw, &peer{t: t, in: bufio.NewReader(ar), w: aw}
}

type recorder struct {
	mu      sync.Mutex
	notes   []string
	orphans []string
}

func (r *recorder) note(method string, params json.RawMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.notes = append(r.notes, method+" "+string(params))
}

func (r *recorder) orphan(id int64, method string, result json.RawMessage, err *Error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := method + " " + string(result)
	if err != nil {
		s = method + " error " + err.Message
	}
	r.orphans = append(r.orphans, s)
	_ = id
}

func (r *recorder) get() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.notes...), append([]string(nil), r.orphans...)
}

func waitFor(t *testing.T, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timeout: " + msg)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestConnCallsNotificationsAndFraming(t *testing.T) {
	r, w, p := pipes(t)
	var rec recorder
	c := NewConn(r, w, Options{OnNotification: rec.note})
	defer c.Close()

	type out struct {
		res InitializeResult
		err error
	}
	done1, done2 := make(chan out, 1), make(chan error, 1)
	go func() {
		res, err := c.Initialize(context.Background(), &Implementation{Name: "agentd", Version: "1"})
		done1 <- out{res, err}
	}()
	m1 := p.read()
	if m1.Method != MethodInitialize || string(m1.ID) != "1" || m1.JSONRPC != "2.0" {
		t.Fatalf("first request: %+v", m1)
	}
	if !strings.Contains(string(m1.Params), `"clientCapabilities":{"fs":{"readTextFile":false,"writeTextFile":false},"terminal":false}`) ||
		!strings.Contains(string(m1.Params), `"protocolVersion":1`) {
		t.Errorf("initialize params: %s", m1.Params)
	}
	go func() {
		_, err := c.NewSession(context.Background(), "/tmp", []McpServer{{Name: "agentd", Command: "/bin/agentd"}})
		done2 <- err
	}()
	m2 := p.read()
	if m2.Method != MethodSessionNew || string(m2.ID) != "2" ||
		!strings.Contains(string(m2.Params), `"args":[],"env":[]`) {
		t.Fatalf("second request: %+v %s", m2, m2.Params)
	}
	// Answers out of order, a notification in between, a line split over
	// writes.
	p.write(`{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"Authentication required"}}` + "\n")
	p.write(`{"jsonrpc":"2.0","method":"session/update","params":{"a":`)
	time.Sleep(10 * time.Millisecond)
	p.write("1}}\n\n")
	p.write(`{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"promptCapabilities":{"image":true},"sessionCapabilities":{"resume":{},"list":null}},"agentInfo":{"name":"fake","version":"0.1"},"authMethods":[{"id":"login","name":"Log in"}]}}` + "\n")

	var e *Error
	if err := <-done2; !errors.As(err, &e) || e.Code != -32000 {
		t.Fatalf("error answer: %v", err)
	}
	o := <-done1
	if o.err != nil {
		t.Fatal(o.err)
	}
	caps := o.res.AgentCapabilities
	if !caps.LoadSession || !caps.PromptCapabilities.Image || !caps.SessionCapabilities.CanResume() || caps.SessionCapabilities.CanList() ||
		o.res.AgentInfo.Name != "fake" || len(o.res.AuthMethods) != 1 {
		t.Errorf("initialize result: %+v", o.res)
	}
	waitFor(t, func() bool { n, _ := rec.get(); return len(n) == 1 }, "notification")
	if n, _ := rec.get(); n[0] != `session/update {"a":1}` {
		t.Errorf("notification: %q", n)
	}

	if err := c.Cancel("s1"); err != nil {
		t.Fatal(err)
	}
	if m := p.read(); m.Method != MethodSessionCancel || len(m.ID) != 0 || string(m.Params) != `{"sessionId":"s1"}` {
		t.Errorf("cancel: %+v", m)
	}
}

func TestConnAgentRequests(t *testing.T) {
	r, w, p := pipes(t)
	reqs := make(chan Request, 4)
	c := NewConn(r, w, Options{OnRequest: func(req Request) error {
		switch req.Method {
		case MethodRequestPermission:
			reqs <- req // answered later
			return nil
		case "fs/read_text_file":
			return errors.New("no fs")
		}
		return ErrMethodNotFound
	}})
	defer c.Close()

	p.write(`{"jsonrpc":"2.0","id":"x1","method":"terminal/create","params":{}}` + "\n")
	if m := p.read(); string(m.ID) != `"x1"` || m.Error == nil || m.Error.Code != CodeMethodNotFound {
		t.Fatalf("unknown request: %+v", m)
	}
	p.write(`{"jsonrpc":"2.0","id":7,"method":"fs/read_text_file","params":{}}` + "\n")
	if m := p.read(); string(m.ID) != "7" || m.Error == nil || m.Error.Code != CodeInternalError || m.Error.Message != "no fs" {
		t.Fatalf("failing handler: %+v", m)
	}
	p.write(`{"jsonrpc":"2.0","id":0,"method":"session/request_permission","params":{"sessionId":"s","toolCall":{"toolCallId":"t"},"options":[]}}` + "\n")
	req := <-reqs
	if err := c.RespondPermission(req.ID, Selected("allow")); err != nil {
		t.Fatal(err)
	}
	if m := p.read(); string(m.ID) != "0" || string(m.Result) != `{"outcome":{"outcome":"selected","optionId":"allow"}}` {
		t.Fatalf("permission answer: %+v %s", m, m.Result)
	}

	// Without a handler every request is -32601.
	r2, w2, p2 := pipes(t)
	c2 := NewConn(r2, w2, Options{})
	defer c2.Close()
	p2.write(`{"jsonrpc":"2.0","id":3,"method":"session/request_permission","params":{}}` + "\n")
	if m := p2.read(); m.Error == nil || m.Error.Code != CodeMethodNotFound {
		t.Fatalf("no handler: %+v", m)
	}
	_ = Cancelled()
}

func TestConnOversizeLine(t *testing.T) {
	r, w, p := pipes(t)
	var rec recorder
	c := NewConn(r, w, Options{OnNotification: rec.note, MaxLine: 64})
	defer c.Close()
	p.write(`{"jsonrpc":"2.0","method":"big","params":"` + strings.Repeat("x", 200))
	time.Sleep(10 * time.Millisecond)
	p.write(strings.Repeat("y", 100) + "\"}\n")
	p.write(`{"jsonrpc":"2.0","method":"small"}` + "\n")
	p.write(`{"jsonrpc":"2.0","method":"big2","params":"` + strings.Repeat("z", 100) + "\"}\n")
	p.write(`{"jsonrpc":"2.0","method":"after"}` + "\n")
	waitFor(t, func() bool { n, _ := rec.get(); return len(n) == 2 }, "notifications after the long lines")
	if n, _ := rec.get(); n[0] != "small " || n[1] != "after " {
		t.Errorf("got %q", n)
	}
	select {
	case <-c.Done():
		t.Fatal("connection closed by a long line")
	default:
	}
}

func TestConnClosedAndAbandoned(t *testing.T) {
	r, w, p := pipes(t)
	var rec recorder
	c := NewConn(r, w, Options{OnOrphanResponse: rec.orphan})

	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { _, err := c.Prompt(ctx, "s", []ContentBlock{TextBlock("hi")}); errc <- err }()
	m := p.read()
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("abandoned call: %v", err)
	}
	p.write(`{"jsonrpc":"2.0","id":` + string(m.ID) + `,"result":{"stopReason":"end_turn"}}` + "\n")
	waitFor(t, func() bool { _, o := rec.get(); return len(o) == 1 }, "orphan answer")
	if _, o := rec.get(); o[0] != `session/prompt {"stopReason":"end_turn"}` {
		t.Errorf("orphan: %q", o)
	}

	go func() { errc <- c.SetMode(context.Background(), "s", "plan") }()
	p.read()
	p.w.Close() // agent exits
	if err := <-errc; !errors.Is(err, ErrClosed) {
		t.Fatalf("call on a closed connection: %v", err)
	}
	<-c.Done()
	if err := c.Call(context.Background(), "x", nil, nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("call after close: %v", err)
	}
	if c.Detached() {
		t.Error("EOF reported as detached")
	}
}

// TestConnExportImport: a call sent before a handoff is answered after it;
// the answer reaches OnOrphanResponse of the new Conn, and a line cut by the
// handoff is completed.
func TestConnExportImport(t *testing.T) {
	r, w, p := pipes(t)
	c := NewConn(r, w, Options{})
	errc := make(chan error, 1)
	go func() {
		_, err := c.Prompt(context.Background(), "s", []ContentBlock{TextBlock("long task")})
		errc <- err
	}()
	m := p.read()
	if string(m.ID) != "1" {
		t.Fatalf("id %s", m.ID)
	}
	if _, err := c.Export(); err == nil {
		t.Fatal("export while reading")
	}
	p.write(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","upd`)
	time.Sleep(20 * time.Millisecond)
	if err := r.SetReadDeadline(time.Now()); err != nil {
		t.Fatal(err)
	}
	<-c.Done()
	if err := <-errc; !errors.Is(err, ErrDetached) || !c.Detached() {
		t.Fatalf("detached call: %v", err)
	}
	st, err := c.Export()
	if err != nil {
		t.Fatal(err)
	}
	// Through JSON, as the handoff file carries it.
	b, _ := json.Marshal(st)
	var st2 ConnState
	if err := json.Unmarshal(b, &st2); err != nil {
		t.Fatal(err)
	}
	if st2.NextID != 2 || len(st2.Pending) != 1 || st2.Pending[0] != (PendingCall{ID: 1, Method: MethodSessionPrompt}) ||
		string(st2.Partial) != `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","upd` {
		t.Fatalf("state: %+v (%s)", st2, st2.Partial)
	}

	if err := r.SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	var rec recorder
	c2 := NewConnFromState(r, w, st2, Options{OnNotification: rec.note, OnOrphanResponse: rec.orphan})
	defer c2.Close()
	p.write(`ate":{"sessionUpdate":"plan","entries":[]}}}` + "\n")
	p.write(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}` + "\n")
	waitFor(t, func() bool { n, o := rec.get(); return len(n) == 1 && len(o) == 1 }, "after handoff")
	n, o := rec.get()
	if n[0] != `session/update {"sessionId":"s","update":{"sessionUpdate":"plan","entries":[]}}` || o[0] != `session/prompt {"stopReason":"end_turn"}` {
		t.Fatalf("notes %q orphans %q", n, o)
	}
	go func() { errc <- c2.SetMode(context.Background(), "s", "x") }()
	if m := p.read(); string(m.ID) != "2" {
		t.Fatalf("id after import: %s", m.ID)
	}
	p.write(`{"jsonrpc":"2.0","id":2,"result":null}` + "\n")
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}
