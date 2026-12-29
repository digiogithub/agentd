package core

import (
	"context"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// watchState is what agentd-watch has on one host (guarded by hostMon.mu,
// part of boardState). val is replaced, never changed.
type watchState struct {
	val *backend.HostWatch
	// asked: val answers the last change; most board refreshes are about
	// something else and do not ask again.
	asked bool
}

// refreshWatch fetches sources and subscriptions when something asked for
// it. It never fails the board.
func (m *hostMon) refreshWatch(ctx context.Context) {
	m.mu.Lock()
	st := m.board.watch
	m.board.watch.asked = true
	m.mu.Unlock()
	if st.asked || m.b.watchGate(m.id) != nil {
		return
	}
	var src, subs proto.WatchResult
	err := m.b.withClient(ctx, m.id, func(c *client.Client) error {
		var err error
		if src, err = c.Watch(proto.WatchArgs{Action: proto.WatchSources}); err == nil {
			subs, err = c.Watch(proto.WatchArgs{Action: proto.WatchLs})
		}
		return err
	})
	if m.ctx.Err() != nil {
		return
	}
	var val *backend.HostWatch
	switch code := client.ErrorCode(err); {
	case err == nil:
		val = &backend.HostWatch{Linked: true, Sources: src.Sources, Subs: subs.Subs}
	case code == proto.CodeInvalid || code == proto.CodeForbidden: // an older daemon
	case code == proto.CodeNotReady:
		val = &backend.HostWatch{}
	default:
		val = &backend.HostWatch{Linked: true, Err: err.Error()}
		if st.val != nil {
			val.Linked, val.Sources, val.Subs = st.val.Linked, st.val.Sources, st.val.Subs
		}
	}
	m.mu.Lock()
	m.board.watch.val = val
	if val != nil && val.Err != "" {
		m.board.watch.asked = false // try again with the next refresh
	}
	m.mu.Unlock()
}

func (b *Backend) watchGate(hostID string) error {
	if h, relay := b.relayHost(hostID); relay && !h.Allows(backend.CapWatch) {
		return proto.Errorf(proto.CodeForbidden, "this device may not manage the subscriptions of %s", h.Name)
	}
	return nil
}

// WatchRefresh implements backend.Backend.
func (b *Backend) WatchRefresh(hostID string) {
	b.mu.Lock()
	mon := b.mons[hostID]
	b.mu.Unlock()
	if mon != nil {
		mon.mu.Lock()
		mon.board.watch.asked = false
		mon.mu.Unlock()
		kick(mon.boardK)
	}
}

// Watch implements backend.Backend (op watch).
func (b *Backend) Watch(ctx context.Context, hostID string, args proto.WatchArgs) (proto.WatchResult, error) {
	var r proto.WatchResult
	if err := b.watchGate(hostID); err != nil {
		return r, err
	}
	err := b.withClient(ctx, hostID, func(c *client.Client) error {
		var err error
		r, err = c.Watch(args)
		return err
	})
	switch args.Action {
	case proto.WatchStatus, proto.WatchSources, proto.WatchSourceShow, proto.WatchLs, proto.WatchExts, proto.WatchTest:
	default:
		b.WatchRefresh(hostID) // also after an error: what is shown may be old
	}
	return r, err
}
