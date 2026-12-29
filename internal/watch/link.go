package watch

import (
	"context"
	"encoding/json"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/watchlink"
)

// linkDaemon is the Daemon over the link.
type linkDaemon struct{ c *watchlink.Conn }

func (l linkDaemon) Deliver(ctx context.Context, d proto.WatchDeliver) (r proto.WatchDelivered, err error) {
	err = l.c.Call(ctx, proto.WatchLinkDeliver, d, &r)
	return r, err
}
func (l linkDaemon) Ask(ctx context.Context, a proto.WatchAsk) (r proto.WatchDelivered, err error) {
	err = l.c.Call(ctx, proto.WatchLinkAsk, a, &r)
	return r, err
}
func (l linkDaemon) States(ctx context.Context, ids []int64) (r map[int64]string, err error) {
	err = l.c.Call(ctx, proto.WatchLinkStates, ids, &r)
	return r, err
}
func (l linkDaemon) Sessions(ctx context.Context) (r []proto.WatchSession, err error) {
	err = l.c.Call(ctx, proto.WatchLinkSessions, nil, &r)
	return r, err
}
func (l linkDaemon) Launch(ctx context.Context, name string) (r string, err error) {
	err = l.c.Call(ctx, proto.WatchLinkLaunch, name, &r)
	return r, err
}
func (l linkDaemon) CloseQuestion(ctx context.Context, c proto.WatchClose) error {
	return l.c.Call(ctx, proto.WatchLinkClose, c, nil)
}
func (l linkDaemon) Changed(ctx context.Context) error {
	return l.c.Call(ctx, proto.WatchLinkChanged, nil, nil)
}

// Link keeps the engine connected to the daemon on socket until ctx ends. It
// never starts a daemon.
func (e *Engine) Link(ctx context.Context, socket string) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := e.linkOnce(ctx, socket)
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > 30*time.Second {
			backoff = time.Second
		}
		e.o.Log.Warn("agentd link down", "err", err, "retry", backoff)
		if !sleep(ctx, backoff) {
			return
		}
		backoff = min(2*backoff, 15*time.Second)
	}
}

func (e *Engine) linkOnce(ctx context.Context, socket string) error {
	c, err := client.Dial(socket)
	if err != nil {
		return err
	}
	conn, r, err := c.WatchLink()
	if err != nil {
		_ = c.Close()
		return err
	}
	l := watchlink.New(conn, r, func(ctx context.Context, method string, data json.RawMessage) (any, error) {
		switch method {
		case proto.WatchLinkOp:
			var a proto.WatchLinkOpArgs
			if err := json.Unmarshal(data, &a); err != nil {
				return nil, err
			}
			return e.Op(ctx, a)
		case proto.WatchLinkAnswer:
			var a proto.WatchAnswer
			if err := json.Unmarshal(data, &a); err != nil {
				return nil, err
			}
			return e.Answer(ctx, a)
		}
		return nil, proto.Errorf(proto.CodeInvalid, "unknown method %q", method)
	})
	stop := context.AfterFunc(ctx, l.Close)
	defer stop()
	e.SetDaemon(linkDaemon{l})
	defer e.SetDaemon(nil)
	e.o.Log.Info("agentd link up", "socket", socket)
	return l.Run()
}
