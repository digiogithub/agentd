package hub

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/team"
)

// TestRetentionPurgesMessagesAndClosedAsks: policy.retention (10d here) drives
// the purge of message copies and of closed asks, with an injectable clock.
func TestRetentionPurgesMessagesAndClosedAsks(t *testing.T) {
	f := newAskFixture(t, team.Policy{Retention: "10d"})
	ctx := context.Background()
	join(t, f.beto, "b", []string{"backend"}, []string{team.CapPost})
	if _, err := post(f.ana, "g-m1", "claude@api", "#backend", "hello", ""); err != nil {
		t.Fatal(err)
	}
	if len(pending(t, f.beto)) != 1 {
		t.Fatal("message not queued")
	}
	r := f.ask(t, "g-a1", "claude@api", "@beto")
	var st team.AskStateResult
	if err := call(f.ana, team.OpAskCancel, team.AskCancelArgs{Ask: r.Ask}, &st); err != nil {
		t.Fatal(err)
	}
	open := f.ask(t, "g-a2", "claude@api", "@beto") // stays open: never purged

	f.clock.add(9 * 24 * time.Hour)
	if err := f.h.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.h.PurgeAsks(ctx); err != nil {
		t.Fatal(err)
	}
	if len(pending(t, f.beto)) != 1 {
		t.Fatal("message purged before the retention")
	}
	if _, err := f.h.store.GetAsk(ctx, r.Ask); err != nil {
		t.Fatalf("closed ask purged before the retention: %v", err)
	}

	f.clock.add(2 * 24 * time.Hour)
	if err := f.h.Purge(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.h.PurgeAsks(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(pending(t, f.beto)); n != 0 {
		t.Fatalf("%d messages survive the retention", n)
	}
	if _, err := f.h.store.GetAsk(ctx, r.Ask); !errors.Is(err, hubstore.ErrNotFound) {
		t.Fatalf("closed ask survives the retention: %v", err)
	}
	if _, err := f.h.store.GetAsk(ctx, open.Ask); err != nil {
		t.Fatalf("an open ask was purged: %v", err)
	}
}

// TestRetentionPurgesEndedLeases: the default retention (30 d) applies when
// the policy sets none.
func TestRetentionPurgesEndedLeases(t *testing.T) {
	f := newLeaseFixture(t)
	ctx := context.Background()
	res := f.resources[0].ID
	l := acquire(t, f.ana, "a1", res, "", "")
	release(t, f.ana, l.Lease)
	f.clock.add(29 * 24 * time.Hour)
	if err := f.h.PurgeLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.store.GetLease(ctx, l.Lease); err != nil {
		t.Fatalf("ended lease purged before 30 d: %v", err)
	}
	f.clock.add(2 * 24 * time.Hour)
	if err := f.h.PurgeLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.store.GetLease(ctx, l.Lease); !errors.Is(err, hubstore.ErrNotFound) {
		t.Fatalf("ended lease survives 30 d: %v", err)
	}
}
