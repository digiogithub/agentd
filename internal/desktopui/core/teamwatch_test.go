package core_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

func waitTeams(t *testing.T, ch <-chan []backend.HostTeam, what string, cond func([]backend.HostTeam) bool) []backend.HostTeam {
	t.Helper()
	deadline := time.After(10 * time.Second)
	var last []backend.HostTeam
	for {
		select {
		case ts, ok := <-ch:
			if !ok {
				t.Fatalf("%s: channel closed", what)
			}
			last = ts
			if cond(ts) {
				return ts
			}
		case <-deadline:
			t.Fatalf("%s: timed out; last %+v", what, last)
		}
	}
}

func (f *fakeDaemon) teamBoardCalls() []proto.TeamBoardArgs {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]proto.TeamBoardArgs(nil), f.teamBoardArgs...)
}

func TestWatchTeamsBoardsFollowEventsWithDigest(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	fd.mu.Lock()
	fd.teamBoard = proto.TeamBoardResult{Team: "acme", Digest: "t1", Members: []proto.TeamBoardMember{{User: "ana"}},
		Asks: []proto.TeamBoardAsk{}, Leases: []proto.TeamBoardLease{}}
	fd.mu.Unlock()
	opts := sshOpts(dir, fd.sock)
	opts.BoardDebounce = 20 * time.Millisecond
	b := newBackend(t, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Statuses only: no board is asked while nobody watches boards.
	st := b.WatchTeams(ctx, false)
	got := waitTeams(t, st, "status", func(ts []backend.HostTeam) bool { return len(ts) == 1 && ts[0].Status.Team == "acme" })
	if got[0].Board != nil {
		t.Errorf("board fetched without a board watcher: %+v", got[0].Board)
	}
	if n := len(fd.teamBoardCalls()); n != 0 {
		t.Fatalf("%d team_board calls without a board watcher", n)
	}

	// A board watcher: the first fetch carries no digest.
	bctx, bcancel := context.WithCancel(ctx)
	boards := b.WatchTeams(bctx, true)
	waitTeams(t, boards, "first board", func(ts []backend.HostTeam) bool {
		return len(ts) == 1 && ts[0].Board != nil && ts[0].Board.Digest == "t1"
	})
	calls := fd.teamBoardCalls()
	if len(calls) == 0 || calls[0].SinceDigest != "" || calls[0].Team != "acme" {
		t.Fatalf("first call %+v", calls)
	}
	waitFor(t, "subscription", func() bool {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		return len(fd.subs) == 1
	})

	// team.board with an unchanged board: asked with since_digest, the answer
	// is not_modified and the last board stays.
	before := len(fd.teamBoardCalls())
	fd.emit(proto.Event{Seq: 30, Epoch: "E1", Kind: proto.EvTeamBoard, Data: rawJSON(proto.TeamBoardEventData{Team: "acme", Digest: "t1"})})
	waitFor(t, "refresh after team.board", func() bool { return len(fd.teamBoardCalls()) > before })
	last := fd.teamBoardCalls()
	if last[len(last)-1].SinceDigest != "t1" {
		t.Errorf("since_digest %q, want t1", last[len(last)-1].SinceDigest)
	}
	time.Sleep(50 * time.Millisecond)
	cur := waitTeams(t, b.WatchTeams(ctx, false), "kept", func(ts []backend.HostTeam) bool { return len(ts) == 1 })
	if cur[0].Board == nil || cur[0].Board.NotModified || len(cur[0].Board.Members) != 1 || cur[0].Err != "" {
		t.Errorf("board after not_modified: %+v", cur[0])
	}

	// A changed board replaces it (team.outbox also refreshes).
	fd.mu.Lock()
	fd.teamBoard.Digest = "t2"
	fd.teamBoard.Members = []proto.TeamBoardMember{{User: "ana"}, {User: "beto"}}
	fd.mu.Unlock()
	fd.emit(proto.Event{Seq: 31, Epoch: "E1", Kind: proto.EvTeamOutbox, Data: rawJSON(proto.TeamOutboxEventData{ID: 1, Team: "acme", TeamState: "review"})})
	waitTeams(t, boards, "changed board", func(ts []backend.HostTeam) bool {
		return len(ts) == 1 && ts[0].Board != nil && ts[0].Board.Digest == "t2" && len(ts[0].Board.Members) == 2
	})

	// The last board watcher gone: events no longer fetch boards.
	bcancel()
	time.Sleep(100 * time.Millisecond) // context.AfterFunc releases the interest
	n := len(fd.teamBoardCalls())
	fd.emit(proto.Event{Seq: 32, Epoch: "E1", Kind: proto.EvTeamBoard, Data: rawJSON(proto.TeamBoardEventData{Team: "acme", Digest: "t3"})})
	time.Sleep(150 * time.Millisecond)
	if got := len(fd.teamBoardCalls()); got != n {
		t.Errorf("%d board calls after the board watcher left, want %d", got, n)
	}
}

func TestTeamSessionOps(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	b := newBackend(t, sshOpts(dir, fd.sock))
	ctx := context.Background()
	h := backend.LocalHostID
	if r, err := b.TeamRoster(ctx, h, "a@p"); err != nil || len(r.TeamChannels) != 2 {
		t.Fatalf("roster %+v err %v", r, err)
	}
	args := proto.TeamJoinArgs{Name: "a@p", TeamJoinSpec: proto.TeamJoinSpec{Team: "acme", Channels: []string{"general"}, Caps: []string{"post"}, Delivery: "all", Outbound: "review"}}
	if r, err := b.TeamJoin(ctx, h, args); err != nil || r.Team != "acme" {
		t.Fatalf("join %+v err %v", r, err)
	}
	if _, err := b.TeamLeave(ctx, h, "a@p", "acme", []string{"general"}); err != nil {
		t.Fatal(err)
	}
	if o, err := b.TeamOutbox(ctx, h, "acme"); err != nil || len(o.Items) != 1 || o.Items[0].ID != 7 {
		t.Fatalf("outbox %+v err %v", o, err)
	}
	if r, err := b.TeamOutboxReview(ctx, h, 7, proto.TeamReviewApprove); err != nil || r.TeamState != "pending" {
		t.Fatalf("review %+v err %v", r, err)
	}
	fd.mu.Lock()
	ops := strings.Join(fd.teamOps, "\n")
	fd.mu.Unlock()
	for _, want := range []string{
		proto.OpTeamJoin + ` {"name":"a@p","team":"acme","channels":["general"],"caps":["post"],"delivery":"all","outbound":"review"}`,
		proto.OpTeamLeave + ` {"name":"a@p","team":"acme","channels":["general"]}`,
		proto.OpTeamOutboxReview + ` {"id":7,"action":"approve"}`,
	} {
		if !strings.Contains(ops, want) {
			t.Errorf("op %q not sent; got\n%s", want, ops)
		}
	}
}

// TestWatchTeamsPendingFollowsEvents: the pending lists of an admin team are
// in HostTeam.Pending and a team.pending event refreshes them.
func TestWatchTeamsPendingFollowsEvents(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	opts := sshOpts(dir, fd.sock)
	opts.BoardDebounce = 20 * time.Millisecond
	b := newBackend(t, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := b.WatchTeams(ctx, false)
	waitTeams(t, ch, "first pending", func(ts []backend.HostTeam) bool {
		return len(ts) == 1 && ts[0].Pending != nil && len(ts[0].Pending.Members) == 1
	})
	waitFor(t, "subscription", func() bool {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		return len(fd.subs) == 1
	})
	fd.mu.Lock()
	fd.pending = &proto.TeamPendingResult{Members: []proto.TeamPendingMember{{User: "beto", HostKey: "hk"}, {User: "carla", HostKey: "hk2"}}}
	fd.mu.Unlock()
	fd.emit(proto.Event{Seq: 11, Epoch: "E1", Kind: proto.EvTeamPending, Data: rawJSON(proto.TeamPendingEventData{Team: "acme", User: "carla"})})
	waitTeams(t, ch, "pending after event", func(ts []backend.HostTeam) bool {
		return len(ts) == 1 && ts[0].Pending != nil && len(ts[0].Pending.Members) == 2
	})
}
