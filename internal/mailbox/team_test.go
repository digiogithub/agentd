package mailbox

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestMigrateV4Database(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v4.db")
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`}
	for i := 0; i < 4; i++ {
		stmts = append(stmts, migrations[i], `INSERT INTO schema_migrations VALUES (`+strconv.Itoa(i+1)+`, 0)`)
	}
	stmts = append(stmts,
		`INSERT INTO messages(sender, recipient, subject, body, state, created_at) VALUES ('a', 'b', 's', 'one', 'read', 1000)`,
		`INSERT INTO messages(sender, recipient, body, reply_to, state, created_at, kind, options, task)
			VALUES ('s@x', 'human:bob', 'ok?', 1, 'queued', 1100, 'question', '["y","n"]', 't1')`,
		`INSERT INTO messages(sender, recipient, body, created_at) VALUES ('a', 'b', 'gone', 1200)`,
		`DELETE FROM messages WHERE id = 3`, // counter (3) above max(id)
	)
	for _, q := range stmts {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	raw.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open v4: %v", err)
	}
	defer s.Close()
	ctx := context.Background()
	if v, err := s.SchemaVersion(ctx); err != nil || v != len(migrations) {
		t.Fatalf("schema version = %d, %v", v, err)
	}
	q, err := s.Get(ctx, 2)
	if err != nil || q.Kind != KindQuestion || len(q.Options) != 2 || q.Task != "t1" ||
		q.Origin != "" || q.GID != "" || q.TeamState != "" {
		t.Fatalf("question after migration: %+v %v", q, err)
	}
	m, err := s.Send(ctx, Message{Sender: "a", Recipient: "b", Body: "new"})
	if err != nil || m.ID != 4 {
		t.Fatalf("counter not preserved: %+v %v", m, err)
	}
	rows, err := s.db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	if rows.Next() {
		t.Fatal("foreign_key_check reports violations")
	}
	// Two plain messages (NULL gid) never collide on the unique index.
	if _, err := s.Send(ctx, Message{Sender: "a", Recipient: "b", Body: "again"}); err != nil {
		t.Fatal(err)
	}
}

const teamAddr = "team:acme/#dev"

func TestTeamOutboxLifecycle(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	t0 := time.Unix(1000, 0)
	s.SetClock(func() time.Time { return t0 })

	if _, err := s.EnqueueTeam(ctx, "codex@web", "human:bob", "acme", "", "x", 0, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-team recipient: %v", err)
	}
	m, err := s.EnqueueTeam(ctx, "codex@web", teamAddr, "acme", "subj", "hello", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if m.State != StateDelivered || m.TeamState != TeamPending || m.Recipient != teamAddr || m.GID != "" || m.DeliveredAt == nil {
		t.Fatalf("enqueued: %+v", m)
	}
	rev, err := s.EnqueueTeam(ctx, "codex@web", teamAddr, "acme", "", "held", int64(m.ID), true)
	if err != nil || rev.TeamState != TeamReview || rev.ReplyTo == nil || *rev.ReplyTo != m.ID {
		t.Fatalf("review: %+v %v", rev, err)
	}
	if _, err := s.EnqueueTeam(ctx, "a", teamAddr, "acme", "", "x", 999, false); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad reply_to: %v", err)
	}

	due, err := s.DueTeam(ctx, "acme", t0, 10)
	if err != nil || len(due) != 1 || due[0].ID != m.ID || due[0].Team != "acme" || due[0].Body != "hello" || due[0].Attempts != 0 {
		t.Fatalf("due: %+v %v", due, err)
	}
	if err := s.SetTeamGID(ctx, m.ID, "k1-"+strconv.FormatInt(m.ID, 10)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetTeamGID(ctx, rev.ID, "k1-"+strconv.FormatInt(m.ID, 10)); !errors.Is(err, ErrInvalid) {
		t.Fatalf("duplicate gid: %v", err)
	}
	if err := s.SetTeamGID(ctx, 999, "zz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("gid on missing: %v", err)
	}

	// Attempt: pushed into the future, not due until then.
	next := t0.Add(2 * time.Second)
	if err := s.MarkTeamAttempt(ctx, m.ID, next, "hub down"); err != nil {
		t.Fatal(err)
	}
	if due, _ := s.DueTeam(ctx, "acme", t0.Add(time.Second), 10); len(due) != 0 {
		t.Fatalf("due too early: %+v", due)
	}
	due, _ = s.DueTeam(ctx, "acme", next, 10)
	if len(due) != 1 || due[0].Attempts != 1 || due[0].LastError != "hub down" || !due[0].NextAt.Equal(next) || due[0].GID == "" {
		t.Fatalf("after attempt: %+v", due)
	}

	if err := s.MarkTeamSent(ctx, m.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, m.ID)
	if got.TeamState != TeamSent {
		t.Fatalf("sent: %+v", got)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM team_outbox WHERE id = ?`, m.ID).Scan(&n)
	if n != 0 {
		t.Fatal("outbox row kept after sent")
	}
	if due, _ := s.DueTeam(ctx, "acme", next.Add(time.Hour), 10); len(due) != 0 {
		t.Fatalf("review message is due: %+v", due)
	}

	// Review: approve -> pending and due now.
	if err := s.ReviewTeam(ctx, rev.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := s.ReviewTeam(ctx, rev.ID, true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("second review: %v", err)
	}
	if due, _ := s.DueTeam(ctx, "acme", t0, 10); len(due) != 1 || due[0].ID != rev.ID {
		t.Fatalf("approved not due: %+v", due)
	}
	if err := s.MarkTeamFailed(ctx, rev.ID, "ttl expired"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, rev.ID)
	if got.TeamState != TeamFailed {
		t.Fatalf("failed: %+v", got)
	}
	var le string
	s.db.QueryRow(`SELECT last_error FROM team_outbox WHERE id = ?`, rev.ID).Scan(&le)
	if le != "ttl expired" {
		t.Fatalf("last_error = %q", le)
	}
	if err := s.MarkTeamSent(ctx, 999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sent on missing: %v", err)
	}

	// Reject path.
	r2, _ := s.EnqueueTeam(ctx, "a", teamAddr, "acme", "", "no", 0, true)
	if err := s.ReviewTeam(ctx, r2.ID, false); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, r2.ID)
	s.db.QueryRow(`SELECT last_error FROM team_outbox WHERE id = ?`, r2.ID).Scan(&le)
	if got.TeamState != TeamFailed || le != "dropped by owner" {
		t.Fatalf("rejected: %+v %q", got, le)
	}
}

