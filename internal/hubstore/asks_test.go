package hubstore

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestAsksStore(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	s.SetClock(func() time.Time { return now })
	a := Ask{ID: "a1", FromUser: "ana", FromSession: "claude@api", GID: "g1", Target: "area:db", Question: "q?",
		Options: []string{"yes", "no"}, Created: "2027-01-15T08:00:00Z", Expires: "2027-01-16T08:00:00Z", QHash: "h",
		Reviewers: []string{"beto", "dora"}, State: "pending_owner_pre"}
	if _, dup, err := s.AddAsk(ctx, a); err != nil || dup {
		t.Fatalf("add %v %v", dup, err)
	}
	b := a
	b.ID = "a2"
	if got, dup, err := s.AddAsk(ctx, b); err != nil || !dup || got.ID != "a1" {
		t.Fatalf("gid dedupe %+v %v %v", got, dup, err)
	}
	// Not visible yet: reviewers do not list it.
	if rs, _ := s.Asks(ctx, AskFilter{Reviewer: "beto"}); len(rs) != 0 {
		t.Fatalf("invisible ask listed: %+v", rs)
	}
	up, err := s.UpdateAsk(ctx, "a1", "pending_owner_pre", AskUpdate{State: "pending_reviewer", Visible: true, Pre: `{"x":1}`, PreText: "ok"})
	if err != nil || up.State != "pending_reviewer" || !up.Visible || up.PreText != "ok" || len(up.Options) != 2 {
		t.Fatalf("update %+v %v", up, err)
	}
	if _, err := s.UpdateAsk(ctx, "a1", "pending_owner_pre", AskUpdate{State: "cancelled"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update: %v", err)
	}
	if _, err := s.UpdateAsk(ctx, "nope", "x", AskUpdate{State: "cancelled"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing ask: %v", err)
	}
	if rs, _ := s.Asks(ctx, AskFilter{Reviewer: "dora", States: []string{"pending_reviewer"}}); len(rs) != 1 {
		t.Fatalf("reviewer list %+v", rs)
	}
	if n, _ := s.CountReviewerAsks(ctx, "ana", "dora", now.Add(-time.Hour)); n != 1 {
		t.Fatalf("reviewer count %d", n)
	}
	if n, _ := s.CountAgentAsks(ctx, "ana", "claude@api", now.Add(-time.Hour)); n != 1 {
		t.Fatalf("agent count %d", n)
	}
	open := []string{"pending_owner_pre", "pending_reviewer", "pending_owner"}
	if due, _ := s.DueAsks(ctx, open, "2027-01-16T07:59:59Z"); len(due) != 0 {
		t.Fatalf("due early %+v", due)
	}
	if due, _ := s.DueAsks(ctx, open, "2027-01-16T08:00:00Z"); len(due) != 1 {
		t.Fatalf("due %+v", due)
	}
	if _, err := s.UpdateAsk(ctx, "a1", "pending_reviewer", AskUpdate{State: "expired"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.PurgeAsks(ctx, []string{"expired"}, now); n != 0 {
		t.Fatalf("purged a fresh ask: %d", n)
	}
	if n, _ := s.PurgeAsks(ctx, []string{"expired"}, now.Add(time.Second)); n != 1 {
		t.Fatalf("purge %d", n)
	}
}
