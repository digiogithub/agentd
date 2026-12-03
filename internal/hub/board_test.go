package hub

import (
	"encoding/json"
	"testing"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

func boardOf(t *testing.T, mux *relaywire.Mux, since string) team.BoardResult {
	t.Helper()
	var r team.BoardResult
	if err := call(mux, team.OpBoard, team.BoardArgs{SinceDigest: since}, &r); err != nil {
		t.Fatalf("board: %v", err)
	}
	return r
}

func publishOf(t *testing.T, mux *relaywire.Mux, names ...string) team.PublishResult {
	t.Helper()
	var a team.PublishArgs
	for _, n := range names {
		a.Sessions = append(a.Sessions, team.BoardSession{Name: n, Status: "idle", Turn: 3,
			Tasks:  []proto.Task{{ID: "t1", Title: "write " + n, Status: "in_progress"}},
			Counts: proto.TaskCounts{InProgress: 1}})
	}
	var r team.PublishResult
	if err := call(mux, team.OpPublish, a, &r); err != nil {
		t.Fatalf("publish: %v", err)
	}
	return r
}

func boardNames(r team.BoardResult) map[string]bool {
	out := map[string]bool{}
	for _, m := range r.Members {
		for _, s := range m.Sessions {
			out[m.User+"/"+s.Name] = true
		}
	}
	return out
}

func TestBoardPublishVisibilityDigestRemoval(t *testing.T) {
	f := newChanFixture(t)
	join(t, f.beto, "s1", []string{"backend"}, []string{"post", "board"})
	join(t, f.beto, "s2", []string{"backend"}, []string{"post"}) // no cap board
	join(t, f.ana, "a1", []string{"ops"}, []string{"board"})
	join(t, f.cora, "c1", []string{"backend"}, []string{"board"}) // observer: read + board

	if r := publishOf(t, f.beto, "s1", "s2", "ghost"); r.Accepted != 1 {
		t.Fatalf("beto accepted = %d, want 1 (only s1: joined with cap board)", r.Accepted)
	}
	publishOf(t, f.ana, "a1")
	publishOf(t, f.cora, "c1")

	admin := boardOf(t, f.ana, "")
	if got := boardNames(admin); len(got) != 3 || !got["beto/s1"] || !got["ana/a1"] || !got["cora/c1"] {
		t.Fatalf("admin board = %v", got)
	}
	for _, m := range admin.Members {
		for _, s := range m.Sessions {
			if m.User == "beto" && (s.UpdatedAt == "" || len(s.Channels) != 1 || s.Channels[0] != "backend" || len(s.Tasks) != 1 || s.Counts.InProgress != 1) {
				t.Fatalf("beto row = %+v", s)
			}
		}
	}
	if got := boardNames(boardOf(t, f.beto, "")); got["ana/a1"] || !got["beto/s1"] || !got["cora/c1"] {
		t.Fatalf("member board must hide the ops-only session: %v", got)
	}
	if got := boardNames(boardOf(t, f.cora, "")); got["ana/a1"] || !got["beto/s1"] {
		t.Fatalf("observer board: %v", got)
	}

	d := admin.Digest
	if d == "" || d[0] != 'd' || len(d) != 17 {
		t.Fatalf("digest %q", d)
	}
	if nm := boardOf(t, f.ana, d); !nm.NotModified || len(nm.Members) != 0 || nm.Digest != d {
		t.Fatalf("not_modified = %+v", nm)
	}
	if boardOf(t, f.beto, "").Digest == d {
		t.Fatal("digests of differently scoped viewers must differ")
	}

	// A republish with a change moves the digest.
	publishOf(t, f.beto)
	if nm := boardOf(t, f.ana, d); nm.NotModified || boardNames(nm)["beto/s1"] {
		t.Fatalf("republishing an empty list must clear beto: %+v", nm)
	}
	publishOf(t, f.beto, "s1")

	// Leave drops the row.
	var jr team.JoinResult
	if err := call(f.beto, team.OpLeave, team.LeaveArgs{Session: "s1"}, &jr); err != nil {
		t.Fatal(err)
	}
	if boardNames(boardOf(t, f.ana, ""))["beto/s1"] {
		t.Fatal("left session still on the board")
	}

	// A removed member loses everything.
	publishOf(t, f.cora, "c1")
	f.propose(t, 3, false)
	if got := boardNames(boardOf(t, f.ana, "")); got["cora/c1"] != true || len(got) != 2 {
		// beto is removed; cora and ana stay
		t.Fatalf("after removal: %v", got)
	}
}

func TestBoardChangedEventDebounced(t *testing.T) {
	f := newChanFixture(t)
	join(t, f.beto, "s1", []string{"backend"}, []string{"board"})
	sub := subscribe(t, f.ana, team.SubscribeArgs{})
	publishOf(t, f.beto, "s1")
	publishOf(t, f.beto, "s1") // identical: one event, same digest
	var ev team.Event
	for ev.Kind != team.EventBoardChanged {
		ev = sub.next(t)
	}
	var d team.BoardChangedEvent
	if err := jsonUnmarshal(ev.Data, &d); err != nil || d.Digest != boardOf(t, f.ana, "").Digest {
		t.Fatalf("event %s vs board: %v", ev.Data, err)
	}
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
