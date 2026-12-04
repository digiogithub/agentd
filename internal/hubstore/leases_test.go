package hubstore

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestLeasesStore(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hub.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if v, _ := s.SchemaVersion(ctx); v < 7 {
		t.Fatalf("schema %d: leases are v5", v)
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	held := Lease{ID: "l0000000000000001", Resource: "db", User: "ana", Session: "api", HostKey: "k", Mode: "exclusive",
		Purpose: "migrate", Duration: time.Hour, State: "held", Token: 1, Ord: 1, RequestedAt: now, GrantedAt: now,
		ExpiresAt: now.Add(time.Hour)}
	queued := Lease{ID: "l0000000000000002", Resource: "db", User: "beto", Session: "w", Mode: "exclusive",
		Duration: time.Minute, State: "queued", Ord: 2, RequestedAt: now, Group: "g1"}
	if err := s.ApplyLeases(ctx, []Lease{held, queued}, map[string]uint64{"db": 1}); err != nil {
		t.Fatal(err)
	}
	// Tokens only grow.
	if err := s.ApplyLeases(ctx, nil, map[string]uint64{"db": 0, "cache": 4}); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyLeases(ctx, []Lease{{ID: "x"}}, nil); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid lease: %v", err)
	}
	act, err := s.ActiveLeases(ctx)
	if err != nil || len(act) != 2 || act[0].ID != held.ID || act[0].Duration != time.Hour || !act[0].ExpiresAt.Equal(held.ExpiresAt) ||
		act[1].Group != "g1" || !act[1].GrantedAt.IsZero() {
		t.Fatalf("active %+v %v", act, err)
	}
	held.AskedAt, held.AskedBy, held.EscalatedAt, held.Escalation = now, "beto/w", now, "refused"
	if err := s.ApplyLeases(ctx, []Lease{held}, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetLease(ctx, held.ID); err != nil || got.Escalation != "refused" || !got.AskedAt.Equal(now) {
		t.Fatalf("escalation roundtrip %+v %v", got, err)
	}
	held.State, held.EndedAt, held.Answer = "released", now, "release"
	if err := s.ApplyLeases(ctx, []Lease{held}, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := s.GetLease(ctx, held.ID); err != nil || got.State != "released" || got.Answer != "release" {
		t.Fatalf("get %+v %v", got, err)
	}
	if _, err := s.GetLease(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if o, _ := s.MaxLeaseOrd(ctx); o != 2 {
		t.Fatalf("max ord %d", o)
	}
	if n, err := s.PurgeLeases(ctx, now.Add(time.Second)); err != nil || n != 1 {
		t.Fatalf("purge %d %v", n, err)
	}
	_ = s.Close()
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	tok, err := s2.LeaseTokens(ctx)
	if err != nil || tok["db"] != 1 || tok["cache"] != 4 {
		t.Fatalf("tokens after reopen %v %v", tok, err)
	}
	if act, _ := s2.ActiveLeases(ctx); len(act) != 1 || act[0].ID != queued.ID {
		t.Fatalf("active after purge %+v", act)
	}
}