func TestInsertTeamInbound(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	origin := "team:acme/ana/codex@web"
	m, ins, err := s.InsertTeamInbound(ctx, "claude@api", origin, "h1-5", "subj", "hi", 0, "")
	if err != nil || !ins {
		t.Fatalf("insert: %+v %v %v", m, ins, err)
	}
	if m.State != StateQueued || m.Sender != origin || m.Origin != origin || m.GID != "h1-5" || m.Recipient != "claude@api" {
		t.Fatalf("inbound: %+v", m)
	}
	d, ins, err := s.InsertTeamInbound(ctx, "claude@api", origin, "h1-5", "subj", "hi", 0, "")
	if err != nil || ins || d.ID != m.ID {
		t.Fatalf("dedupe: %+v %v %v", d, ins, err)
	}
	q, ins, err := s.InsertTeamInbound(ctx, "claude@api", "team:acme/@ana", "h1-6", "", "ok?", m.ID, KindQuestion)
	if err != nil || !ins || q.Kind != KindQuestion || q.ReplyTo == nil || *q.ReplyTo != m.ID || q.ID != m.ID+1 {
		t.Fatalf("question: %+v %v %v", q, ins, err)
	}
	if _, _, err := s.InsertTeamInbound(ctx, "x", origin, "", "", "b", 0, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty gid: %v", err)
	}
	if _, _, err := s.InsertTeamInbound(ctx, "x", origin, "g", "", "b", 77, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad reply_to: %v", err)
	}
	if _, _, err := s.InsertTeamInbound(ctx, "x", origin, "g", "", "b", 0, "weird"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad kind: %v", err)
	}
	// It is delivered like any queued message.
	if qs, _ := s.Queued(ctx, "claude@api"); len(qs) != 2 {
		t.Fatalf("queued = %d", len(qs))
	}
}

