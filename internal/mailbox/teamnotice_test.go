package mailbox

import (
	"context"
	"path/filepath"
	"testing"
)

func TestInsertTeamNotice(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	m, ins, err := s.InsertTeamNotice(ctx, "acme", "a1", "human:ana", "lease/l1/requested", "Lease db", "[agentd team lease db requested] x")
	if err != nil || !ins || m.Kind != KindTeamNotice || m.State != StateQueued || m.Recipient != "a1" {
		t.Fatalf("insert: %+v %v %v", m, ins, err)
	}
	m2, ins, err := s.InsertTeamNotice(ctx, "acme", "a1", "human:ana", "lease/l1/requested", "Lease db", "other")
	if err != nil || ins || m2.ID != m.ID {
		t.Fatalf("dedupe: %+v %v %v", m2, ins, err)
	}
	if _, _, err := s.InsertTeamNotice(ctx, "acme", "a1", "human:ana", "", "", "x"); err == nil {
		t.Fatal("empty gid accepted")
	}
}
