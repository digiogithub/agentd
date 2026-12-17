package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"sync"
)

// MaxLine is the default cap of one JSON-RPC line (the daemon's wire line
// limit, proto.MaxLineSize). A longer line is logged and skipped up to its
// newline; the connection goes on.
const MaxLine = 8 << 20

// JSON-RPC error codes.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

// Error is a JSON-RPC error object (an error answer from the agent, or one
// agentd sends back).
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string {
	if len(e.Data) > 0 {
		return fmt.Sprintf("acp error %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("acp error %d: %s", e.Code, e.Message)
}

// ErrMethodNotFound: returned by a request handler, the agent gets -32601.
var ErrMethodNotFound = &Error{Code: CodeMethodNotFound, Message: "Method not found"}

var (
	// ErrClosed: the agent's stdout ended (or Close was called) before the
	// answer arrived.
	ErrClosed = errors.New("acp: connection closed")
	// ErrDetached: reading stopped on a read deadline (handoff); the call is
	// still pending on the agent's side and listed by Export.
	ErrDetached = errors.New("acp: connection detached")
)

// Request is a request from the agent (an id and a method).
type Request struct {
	ID     json.RawMessage
	Method string
	Params json.RawMessage
}

// Options configure a Conn. Handlers run on the read goroutine in the order
// the agent sent the messages, so they must not block and must not wait for a
// Call on the same Conn.
type Options struct {
	// OnNotification gets every notification from the agent (session/update).
	OnNotification func(method string, params json.RawMessage)
	// OnRequest gets every request from the agent. nil error = the handler
	// answers it with Respond, now or later (a permission request waits for
	// the human); an *Error (ErrMethodNotFound included) is sent back as is;
	// any other error becomes -32603. A nil OnRequest answers -32601.
	OnRequest func(req Request) error
	// OnOrphanResponse gets answers to calls nobody waits for any more: those
	// imported by NewConnFromState (sent before a handoff) and those whose
	// Call context ended. result is nil when err is set. Without it they are
	// logged and dropped.
	OnOrphanResponse func(id int64, method string, result json.RawMessage, err *Error)
	// Logger gets protocol problems (never message bodies). nil = discard.
	Logger *slog.Logger
	// MaxLine caps one incoming line (0 = MaxLine).
	MaxLine int
}

type response struct {
	result json.RawMessage
	err    *Error
}

type pending struct {
	method string
	ch     chan response // nil = orphan (imported, or the caller gave up)
}

// PendingCall is an outbound request still waiting for its answer.
type PendingCall struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
}

// ConnState is what a Conn needs to go on in another process (the daemon's
// in-place upgrade): the next request id, the calls without an answer and
// the bytes of an incomplete line read so far.
type ConnState struct {
	NextID     int64         `json:"next_id"`
	Pending    []PendingCall `json:"pending,omitempty"`
	Partial    []byte        `json:"partial,omitempty"`
	Discarding bool          `json:"discarding,omitempty"`
}

// Conn is one JSON-RPC 2.0 connection to an ACP agent: requests and
// notifications go to w (the agent's stdin) as one JSON object per line,
// messages are read from r (its stdout) by a goroutine started by NewConn.
// Call, Notify and Respond are safe for concurrent use.
type Conn struct {
	r   io.Reader
	w   io.Writer
	opt Options
	log *slog.Logger
	max int

	wmu sync.Mutex

	mu         sync.Mutex
	nextID     int64
	pending    map[int64]*pending
	partial    []byte
	discarding bool
	err        error
	detached   bool
	done       chan struct{}
	closeOnce  sync.Once
}

// NewConn starts reading r and returns the connection. Request ids start
// at 1.
func NewConn(r io.Reader, w io.Writer, opt Options) *Conn {
	return NewConnFromState(r, w, ConnState{NextID: 1}, opt)
}

// NewConnFromState rebuilds a connection exported by Export (possibly in
// another process): ids go on from st.NextID, st.Partial is the start of the
// next line, and answers to st.Pending go to OnOrphanResponse.
func NewConnFromState(r io.Reader, w io.Writer, st ConnState, opt Options) *Conn {
	c := &Conn{
		r: r, w: w, opt: opt, log: opt.Logger, max: opt.MaxLine,
		nextID: max(st.NextID, 1), pending: map[int64]*pending{},
		partial: append([]byte(nil), st.Partial...), discarding: st.Discarding,
		done: make(chan struct{}),
	}
	if c.log == nil {
		c.log = slog.New(slog.DiscardHandler)
	}
	if c.max <= 0 {
		c.max = MaxLine
	}
	for _, p := range st.Pending {
		c.pending[p.ID] = &pending{method: p.Method}
	}
	go c.readLoop()
	return c
}

// Done is closed when reading has stopped (agent stdout closed, read error,
// read deadline, Close).
func (c *Conn) Done() <-chan struct{} { return c.done }

// Err is why reading stopped (nil while it goes on): ErrDetached after a read
// deadline, ErrClosed (wrapping nothing) at EOF or Close, else the read error.
func (c *Conn) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Detached reports whether reading stopped on a read deadline (the
// connection can be exported and taken over).
func (c *Conn) Detached() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.detached
}

// Export returns the state to rebuild this connection with
// NewConnFromState. Reading must have stopped (Done closed), normally after a
// read deadline on the agent's stdout.
func (c *Conn) Export() (ConnState, error) {
	select {
	case <-c.done:
	default:
		return ConnState{}, errors.New("acp: export while reading")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	st := ConnState{NextID: c.nextID, Partial: append([]byte(nil), c.partial...), Discarding: c.discarding}
	for id, p := range c.pending {
		st.Pending = append(st.Pending, PendingCall{ID: id, Method: p.method})
	}
	sortPending(st.Pending)
	return st, nil
}

func sortPending(p []PendingCall) {
	for i := 1; i < len(p); i++ {
		for j := i; j > 0 && p[j].ID < p[j-1].ID; j-- {
			p[j], p[j-1] = p[j-1], p[j]
		}
	}
}

// Close closes w and r when they are io.Closers and fails the calls waiting
// for an answer with ErrClosed.
func (c *Conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		if cl, ok := c.w.(io.Closer); ok {
			err = cl.Close()
		}
		if cl, ok := c.r.(io.Closer); ok {
			if e := cl.Close(); err == nil {
				err = e
			}
		}
	})
	return err
}

type wireMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

func (c *Conn) write(m any) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(b)
	return err
}

func marshalParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	if raw, ok := params.(json.RawMessage); ok {
		return raw, nil
	}
	return json.Marshal(params)
}

// Call sends a request and waits for its answer, decoded into result (when
// not nil). An error answer is returned as *Error. When ctx ends first the
// call is abandoned: ctx.Err() is returned and a later answer goes to
// OnOrphanResponse. After a read deadline it returns ErrDetached and the
// call stays pending (Export lists it).
func (c *Conn) Call(ctx context.Context, method string, params, result any) error {
	raw, err := marshalParams(params)
	if err != nil {
		return err
	}
	p := &pending{method: method, ch: make(chan response, 1)}
	c.mu.Lock()
	if c.err != nil {
		err := c.err
		c.mu.Unlock()
		return err
	}
	id := c.nextID
	c.nextID++
	c.pending[id] = p
	c.mu.Unlock()

	if err := c.write(wireMsg{JSONRPC: "2.0", ID: json.RawMessage(strconv.FormatInt(id, 10)), Method: method, Params: raw}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("acp: send %s: %w", method, err)
	}
	select {
	case r := <-p.ch:
		if r.err != nil {
			return r.err
		}
		if result != nil && len(r.result) > 0 {
			if err := json.Unmarshal(r.result, result); err != nil {
				return fmt.Errorf("acp: decode %s result: %w", method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		if q, ok := c.pending[id]; ok {
			q.ch = nil
		}
		c.mu.Unlock()
		// The answer may have raced in.
		select {
		case r := <-p.ch:
			if r.err != nil {
				return r.err
			}
			if result != nil && len(r.result) > 0 {
				_ = json.Unmarshal(r.result, result)
			}
			return nil
		default:
		}
		return ctx.Err()
	case <-c.done:
		select {
		case r := <-p.ch:
			if r.err != nil {
				return r.err
			}
			if result != nil && len(r.result) > 0 {
				_ = json.Unmarshal(r.result, result)
			}
			return nil
		default:
		}
		return c.Err()
	}
}

// Notify sends a notification (no answer).
func (c *Conn) Notify(method string, params any) error {
	raw, err := marshalParams(params)
	if err != nil {
		return err
	}
	return c.write(wireMsg{JSONRPC: "2.0", Method: method, Params: raw})
}

// Respond answers the agent's request id with result, or with rerr when not
// nil.
func (c *Conn) Respond(id json.RawMessage, result any, rerr *Error) error {
	m := wireMsg{JSONRPC: "2.0", ID: id}
	if rerr != nil {
		m.Error = rerr
	} else {
		raw, err := marshalParams(result)
		if err != nil {
			return err
		}
		if raw == nil {
			raw = json.RawMessage("null")
		}
		m.Result = raw
	}
	return c.write(m)
}

func (c *Conn) readLoop() {
	buf := make([]byte, 64<<10)
	for {
		n, err := c.r.Read(buf)
		if n > 0 {
			c.feed(buf[:n])
		}
		if err != nil {
			c.stop(err)
			return
		}
	}
}

// feed splits data into lines (partial kept) and handles each.
func (c *Conn) feed(data []byte) {
	for len(data) > 0 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			if c.discarding {
				return
			}
			c.partial = append(c.partial, data...)
			if len(c.partial) > c.max {
				c.log.Error("acp: line too long, skipped", "max", c.max)
				c.partial, c.discarding = nil, true
			}
			return
		}
		chunk := data[:i]
		data = data[i+1:]
		if c.discarding {
			c.discarding = false
			continue
		}
		var line []byte
		if len(c.partial) > 0 {
			line = append(c.partial, chunk...)
			c.partial = nil
		} else {
			line = chunk
		}
		if len(line) > c.max {
			c.log.Error("acp: line too long, skipped", "max", c.max)
			continue
		}
		c.handleLine(line)
	}
}

func (c *Conn) stop(err error) {
	c.mu.Lock()
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		c.detached = true
		c.err = ErrDetached
	case errors.Is(err, io.EOF), errors.Is(err, os.ErrClosed), errors.Is(err, io.ErrClosedPipe):
		c.err = ErrClosed
		c.pending = map[int64]*pending{}
	default:
		c.err = fmt.Errorf("acp: read: %w", err)
		c.pending = map[int64]*pending{}
	}
	c.mu.Unlock()
	close(c.done)
}

