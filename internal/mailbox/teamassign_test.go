package mailbox

import (
	"context"
	"errors"
	"testing"
)

func TestReassignAndTeamMessagesFor(t *testing.T) {
	ctx := context.Background()
	s, _ := openTest(t)
	m, _, err := s.InsertTeamMessage(ctx, TeamInbound{To: "human:ana", Origin: "team:acme/beto/claude@db", GID: "h1-1", Body: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(ctx, Message{Sender: "x", Recipient: "human:ana", Body: "plain"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.TeamMessagesFor(ctx, "human:ana", 50)
	if err != nil || len(got) != 1 || got[0].ID != m.ID {
		t.Fatalf("team messages %v %v", got, err)
	}
	if _, err := s.Reassign(ctx, m.ID, "human:bob", "s1"); !errors.Is(err, ErrNotAssignable) {
		t.Fatalf("wrong owner: %v", err)
	}
	if _, err := s.Reassign(ctx, 999, "human:ana", "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
	r, err := s.Reassign(ctx, m.ID, "human:ana", "s1")
	if err != nil || r.Recipient != "s1" || r.State != StateQueued || r.Origin == "" || r.GID != "h1-1" {
		t.Fatalf("reassign %+v %v", r, err)
	}
	if got, _ := s.TeamMessagesFor(ctx, "human:ana", 50); len(got) != 0 {
		t.Fatalf("still listed: %v", got)
	}
	if q, _ := s.Queued(ctx, "s1"); len(q) != 1 {
		t.Fatalf("not queued for s1: %v", q)
	}
	// A message that was replied (or read) cannot be reassigned.
	if _, err := s.MarkRead(ctx, "s1", m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reassign(ctx, m.ID, "s1", "s2"); !errors.Is(err, ErrNotAssignable) {
		t.Fatalf("read: %v", err)
	}
	// Plain local mail is not assignable.
	plain, _ := s.Inbox(ctx, "human:ana", false)
	if _, err := s.Reassign(ctx, plain[0].ID, "human:ana", "s1"); !errors.Is(err, ErrNotAssignable) {
		t.Fatalf("plain: %v", err)
	}
}
