package hubstore

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "hub.db")
	s, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, p
}

func TestOpenModeAndSchema(t *testing.T) {
	s, p := open(t)
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	v, err := s.SchemaVersion(context.Background())
	if err != nil || v != len(migrations) {
		t.Fatalf("schema %d %v", v, err)
	}
	_ = s.Close()
	s2, err := Open(p) // reopen: no migration re-run
	if err != nil {
		t.Fatal(err)
	}
	_ = s2.Close()
}

func TestMeta(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if v, err := s.Meta(ctx, MetaTeam); err != nil || v != "" {
		t.Fatalf("%q %v", v, err)
	}
	_ = s.SetMeta(ctx, MetaTeam, "acme")
	_ = s.SetMeta(ctx, MetaTeam, "acme2")
	if v, _ := s.Meta(ctx, MetaTeam); v != "acme2" {
		t.Fatal(v)
	}
}

func TestRostersAndPending(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.PutPendingMember(ctx, PendingMember{HostKey: "h1", User: "ana", Role: "admin", Bootstrap: true}); err != nil {
		t.Fatal(err)
	}
	_ = s.PutPendingMember(ctx, PendingMember{HostKey: "h2", User: "beto", Role: "member"})
	if err := s.PutPendingDevice(ctx, PendingDevice{KID: "k1", User: "ana", Pub: "p"}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutPendingDevice(ctx, PendingDevice{KID: "k1", User: "beto", Pub: "p"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("kid of another user: %v", err)
	}
	m, err := s.PendingMember(ctx, "h1")
	if err != nil || !m.Bootstrap || m.User != "ana" {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err := s.PendingMember(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := s.AcceptRoster(ctx, Roster{Version: 2, Statement: []byte("{}"), Body: []byte("x")}, "", nil, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("gap: %v", err)
	}
	if err := s.AcceptRoster(ctx, Roster{Version: 1, Statement: []byte("{}"), Body: []byte("b1")}, "g", []string{"h1"}, []string{"k1"}); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.Meta(ctx, MetaGenesis); g != "g" {
		t.Fatal(g)
	}
	pm, pd, _ := s.PendingCounts(ctx)
	if pm != 1 || pd != 0 {
		t.Fatalf("pending %d %d", pm, pd)
	}
	_ = s.AcceptRoster(ctx, Roster{Version: 2, Statement: []byte("{}"), Body: []byte("b2")}, "", nil, nil)
	rs, err := s.Rosters(ctx, 1)
	if err != nil || len(rs) != 1 || string(rs[0].Body) != "b2" {
		t.Fatalf("%+v %v", rs, err)
	}
	if h, _ := s.HeadVersion(ctx); h != 2 {
		t.Fatal(h)
	}
}

func TestInvites(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Now()
	s.SetClock(func() time.Time { return now })
	for i, id := range []string{"a", "b", "c", "d"} {
		inv := Invite{ID: id, CodeSealed: []byte{1}, Role: "member", CreatedAt: now.Add(time.Duration(i) * time.Second), ExpiresAt: now.Add(time.Hour)}
		if err := s.AddInvite(ctx, inv, 3, 5); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Invite(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("oldest not evicted: %v", err)
	}
	if n, _ := s.LiveInvites(ctx, 5); n != 3 {
		t.Fatal(n)
	}
	if _, err := s.UseInvite(ctx, "b", 5); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UseInvite(ctx, "b", 5); !errors.Is(err, ErrConflict) {
		t.Fatalf("second use: %v", err)
	}
	for i := 1; i <= 5; i++ {
		n, err := s.FailInvite(ctx, "c")
		if err != nil || n != i {
			t.Fatal(n, err)
		}
	}
	if _, err := s.UseInvite(ctx, "c", 5); !errors.Is(err, ErrConflict) {
		t.Fatalf("burnt: %v", err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := s.UseInvite(ctx, "d", 5); !errors.Is(err, ErrConflict) {
		t.Fatalf("expired: %v", err)
	}
}