func (c *Conn) handleLine(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var m wireMsg
	if err := json.Unmarshal(line, &m); err != nil {
		c.log.Warn("acp: bad message", "err", err, "bytes", len(line))
		return
	}
	hasID := !isNull(m.ID)
	switch {
	case m.Method != "" && hasID:
		c.handleRequest(Request{ID: m.ID, Method: m.Method, Params: m.Params})
	case m.Method != "":
		if c.opt.OnNotification != nil {
			c.opt.OnNotification(m.Method, m.Params)
		}
	case hasID:
		c.handleResponse(m)
	default:
		c.log.Warn("acp: message without method or id")
	}
}

func (c *Conn) handleRequest(req Request) {
	var err error = ErrMethodNotFound
	if c.opt.OnRequest != nil {
		err = c.opt.OnRequest(req)
	}
	if err == nil {
		return
	}
	var e *Error
	if !errors.As(err, &e) {
		e = &Error{Code: CodeInternalError, Message: err.Error()}
	}
	if werr := c.Respond(req.ID, nil, e); werr != nil {
		c.log.Warn("acp: answer request", "method", req.Method, "err", werr)
	}
}

func (c *Conn) handleResponse(m wireMsg) {
	id, err := strconv.ParseInt(string(bytes.Trim(bytes.TrimSpace(m.ID), `"`)), 10, 64)
	if err != nil {
		c.log.Warn("acp: answer with a foreign id")
		return
	}
	c.mu.Lock()
	p, ok := c.pending[id]
	var ch chan response
	if ok {
		delete(c.pending, id)
		ch = p.ch
	}
	c.mu.Unlock()
	if !ok {
		c.log.Warn("acp: answer to an unknown request", "id", id)
		return
	}
	r := response{result: m.Result, err: m.Error}
	if r.err == nil && r.result == nil {
		r.result = json.RawMessage("null")
	}
	if ch != nil {
		ch <- r // buffered: never blocks
		return
	}
	if c.opt.OnOrphanResponse != nil {
		res := r.result
		if r.err != nil {
			res = nil
		}
		c.opt.OnOrphanResponse(id, p.method, res, r.err)
		return
	}
	c.log.Info("acp: answer nobody waits for", "id", id, "method", p.method)
}
