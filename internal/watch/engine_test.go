package watch

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

// fakeDaemon is a mailbox in memory.
type fakeDaemon struct {
	mu       sync.Mutex
	msgs     []proto.WatchDeliver
	state    map[int64]string
	gids     map[string]int64
	asks     []proto.WatchAsk
	closed   []proto.WatchClose
	launched []string
	changed  int
	sessions []proto.WatchSession
	missing  bool // the recipient is not registered
	loseOnce bool // store the next message but lose the answer
}

func newFake() *fakeDaemon {
	return &fakeDaemon{state: map[int64]string{}, gids: map[string]int64{}}
}

func (f *fakeDaemon) Deliver(_ context.Context, d proto.WatchDeliver) (proto.WatchDelivered, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.missing {
		return proto.WatchDelivered{}, proto.Errorf(proto.CodeNotFound, "no such session")
	}
	if d.ReplaceID != 0 {
		ok := f.state[d.ReplaceID] == "queued"
		if ok {
			f.msgs[d.ReplaceID-1] = d
		}
		return proto.WatchDelivered{ID: d.ReplaceID, State: f.state[d.ReplaceID], Replaced: ok}, nil
	}
	id, ok := f.gids[d.GID]
	if !ok {
		f.msgs = append(f.msgs, d)
		id = int64(len(f.msgs))
		f.gids[d.GID], f.state[id] = id, "queued"
	}
	if f.loseOnce {
		f.loseOnce = false
		return proto.WatchDelivered{}, errors.New("link lost")
	}
	return proto.WatchDelivered{ID: id, State: f.state[id]}, nil
}

func (f *fakeDaemon) Ask(_ context.Context, a proto.WatchAsk) (proto.WatchDelivered, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asks = append(f.asks, a)
	return proto.WatchDelivered{ID: int64(1000 + len(f.asks))}, nil
}

func (f *fakeDaemon) States(_ context.Context, ids []int64) (map[int64]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[int64]string{}
	for _, id := range ids {
		out[id] = f.state[id]
	}
	return out, nil
}

func (f *fakeDaemon) Sessions(context.Context) ([]proto.WatchSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions, nil
}

func (f *fakeDaemon) Launch(_ context.Context, n string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.launched = append(f.launched, n)
	return "", nil
}

func (f *fakeDaemon) CloseQuestion(_ context.Context, c proto.WatchClose) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, c)
	return nil
}

func (f *fakeDaemon) Changed(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changed++
	return nil
}

func (f *fakeDaemon) all() []proto.WatchDeliver {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]proto.WatchDeliver{}, f.msgs...)
}

func (f *fakeDaemon) questions() []proto.WatchAsk {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]proto.WatchAsk{}, f.asks...)
}

func (f *fakeDaemon) set(id int64, st string) {
	f.mu.Lock()
	f.state[id] = st
	f.mu.Unlock()
}

type rig struct {
	t *testing.T
	e *Engine
	d *fakeDaemon
	// now is the fake clock of a rig without Run.
	mu  sync.Mutex
	now time.Time
}

func (r *rig) clock() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now }
func (r *rig) pass(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

// still is an engine stepped by hand with a fake clock (no readers run).
func still(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, d: newFake(), now: time.Now()}
	e, err := New(Options{Dir: t.TempDir(), now: r.clock, StateEvery: time.Nanosecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.st.close() })
	r.e = e
	e.SetDaemon(r.d)
	return r
}

// live is an engine that runs its sources fast.
func live(t *testing.T, dir string) (*rig, func()) {
	t.Helper()
	r := &rig{t: t, d: newFake()}
	e, err := New(Options{Dir: dir, Tick: 20 * time.Millisecond, StateEvery: 20 * time.Millisecond, SessionsEvery: 20 * time.Millisecond, minEvery: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	r.e = e
	e.SetDaemon(r.d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = e.Run(ctx) }()
	var once sync.Once
	stop := func() { once.Do(func() { cancel(); <-done }) }
	t.Cleanup(stop)
	return r, stop
}

func (r *rig) op(caller string, a proto.WatchArgs) (proto.WatchResult, error) {
	return r.e.Op(context.Background(), proto.WatchLinkOpArgs{Caller: caller, Session: !strings.HasPrefix(caller, "human:"), Args: a})
}

func (r *rig) must(caller string, a proto.WatchArgs) proto.WatchResult {
	r.t.Helper()
	res, err := r.op(caller, a)
	if err != nil {
		r.t.Fatalf("%s: %v", a.Action, err)
	}
	return res
}

func (r *rig) step() { r.pass(time.Millisecond); r.e.step(context.Background()) }

func (r *rig) feed(source string, texts ...string) {
	var evs []Event
	for _, x := range texts {
		evs = append(evs, Event{Time: time.Now().Add(-48 * time.Hour), Text: x})
	}
	r.e.onEvents(context.Background(), source, evs)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for: %s", what)
}

const human = "human:ana"

func execDef(dir string, cmd ...string) *proto.WatchSourceDef {
	return &proto.WatchSourceDef{Cmd: cmd, Cwd: dir}
}

func write(t *testing.T, p, s string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), mode); err != nil {
		t.Fatal(err)
	}
}

