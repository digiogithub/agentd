package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/proto"
)

// liveNames waits until the checkpoint lists exactly want (sorted).
func liveNames(t *testing.T, path string, want ...string) {
	t.Helper()
	slices.Sort(want)
	var got []string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got = nil
		if f, err := readFile(t, path); err == nil {
			for _, s := range f.Sessions {
				got = append(got, s.Name)
			}
			if slices.Equal(got, want) || (len(got) == 0 && len(want) == 0) {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("checkpoint lists %v, want %v", got, want)
}

func TestLiveSessionsCheckpoint(t *testing.T) {
	t.Cleanup(daemon.SetLiveTimingsForTest(50*time.Millisecond, 200*time.Millisecond))
	e := startServer(t, nil, withLastSessions)
	last, _ := config.LastSessionsPath()
	live := filepath.Join(filepath.Dir(last), "live-sessions.json")
	c := e.dial(t)
	cwd := t.TempDir()
	liveNames(t, live) // written at start, empty
	for _, n := range []string{"keep", "killed", "crashed"} {
		if _, err := c.Run(proto.RunArgs{Name: n, Cwd: cwd, Cmd: []string{"sh", "-c", "sleep 600"},
			Labels: map[string]string{"k": n}}); err != nil {
			t.Fatal(err)
		}
	}
	liveNames(t, live, "keep", "killed", "crashed")
	if fi, err := os.Stat(live); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("checkpoint mode: %v %v", fi, err)
	}

	// A kill op: gone for good. A session killed by a signal without a kill
	// op (OOM killer): kept during the stop window.
	if err := c.Kill("killed", "TERM"); err != nil {
		t.Fatal(err)
	}
	waitExited(t, c, "killed")
	ls, err := c.Ls()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ls {
		if s.Name == "crashed" {
			_ = syscall.Kill(s.Pid, syscall.SIGKILL)
		}
	}
	waitExited(t, c, "crashed")
	// A session that ends by itself does not come back either.
	if _, err := c.Run(proto.RunArgs{Name: "done", Cwd: cwd, Cmd: []string{"sh", "-c", "sleep 0.3"}}); err != nil {
		t.Fatal(err)
	}
	waitExited(t, c, "done")
	liveNames(t, live, "keep", "crashed")

	// Simulate a crash: keep the checkpoint as it is, stop, put it back.
	raw, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	shutdownWithin(t, e.srv, 10*time.Second)
	if _, err := os.Stat(live); !os.IsNotExist(err) {
		t.Fatalf("a normal stop left the checkpoint: %v", err)
	}
	_ = os.Remove(last)
	if err := os.WriteFile(live, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// An older stop's entry survives the merge; a same-name one is replaced.
	old := daemon.LastSessionsFile{Version: 1, StoppedAt: time.Now(), Sessions: []daemon.LastSession{
		{Name: "older", Cmd: []string{"sh", "-c", "sleep 600"}, Cwd: cwd, StoppedAt: time.Now().Add(-time.Hour)},
		{Name: "keep", Cmd: []string{"false"}, Cwd: cwd, StoppedAt: time.Now().Add(-time.Hour)},
	}}
	writeLast(t, last, old)

	e2 := startServer(t, nil, func(s *daemon.Server) {
		s.LastSessionsFile = last
		s.RecoverLiveSessions()
	})
	if _, err := os.Stat(live + ".bad"); err == nil {
		t.Fatal("good checkpoint renamed .bad")
	}
	f, err := readFile(t, last)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range f.Sessions {
		names = append(names, s.Name)
		if s.Name == "keep" && (s.Labels["k"] != "keep" || s.Cmd[0] != "sh" || s.StoppedAt.IsZero()) {
			t.Fatalf("keep entry: %+v", s)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"crashed", "keep", "older"}) {
		t.Fatalf("recovered list %v", names)
	}

	// Restore: no duplicates, the restored sessions feed the new checkpoint.
	c2 := e2.dial(t)
	res, err := c2.Restore(proto.RestoreArgs{Names: []string{"keep", "crashed"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range res.Sessions {
		if !s.Started {
			t.Fatalf("not restored: %+v", s)
		}
	}
	liveNames(t, live, "keep", "crashed")
	f, err = readFile(t, last)
	if err != nil || len(f.Sessions) != 1 || f.Sessions[0].Name != "older" {
		t.Fatalf("left in last-sessions: %+v %v", f, err)
	}
}

func TestLiveSessionsBrokenCheckpoint(t *testing.T) {
	tempEnv(t)
	last, _ := config.LastSessionsPath()
	live := filepath.Join(filepath.Dir(last), "live-sessions.json")
	if err := os.MkdirAll(filepath.Dir(last), 0o700); err != nil {
		t.Fatal(err)
	}
	good := daemon.LastSessionsFile{Version: 1, StoppedAt: time.Now(), Sessions: []daemon.LastSession{
		{Name: "a", Cmd: []string{"sh"}, StoppedAt: time.Now()}}}
	writeLast(t, last, good)
	if err := os.WriteFile(live, []byte("{trunc"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := daemon.New(nil, nil, nil, nil)
	srv.LastSessionsFile = last
	srv.RecoverLiveSessions()
	if _, err := os.Stat(live + ".bad"); err != nil {
		t.Fatalf("broken checkpoint not kept as .bad: %v", err)
	}
	if _, err := os.Stat(live); !os.IsNotExist(err) {
		t.Fatalf("broken checkpoint still there: %v", err)
	}
	f, err := readFile(t, last)
	if err != nil || len(f.Sessions) != 1 || f.Sessions[0].Name != "a" {
		t.Fatalf("last-sessions changed: %+v %v", f, err)
	}
}

func writeLast(t *testing.T, path string, f daemon.LastSessionsFile) {
	t.Helper()
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}