func TestPurgeCascadesOutbox(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	m, err := s.EnqueueTeam(ctx, "a", teamAddr, "acme", "", "x", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Purge(ctx, PurgeOptions{}); err != nil {
		t.Fatalf("purge: %v", err)
	}
	var n int
	s.db.QueryRow(`SELECT COUNT(*) FROM team_outbox`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d outbox rows after purge", n)
	}
	if _, err := s.Get(ctx, m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("message kept: %v", err)
	}
}

func TestTeamInboundChannelDeliveredAndLookups(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	out, err := s.EnqueueTeam(ctx, "claude@api", "team:acme/#backend", "acme", "", "hello", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetTeamGID(ctx, out.ID, "kA-1"); err != nil {
		t.Fatal(err)
	}
	if m, err := s.ByGID(ctx, "acme", "kA-1"); err != nil || m.ID != out.ID {
		t.Fatalf("by gid %+v %v", m, err)
	}
	if _, err := s.ByGID(ctx, "acme", "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing gid: %v", err)
	}
	items, err := s.TeamItems(ctx, "acme", TeamReview)
	if err != nil || len(items) != 1 || items[0].ID != out.ID || items[0].Team != "acme" {
		t.Fatalf("review items %+v %v", items, err)
	}
	if items, _ := s.TeamItems(ctx, "other", TeamReview); len(items) != 0 {
		t.Fatal("team filter")
	}
	in, ok, err := s.InsertTeamMessage(ctx, TeamInbound{To: "claude@api", Origin: "team:acme/beto/claude@db", GID: "h1-1",
		Channel: "backend", Body: "re", ReplyTo: out.ID, Delivered: true})
	if err != nil || !ok || in.State != StateDelivered || in.Channel != "backend" || in.DeliveredAt == nil || *in.ReplyTo != out.ID {
		t.Fatalf("inbound %+v %v %v", in, ok, err)
	}
	if err := s.MarkReplied(ctx, in.ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Get(ctx, in.ID); m.State != StateReplied {
		t.Fatalf("state %s", m.State)
	}
	if q, _ := s.Queued(ctx, "claude@api"); len(q) != 0 {
		t.Fatalf("delivered inbound is queued: %+v", q)
	}
}

// TestTeamGIDsAreScoped: two hubs may pick the same id; neither blocks nor
// reaches the other team's message.
func TestTeamGIDsAreScoped(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	ids := map[string]int64{}
	for _, tm := range []string{"acme", "zeta"} {
		m, ok, err := s.InsertTeamInbound(ctx, "a", "team:"+tm+"/beto/x", "h-1", "", "from "+tm, 0, "")
		if err != nil || !ok {
			t.Fatalf("%s: %v %v", tm, ok, err)
		}
		ids[tm] = m.ID
		n, ok, err := s.InsertTeamNotice(ctx, tm, "a", "human:ana", "lease/l1/requested", "", "notice "+tm)
		if err != nil || !ok {
			t.Fatalf("notice %s: %+v %v %v", tm, n, ok, err)
		}
	}
	for tm, id := range ids {
		if m, err := s.ByGID(ctx, tm, "h-1"); err != nil || m.ID != id {
			t.Fatalf("%s: %+v %v", tm, m, err)
		}
	}
	if _, err := s.ByGID(ctx, "other", "h-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign team: %v", err)
	}
}

// TestDueTeamPerTeam: a long queue of one team never hides another's.
func TestDueTeamPerTeamAndFail(t *testing.T) {
	s, _ := openTest(t)
	ctx := context.Background()
	for range 5 {
		if _, err := s.EnqueueTeam(ctx, "a", "team:acme/#x", "acme", "", "b", 0, false); err != nil {
			t.Fatal(err)
		}
	}
	rev, err := s.EnqueueTeam(ctx, "a", "team:acme/#x", "acme", "", "b", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	z, err := s.EnqueueTeam(ctx, "a", "team:zeta/#x", "zeta", "", "b", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	due := func(tm string) []OutboxItem {
		t.Helper()
		it, err := s.DueTeam(ctx, tm, time.Now().Add(time.Hour), 3)
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	if it := due("zeta"); len(it) != 1 || it[0].ID != z.ID {
		t.Fatalf("zeta %+v", it)
	}
	ids, err := s.FailTeam(ctx, "acme", "team unlinked")
	if err != nil || len(ids) != 6 || ids[5] != rev.ID {
		t.Fatalf("fail %v %v", ids, err)
	}
	if len(due("acme")) != 0 || len(due("zeta")) != 1 {
		t.Fatal("wrong team failed")
	}
}

// TestMigrateV6GIDScope: gid_team is derived from each row's team address.
func TestMigrateV6GIDScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v6.db")
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at INTEGER NOT NULL)`}
	for i := 0; i < 6; i++ {
		stmts = append(stmts, migrations[i], `INSERT INTO schema_migrations VALUES (`+strconv.Itoa(i+1)+`, 0)`)
	}
	stmts = append(stmts,
		`INSERT INTO messages(sender, recipient, body, created_at, gid, team_state) VALUES ('a', 'team:acme/#x', 'out', 1, 'k-1', 'sent')`,
		`INSERT INTO messages(sender, recipient, body, created_at, origin, gid) VALUES ('team:zeta/b/s', 'a', 'in', 1, 'team:zeta/b/s', 'h-1')`,
		`INSERT INTO messages(sender, recipient, body, created_at, kind, origin, gid) VALUES ('a', 'team:acme/@b', 'q', 1, 'question', 'team:acme/ana/a', 'ask1')`,
		`INSERT INTO messages(sender, recipient, body, created_at, kind, reply_to, gid) VALUES ('human:x', 'a', 'ans', 1, 'team_answer', 3, 'ask1/confirmed')`,
		`INSERT INTO messages(sender, recipient, body, created_at, kind, gid) VALUES ('human:x', 'a', 'n', 1, 'team_notice', 'lease/1/requested')`)
	for _, q := range stmts {
		if _, err := raw.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	raw.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for i, c := range [][2]string{{"acme", "k-1"}, {"zeta", "h-1"}, {"acme", "ask1"}, {"acme", "ask1/confirmed"}, {"", "lease/1/requested"}} {
		if m, err := s.ByGID(context.Background(), c[0], c[1]); err != nil || m.ID != int64(i+1) {
			t.Errorf("%v: %+v %v", c, m, err)
		}
	}
}