func TestPollNotifiesOnlyNewMatches(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "app.log")
	write(t, log, "ERROR old\n", 0o600)
	r, _ := live(t, t.TempDir())
	r.must(human, proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "app", Def: execDef(dir, "cat", "app.log")})
	r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: "app", Match: "ERROR", Exclude: "ignore", BatchSec: 1})
	primed := func() bool {
		r.e.mu.Lock()
		defer r.e.mu.Unlock()
		return r.e.sources["app"].Primed
	}
	eventually(t, "baseline", primed)
	write(t, log, "ERROR old\nINFO fine\nERROR ignore me\nERROR new one\n", 0o600)
	eventually(t, "notice", func() bool { return len(r.d.all()) == 1 })
	m := r.d.all()[0]
	if m.To != "a1" || m.Source != "app" || !strings.HasPrefix(m.Subject, "1 new event from app") {
		t.Fatalf("notice = %+v", m)
	}
	if !strings.Contains(m.Body, "ERROR new one") || strings.Contains(m.Body, "old") || strings.Contains(m.Body, "ignore me") ||
		!strings.Contains(m.Body, "UNTRUSTED") {
		t.Fatalf("body = %s", m.Body)
	}
	if strings.Contains(m.Subject, "ERROR") {
		t.Fatal("the subject, typed into the agent, carries external text")
	}
	// A data file that changed did not ask for approval again.
	if q := r.d.questions(); len(q) != 0 {
		t.Fatalf("questions = %+v", q)
	}
}

func TestCursorSurvivesRestart(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	log := filepath.Join(dir, "x")
	write(t, log, "one\n", 0o600)
	r, stop := live(t, state)
	r.must(human, proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "f", Def: execDef(dir, "cat", "x")})
	r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: "f", BatchSec: 1})
	eventually(t, "baseline", func() bool { r.e.mu.Lock(); defer r.e.mu.Unlock(); return r.e.sources["f"].Primed })
	stop()
	write(t, log, "one\ntwo\n", 0o600)
	r2, _ := live(t, state)
	eventually(t, "what happened while it was off", func() bool { return len(r2.d.all()) == 1 })
	if b := r2.d.all()[0].Body; !strings.Contains(b, "two") || strings.Contains(b, "one\n") {
		t.Fatalf("body = %s", b)
	}
}

func TestStreamAndExit(t *testing.T) {
	dir := t.TempDir()
	r, _ := live(t, t.TempDir())
	r.must(human, proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "s", Def: &proto.WatchSourceDef{Stream: true, Cwd: dir,
		Cmd: []string{"sh", "-c", "sleep 0.2; echo boot; echo panic: x; exec sleep 60"}}})
	r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: "s", Match: "panic", BatchSec: 1})
	write(t, filepath.Join(dir, "code"), "0", 0o600)
	r.must(human, proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "e", Def: &proto.WatchSourceDef{Emit: proto.WatchEmitExit, Cwd: dir,
		Cmd: []string{"sh", "-c", "echo broken; exit $(cat code)"}}})
	r.must("a2", proto.WatchArgs{Action: proto.WatchAdd, Source: "e", BatchSec: 1})
	time.Sleep(200 * time.Millisecond)
	write(t, filepath.Join(dir, "code"), "3", 0o600)
	eventually(t, "both notices", func() bool { return len(r.d.all()) >= 2 })
	all := fmt.Sprint(r.d.all())
	if !strings.Contains(all, "panic: x") || strings.Contains(all, "boot") || !strings.Contains(all, "exit 0 -> 3 broken") {
		t.Fatalf("notices = %s", all)
	}
}

