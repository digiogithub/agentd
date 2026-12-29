// Package watchlink is the symmetric request/response link between the
// agentd daemon and the agentd-watch service: newline-delimited JSON on the
// connection op watch_link upgraded. Either side may call the other.
package watchlink

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

// ErrClosed is returned by Call when the link is down.
var ErrClosed = errors.New("watch link closed")

const (
	maxFrame     = 8 << 20
	writeTimeout = 10 * time.Second
)

type frame struct {
	ID     uint64          `json:"id"`
	Method string          `json:"method,omitempty"` // set = request
	Data   json.RawMessage `json:"data,omitempty"`
	Error  string          `json:"error,omitempty"`
	Code   string          `json:"code,omitempty"`
}

// Handler serves a call of the peer. Each call runs in its own goroutine.
type Handler func(ctx context.Context, method string, data json.RawMessage) (any, error)

// Conn is one end of the link.
type Conn struct {
	c       net.Conn
	r       *bufio.Reader
	h       Handler
	ctx     context.Context
	cancel  context.CancelFunc
	wmu     sync.Mutex
	mu      sync.Mutex
	next    uint64
	waiting map[uint64]chan frame
}

// New wraps c; r holds bytes already buffered from it. Run must be called.
func New(c net.Conn, r *bufio.Reader, h Handler) *Conn {
	ctx, cancel := context.WithCancel(context.Background())
	return &Conn{c: c, r: r, h: h, ctx: ctx, cancel: cancel, waiting: map[uint64]chan frame{}}
}

// Run reads frames until the link ends.
func (l *Conn) Run() error {
	defer l.Close()
	for {
		line, err := readLine(l.r)
		if err != nil {
			return err
		}
		var f frame
		if err := json.Unmarshal(line, &f); err != nil {
			return err
		}
		if f.Method == "" {
			l.mu.Lock()
			ch := l.waiting[f.ID]
			delete(l.waiting, f.ID)
			l.mu.Unlock()
			if ch != nil {
				ch <- f
			}
			continue
		}
		go l.serve(f)
	}
}

func readLine(r *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		b, err := r.ReadSlice('\n')
		if len(out)+len(b) > maxFrame {
			return nil, errors.New("watch link: frame too large")
		}
		out = append(out, b...)
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			if errors.Is(err, io.EOF) && len(out) > 0 {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
	}
}

func (l *Conn) serve(f frame) {
	res := frame{ID: f.ID}
	v, err := l.h(l.ctx, f.Method, f.Data)
	if err == nil {
		res.Data, err = json.Marshal(v)
	}
	if err != nil {
		res.Data, res.Error, res.Code = nil, err.Error(), proto.CodeOf(err)
	}
	_ = l.write(res)
}

func (l *Conn) write(f frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	l.wmu.Lock()
	defer l.wmu.Unlock()
	_ = l.c.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := l.c.Write(append(b, '\n')); err != nil {
		l.Close()
		return err
	}
	return nil
}

// Call calls method on the peer and decodes the answer into out (may be nil).
func (l *Conn) Call(ctx context.Context, method string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	ch := make(chan frame, 1)
	l.mu.Lock()
	l.next++
	id := l.next
	l.waiting[id] = ch
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.waiting, id)
		l.mu.Unlock()
	}()
	if err := l.write(frame{ID: id, Method: method, Data: data}); err != nil {
		return ErrClosed
	}
	select {
	case f := <-ch:
		if f.Error != "" {
			return proto.Errorf(f.Code, "%s", f.Error)
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(f.Data, out)
	case <-l.ctx.Done():
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close ends the link; pending calls return ErrClosed.
func (l *Conn) Close() {
	l.cancel()
	_ = l.c.Close()
}

// Done is closed when the link ended.
func (l *Conn) Done() <-chan struct{} { return l.ctx.Done() }
