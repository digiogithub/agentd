package core_test

import (
	"context"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestHostWatch(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	fd.setSessions(proto.SessionInfo{Name: "a@p", State: "running", Status: "idle", StartedAt: time.Now()})
	fd.setBoard(proto.BoardResult{Digest: "d1", Sessions: []proto.BoardSession{{Name: "a@p", Status: "idle"}}})
	set := func(fn func(proto.WatchArgs) (proto.WatchResult, error)) {
		fd.mu.Lock()
		fd.watch = fn
		fd.mu.Unlock()
	}
	calls := func() int { fd.mu.Lock(); defer fd.mu.Unlock(); return len(fd.watchOps) }
	opts := sshOpts(dir, fd.sock)
	opts.BoardDebounce = 20 * time.Millisecond
	b := newBackend(t, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	boards := b.WatchBoard(ctx)
	wait := func(what string, ok func(*backend.HostWatch) bool) {
		t.Helper()
		waitBoards(t, boards, what, func(bs []backend.HostBoard) bool {
			hb, found := localBoard(bs)
			return found && hb.Err == "" && ok(hb.Watch)
		})
	}
	// A daemon that does not know the op: nothing to show.
	wait("old daemon", func(w *backend.HostWatch) bool { return w == nil })
	// The service is not running yet, then it links.
	set(func(proto.WatchArgs) (proto.WatchResult, error) {
		return proto.WatchResult{}, proto.Errorf(proto.CodeNotReady, "not running")
	})
	fd.emit(proto.Event{Seq: 11, Epoch: "E1", Kind: proto.EvWatchChanged})
	wait("not running", func(w *backend.HostWatch) bool { return w != nil && !w.Linked })
	set(func(a proto.WatchArgs) (proto.WatchResult, error) {
		if a.Action == proto.WatchLs {
			return proto.WatchResult{Subs: []proto.WatchSubInfo{{ID: "w1"}}}, nil
		}
		return proto.WatchResult{Sources: []proto.WatchSourceInfo{{Name: "agentd", State: "approved"}, {Name: "x", State: "pending"}, {Name: "y", State: "approved", Update: true}}}, nil
	})
	fd.emit(proto.Event{Seq: 12, Epoch: "E1", Kind: proto.EvWatchChanged})
	wait("linked", func(w *backend.HostWatch) bool {
		return w != nil && w.Linked && len(w.Subs) == 1 && len(w.Pending()) == 2
	})
	// Another kind of event refreshes the board but does not ask again.
	n := calls()
	fd.setBoard(proto.BoardResult{Digest: "d2", Sessions: []proto.BoardSession{{Name: "a@p", Status: "working"}}})
	fd.emit(proto.Event{Seq: 13, Epoch: "E1", Kind: "task.changed", Session: "a@p"})
	waitBoards(t, boards, "board d2", func(bs []backend.HostBoard) bool {
		hb, ok := localBoard(bs)
		return ok && hb.Board.Digest == "d2" && hb.Watch != nil
	})
	if calls() != n {
		t.Fatalf("%d more watch calls", calls()-n)
	}
	// An action refreshes the list.
	if _, err := b.Watch(ctx, backend.LocalHostID, proto.WatchArgs{Action: proto.WatchPause, ID: "w1"}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); calls() < n+3; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("not refreshed after an action")
		}
	}
}