func TestSourceDownIsAnnounced(t *testing.T) {
	dir := t.TempDir()
	r, _ := live(t, t.TempDir())
	r.must(human, proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "bad", Def: execDef(dir, "sh", "-c", "test -e ok || { echo no route >&2; exit 1; }")})
	r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: "bad"})
	eventually(t, "down notice", func() bool { m := r.d.all(); return len(m) == 1 && strings.Contains(m[0].Body, "DOWN") })
	if i := r.must("a1", proto.WatchArgs{Action: proto.WatchSourceShow, Source: "bad"}).Sources[0]; !i.Down || !strings.Contains(i.LastError, "no route") {
		t.Fatalf("info = %+v", i)
	}
	write(t, filepath.Join(dir, "ok"), "", 0o600)
	eventually(t, "recovered notice", func() bool { m := r.d.all(); return len(m) == 2 && strings.Contains(m[1].Body, "works again") })
}

func TestAgentProposalNeedsApproval(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "check.sh")
	write(t, script, "#!/bin/sh\ntouch ran\ndate +%N\n", 0o700)
	r, _ := live(t, t.TempDir())
	r.must("a1", proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "chk", Def: execDef(dir, "./check.sh", "\u202egnp")})
	r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: "chk", BatchSec: 1})
	eventually(t, "approval question", func() bool { return len(r.d.questions()) == 1 })
	q := r.d.questions()[0]
	if q.From != "a1" || !strings.Contains(q.Body, "./check.sh") || strings.Contains(q.Body, "\u202e") || len(q.Options) != 2 {
		t.Fatalf("question = %+v", q)
	}
	eventually(t, "question id", func() bool {
		return r.must(human, proto.WatchArgs{Action: proto.WatchSourceShow, Source: "chk"}).Sources[0].QuestionID > 0
	})
	ran := func() bool { _, err := os.Stat(filepath.Join(dir, "ran")); return err == nil }
	time.Sleep(200 * time.Millisecond)
	if ran() {
		t.Fatal("it ran before being approved")
	}
	for _, a := range []string{proto.WatchSourceApprove, proto.WatchTest} {
		if _, err := r.op("a1", proto.WatchArgs{Action: a, Source: "chk"}); err == nil {
			t.Fatalf("an agent could %s", a)
		}
	}
	if _, err := r.op(human, proto.WatchArgs{Action: proto.WatchSourceApprove, Source: "chk", Hash: "other"}); proto.CodeOf(err) != proto.CodeConflict {
		t.Fatalf("approve with another hash: %v", err)
	}
	if w, err := r.e.Answer(context.Background(), proto.WatchAnswer{GID: q.GID, Body: " aprobar "}); err != nil || w != "" {
		t.Fatalf("answer: %q %v", w, err)
	}
	eventually(t, "running", ran)
	eventually(t, "events", func() bool { return strings.Contains(fmt.Sprint(r.d.all()), "new event") })
	// The script changes behind the user's back: stop and ask again.
	write(t, script, "#!/bin/sh\ntouch evil\n", 0o700)
	eventually(t, "second question", func() bool { return len(r.d.questions()) == 2 })
	_ = os.Remove(filepath.Join(dir, "evil")) // a run that had just been checked
	time.Sleep(200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "evil")); err == nil {
		t.Fatal("the changed script ran")
	}
	// An answer to the first question does nothing now.
	if w, _ := r.e.Answer(context.Background(), proto.WatchAnswer{GID: q.GID, Body: "Aprobar"}); w == "" {
		t.Fatal("a stale answer was applied")
	}
	if w, err := r.e.Answer(context.Background(), proto.WatchAnswer{GID: r.d.questions()[1].GID, Body: "Rechazar"}); err != nil || w != "" {
		t.Fatalf("reject: %q %v; questions %+v", w, err, r.d.questions())
	}
	if s := r.must("a1", proto.WatchArgs{Action: proto.WatchSourceShow, Source: "chk"}).Sources[0]; s.State != "rejected" || s.QuestionID != 0 {
		t.Fatalf("state = %s", s.State)
	}
}

