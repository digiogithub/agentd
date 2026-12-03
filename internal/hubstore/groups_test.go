package hubstore

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestGroupLedger(t *testing.T) {
	s, p := open(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	s.SetClock(func() time.Time { return now })
	if v, _ := s.SchemaVersion(ctx); v < 6 {
		t.Fatalf("schema %d: group_ledger is v6", v)
	}
	add := func(user string, seq uint64, max int) (uint64, error) {
		return s.AppendLedger(ctx, user, seq, user+"-h"+string(rune('0'+seq)), []byte(`{"user":"`+user+`"}`), max)
	}
	for i, c := range []struct {
		user string
		seq  uint64
	}{{"ana", 1}, {"beto", 1}, {"ana", 2}} {
		l, err := add(c.user, c.seq, 0)
		if err != nil || l != uint64(i+1) {
			t.Fatalf("append %d: lseq %d %v", i, l, err)
		}
	}
	if _, err := add("ana", 2, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate seq: %v", err)
	}
	if _, err := add("cris", 1, 3); !errors.Is(err, ErrInvalid) {
		t.Fatalf("full ledger: %v", err)
	}
	rows, more, err := s.Ledger(ctx, 0, 2)
	if err != nil || len(rows) != 2 || !more || rows[0].LSeq != 1 || rows[1].User != "beto" {
		t.Fatalf("page 1 %+v %v %v", rows, more, err)
	}
	rows, more, _ = s.Ledger(ctx, 2, 2)
	if len(rows) != 1 || more || rows[0].Seq != 2 || string(rows[0].Statement) != `{"user":"ana"}` {
		t.Fatalf("page 2 %+v %v", rows, more)
	}
	heads, err := s.LedgerHeads(ctx)
	if err != nil || len(heads) != 2 || heads["ana"].Seq != 2 || heads["ana"].Hash != "ana-h2" {
		t.Fatalf("heads %+v %v", heads, err)
	}
	if n, _ := s.CountLedgerSince(ctx, "ana", now.Add(-time.Hour)); n != 2 {
		t.Fatalf("rate count %d", n)
	}
	if n, _ := s.CountLedgerSince(ctx, "ana", now.Add(time.Second)); n != 0 {
		t.Fatalf("rate count after %d", n)
	}
	if n, err := s.DeleteLedgerFrom(ctx, "ana", 3); err != nil || n != 1 {
		t.Fatalf("truncate %d %v", n, err)
	}
	if n, err := s.DeleteLedgerUser(ctx, "ana"); err != nil || n != 1 {
		t.Fatalf("purge %d %v", n, err)
	}
	if u, _ := s.LedgerUsers(ctx); len(u) != 1 || u[0] != "beto" {
		t.Fatalf("users %v", u)
	}
	// lseq is never reused, also after a purge and a reopen.
	_ = s.Close()
	s2, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if l, err := s2.AppendLedger(ctx, "ana", 1, "x", []byte(`{}`), 0); err != nil || l != 4 {
		t.Fatalf("lseq after purge %d %v", l, err)
	}
	if h, _ := s2.LedgerHead(ctx); h != 4 {
		t.Fatalf("head %d", h)
	}
	if n, _ := s2.LedgerCount(ctx); n != 2 {
		t.Fatalf("count %d", n)
	}
}

func TestJoinGroupColumn(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.PutJoin(ctx, Join{User: "ana", Session: "a", Channels: []string{"web"}, Caps: []string{"read"}, Group: "web", JoinedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	js, err := s.Joins(ctx)
	if err != nil || len(js) != 1 || js[0].Group != "web" {
		t.Fatalf("joins %+v %v", js, err)
	}
}
