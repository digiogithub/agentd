package hubstore

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestBoardRows(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if v, _ := s.SchemaVersion(ctx); v < 4 {
		t.Fatalf("schema %d: board_sessions is v4", v)
	}
	mk := func(sess string) BoardRow {
		return BoardRow{User: "ana", Session: sess, Team: "acme", Status: "idle", Attention: true, Turn: 7,
			Tasks: json.RawMessage(`[{"title":"x"}]`), Counts: json.RawMessage(`{"done":1}`), UpdatedAt: time.Now()}
	}
	if err := s.ReplaceBoard(ctx, "ana", []BoardRow{mk("a"), mk("b")}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.BoardRows(ctx)
	if err != nil || len(rows) != 2 || !rows[0].Attention || rows[0].Turn != 7 || string(rows[0].Counts) != `{"done":1}` {
		t.Fatalf("rows %+v %v", rows, err)
	}
	if err := s.ReplaceBoard(ctx, "ana", []BoardRow{mk("c")}); err != nil {
		t.Fatal(err)
	}
	_ = s.DeleteBoardSession(ctx, "ana", "zzz")
	if rows, _ = s.BoardRows(ctx); len(rows) != 1 || rows[0].Session != "c" {
		t.Fatalf("replace: %+v", rows)
	}
	_ = s.DeleteBoardUser(ctx, "ana")
	if rows, _ = s.BoardRows(ctx); len(rows) != 0 {
		t.Fatalf("delete user: %+v", rows)
	}
	if asks, err := s.OpenAsksForBoard(ctx); err != nil || len(asks) != 0 {
		t.Fatalf("asks %v %v", asks, err)
	}
}
