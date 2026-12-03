package hubstore

import (
	"context"
	"testing"
	"time"
)

func TestMsgQueueDedupePurge(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0)
	s.SetClock(func() time.Time { return now })
	res := func(cs []MsgCopy) []byte { return []byte(`{"n":` + string(rune('0'+len(cs))) + `}`) }
	copies := []MsgCopy{{SrcGID: "k-1", User: "beto", Session: "db", HostKey: "H1", Data: []byte(`{}`)},
		{SrcGID: "k-1", User: "beto", Data: []byte(`{}`)}, {SrcGID: "k-1", User: "cora", Session: "x", Data: []byte(`{}`)}}
	out, r, dup, err := s.Post(ctx, "ana", "k-1", "E", copies, res)
	if err != nil || dup || len(out) != 3 || string(r) != `{"n":3}` || out[0].GID != "hE-1" || out[2].Seq != 3 {
		t.Fatalf("post %+v %s %v %v", out, r, dup, err)
	}
	if _, r2, dup, err := s.Post(ctx, "ana", "k-1", "E", copies, res); err != nil || !dup || string(r2) != string(r) {
		t.Fatalf("dup %s %v %v", r2, dup, err)
	}
	// Routed copies: host H1 sees both beto copies, host H2 only the any-host one.
	if cs, _, _ := s.PendingMsgs(ctx, "beto", "H1", 0, 10); len(cs) != 2 {
		t.Fatalf("H1 %d", len(cs))
	}
	if cs, _, _ := s.PendingMsgs(ctx, "beto", "H2", 0, 10); len(cs) != 1 || cs[0].Session != "" {
		t.Fatalf("H2 %+v", cs)
	}
	if cs, more, _ := s.PendingMsgs(ctx, "beto", "H1", 0, 1); len(cs) != 1 || !more {
		t.Fatal("limit")
	}
	if n, _ := s.AckMsgs(ctx, "cora", []uint64{1, 2}); n != 0 {
		t.Fatal("foreign ack")
	}
	if n, _ := s.AckMsgs(ctx, "beto", []uint64{1, 2}); n != 2 {
		t.Fatal("ack")
	}
	if c, err := s.MsgByGID(ctx, "hE-1"); err != nil || !c.Acked || c.SrcGID != "k-1" {
		t.Fatalf("by gid %+v %v", c, err)
	}
	if err := s.PutJoin(ctx, Join{User: "cora", Session: "x", Channels: []string{"a"}, Caps: []string{"read"}, JoinedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, "cora"); err != nil {
		t.Fatal(err)
	}
	if js, _ := s.Joins(ctx); len(js) != 0 {
		t.Fatalf("joins %+v", js)
	}
	n, err := s.PurgeMsgs(ctx, now.Add(time.Second), now.Add(time.Second))
	if err != nil || n != 2 {
		t.Fatalf("purge %d %v", n, err)
	}
	if _, ok, _ := s.PostLookup(ctx, "ana", "k-1"); ok {
		t.Fatal("dedupe row survived the purge")
	}
}