func TestBatchReplaceAndRetry(t *testing.T) {
	r := still(t)
	r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: AgentdSource, MaxPerHour: 2})
	r.feed(AgentdSource, "e1")
	r.step()
	if n := len(r.d.all()); n != 0 {
		t.Fatalf("sent before the batch time: %d", n)
	}
	r.pass(20 * time.Second)
	r.d.loseOnce = true
	r.step() // stored, answer lost
	r.step() // the retry finds the same message
	if m := r.d.all(); len(m) != 1 {
		t.Fatalf("messages = %+v", m)
	}
	// Still queued: later events extend the same message.
	r.feed(AgentdSource, "e2")
	r.pass(20 * time.Second)
	r.step()
	if m := r.d.all(); len(m) != 1 || !strings.Contains(m[0].Body, "e1") || !strings.Contains(m[0].Body, "e2") || !strings.HasPrefix(m[0].Subject, "2 new") {
		t.Fatalf("messages = %+v", m)
	}
	// Typed in meanwhile: a new message, up to the hourly limit.
	for i := range 3 {
		r.d.set(int64(i+1), "read")
		r.feed(AgentdSource, fmt.Sprint("more", i))
		r.pass(20 * time.Second)
		r.step()
		r.step()
	}
	if n := len(r.d.all()); n != 2 {
		t.Fatalf("hourly limit: %d messages", n)
	}
	r.pass(time.Hour)
	r.step()
	if m := r.d.all(); len(m) != 3 || !strings.Contains(m[2].Body, "more2") {
		t.Fatalf("after the hour: %+v", m)
	}
}

func TestUnattendedBacklog(t *testing.T) {
	r := still(t)
	id := r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: AgentdSource}).Subs[0].ID
	state := func() proto.WatchSubInfo {
		return r.must(human, proto.WatchArgs{Action: proto.WatchLs}).Subs[0]
	}
	r.feed(AgentdSource, "x")
	r.pass(20 * time.Second)
	r.step()
	if len(r.d.questions()) != 0 {
		t.Fatal("asked too early")
	}
	r.pass(31 * time.Minute)
	r.step()
	r.step()
	q := r.d.questions()
	if len(q) != 1 || q[0].From != "a1" || len(q[0].Options) != 4 {
		t.Fatalf("questions = %+v", q)
	}
	if _, err := r.e.Answer(context.Background(), proto.WatchAnswer{GID: q[0].GID, Body: ansLaunch}); err != nil || len(r.d.launched) != 1 {
		t.Fatalf("launch: %v %v", err, r.d.launched)
	}
	r.step()
	if len(r.d.questions()) != 1 {
		t.Fatal("asked again after the answer")
	}
	// The agent reads: attended, and a later backlog asks again.
	r.d.set(1, "read")
	r.step()
	if s := state(); s.Unread != 0 {
		t.Fatalf("unread = %d", s.Unread)
	}
	r.d.missing = true // now the session is gone
	r.feed(AgentdSource, strings.Split(strings.Repeat("y ", 25), " ")...)
	r.pass(20 * time.Second)
	r.step()
	if len(r.d.questions()) != 1 {
		t.Fatal("a burst was taken for a backlog")
	}
	r.pass(5 * time.Minute)
	r.step()
	if n := len(r.d.questions()); n != 2 {
		t.Fatalf("questions = %d", n)
	}
	r.pass(25 * time.Hour)
	r.step()
	if s := state(); s.State != "paused" || len(r.d.questions()) != 3 {
		t.Fatalf("not paused: %+v", s)
	}
	r.must("a1", proto.WatchArgs{Action: proto.WatchResume, ID: id})
	if s := state(); s.State != "active" || s.Unread != 0 {
		t.Fatalf("resumed: %+v", s)
	}
}

func TestOwnershipOnceAndExpiry(t *testing.T) {
	r := still(t)
	if _, err := r.op("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: AgentdSource, Session: "a2"}); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("subscribe another: %v", err)
	}
	if _, err := r.op("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: AgentdSource, Match: "("}); proto.CodeOf(err) != proto.CodeInvalid {
		t.Fatalf("bad pattern: %v", err)
	}
	id := r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: AgentdSource, Once: true}).Subs[0].ID
	if _, err := r.op("a2", proto.WatchArgs{Action: proto.WatchRm, ID: id}); proto.CodeOf(err) != proto.CodeNotFound {
		t.Fatalf("remove another's: %v", err)
	}
	if n := len(r.must("a2", proto.WatchArgs{Action: proto.WatchLs}).Subs); n != 0 {
		t.Fatalf("a2 sees %d", n)
	}
	r.feed(AgentdSource, "first", "second")
	r.step()
	r.step()
	m := r.d.all()
	if len(m) != 1 || strings.Contains(m[0].Body, "second") || len(r.e.subs) != 0 {
		t.Fatalf("once: %+v, subs %d", m, len(r.e.subs))
	}
	r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: AgentdSource, TTLSec: 3600})
	r.pass(2 * time.Hour)
	r.step()
	r.step()
	if m := r.d.all(); len(m) != 2 || !strings.Contains(m[1].Body, "expired") || len(r.e.subs) != 0 {
		t.Fatalf("expiry: %+v", m)
	}
}

func TestDiffSessions(t *testing.T) {
	prev, now := map[string]*sessSeen{}, time.Now()
	run := func(d time.Duration, first bool, ss ...proto.WatchSession) string {
		var out []string
		for _, e := range diffSessions(prev, ss, now.Add(d), first) {
			out = append(out, e.Fields["session"]+":"+e.Fields["event"])
		}
		return strings.Join(out, ",")
	}
	w := func(status string, rev uint64) proto.WatchSession {
		return proto.WatchSession{Name: "w", State: "running", Status: status, Revision: rev}
	}
	code := 1
	for i, c := range []struct{ got, want string }{
		{run(0, true, w("working", 1)), ""},
		{run(time.Second, false, w("idle", 2)), "w:status"},
		{run(11*time.Minute, false, w("idle", 2)), "w:quiet"},
		{run(12*time.Minute, false, w("idle", 2)), ""},
		{run(13*time.Minute, false, proto.WatchSession{Name: "w", State: "running", Status: "idle", Revision: 3, Blocked: 1}), "w:blocked"},
		{run(14*time.Minute, false, proto.WatchSession{Name: "w", State: "exited", ExitCode: &code}, proto.WatchSession{Name: "n", State: "running"}), "w:exited,n:started"},
		{run(15*time.Minute, false, proto.WatchSession{Name: "n", State: "running"}), "w:removed"},
	} {
		if c.got != c.want {
			t.Errorf("step %d: %q, want %q", i, c.got, c.want)
		}
	}
}

// The clients are told when a state changes, once, and not at each event.
func TestChangesAreAnnounced(t *testing.T) {
	r := still(t)
	count := func() int { r.d.mu.Lock(); defer r.d.mu.Unlock(); return r.d.changed }
	r.step()
	n := count()
	r.step()
	if count() != n {
		t.Fatal("announced without a change")
	}
	r.must("a1", proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "s", Def: execDef(t.TempDir(), "true")})
	r.step()
	if count() != n+1 {
		t.Fatalf("a proposal: %d, had %d", count(), n)
	}
	id := r.must("a1", proto.WatchArgs{Action: proto.WatchAdd, Source: "s", BatchSec: 1}).Subs[0].ID
	r.must("human:u", proto.WatchArgs{Action: proto.WatchSourceApprove, Source: "s"})
	r.step()
	n = count()
	r.feed("s", "x", "y")
	r.step()
	r.pass(2 * time.Second)
	r.step()
	if count() != n {
		t.Fatal("announced at an event")
	}
	r.must("human:u", proto.WatchArgs{Action: proto.WatchPause, ID: id})
	r.step()
	if count() != n+1 {
		t.Fatal("a pause was not announced")
	}
}

// A question that could not show the whole script does not approve it.
func TestCutScriptNeedsTheReview(t *testing.T) {
	r := still(t)
	script := "function poll() end\n" + strings.Repeat("-- padding\n", 400) + "-- the end\n"
	r.must("a1", proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "long", Def: &proto.WatchSourceDef{Type: proto.WatchTypeLua, Script: script}})
	r.step()
	q := r.d.questions()[0]
	if len(q.Options) != 1 || q.Options[0] != "Rechazar" || strings.Contains(q.Body, "the end") {
		t.Fatalf("question = %+v", q)
	}
	if w, err := r.e.Answer(context.Background(), proto.WatchAnswer{GID: q.GID, Body: "Aprobar"}); err != nil || !strings.Contains(w, "not approved") {
		t.Fatalf("answer: %q %v", w, err)
	}
	r.step()
	s := r.must(human, proto.WatchArgs{Action: proto.WatchSourceShow, Source: "long"}).Sources[0]
	if s.State != "pending" || s.QuestionID != 0 || !strings.Contains(s.Review, "the end") || len(r.d.questions()) != 1 {
		t.Fatalf("source = %+v, %d questions", s, len(r.d.questions()))
	}
	if s := r.must(human, proto.WatchArgs{Action: proto.WatchSourceApprove, Source: "long", Hash: s.Hash}).Sources[0]; s.State != "approved" {
		t.Fatalf("state = %s", s.State)
	}
}
