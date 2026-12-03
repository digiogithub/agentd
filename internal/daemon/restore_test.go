package daemon_test

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestResumeCommand(t *testing.T) {
	const id = "11111111-2222-3333-4444-555555555555"
	cases := []struct {
		name    string
		cmd     []string
		harness string
		id      string
		want    []string
		ok      bool
	}{
		{"env wrapper replaces old resume",
			[]string{"env", "-u", "CLAUDE_CONFIG_DIR", "/home/u/.local/bin/claude", "--remote-control", "x", "--model", "opus", "--resume", "old"},
			"claude", id,
			[]string{"env", "-u", "CLAUDE_CONFIG_DIR", "/home/u/.local/bin/claude", "--remote-control", "x", "--model", "opus", "--resume", id}, true},
		{"cma wrapper, harness detected",
			[]string{"/home/u/bin/cma", "claude", "--profile", "trabajo", "--", "--remote-control", "x", "--model", "opus"},
			"", id,
			[]string{"/home/u/bin/cma", "claude", "--profile", "trabajo", "--", "--remote-control", "x", "--model", "opus", "--resume", id}, true},
		{"drops equals, short and continue forms",
			[]string{"claude", "--resume=a", "-c", "--continue", "-r", "b", "--model", "m"},
			"claude", id, []string{"claude", "--model", "m", "--resume", id}, true},
		{"bare --resume without value",
			[]string{"claude", "--resume", "--model", "m"}, "claude", id, []string{"claude", "--model", "m", "--resume", id}, true},
		{"codex inserts resume", []string{"/usr/bin/codex", "--model", "gpt"}, "codex", id,
			[]string{"/usr/bin/codex", "resume", id, "--model", "gpt"}, true},
		{"codex already resuming", []string{"codex", "resume", "zzz"}, "codex", id, []string{"codex", "resume", "zzz"}, false},
		{"no id", []string{"claude"}, "claude", "", []string{"claude"}, false},
		{"unknown harness", []string{"sh", "-c", "sleep 1"}, "", id, []string{"sh", "-c", "sleep 1"}, false},
		{"harness mismatch", []string{"codex"}, "claude", id, []string{"codex"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			orig := append([]string(nil), c.cmd...)
			got, ok := daemon.ResumeCommand(c.cmd, c.harness, c.id)
			if ok != c.ok || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %q ok=%v, want %q ok=%v", got, ok, c.want, c.ok)
			}
			if !reflect.DeepEqual(c.cmd, orig) {
				t.Fatalf("input modified: %q", c.cmd)
			}
		})
	}
}

func withLastSessions(s *daemon.Server) {
	p, _ := config.LastSessionsPath()
	s.LastSessionsFile = p
}

func TestRestoreAfterShutdown(t *testing.T) {
	e := startServer(t, nil, withLastSessions)
	path, _ := config.LastSessionsPath()
	c := e.dial(t)
	cwd := t.TempDir()
	secret := "SUPERSECRET=hunter2"
	for _, n := range []string{"one", "two"} {
		if _, err := c.Run(proto.RunArgs{Name: n, Cwd: cwd, Cmd: []string{"sh", "-c", "sleep 600"},
			EnvBase: append(os.Environ(), secret), Labels: map[string]string{"k": "v"}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Run(proto.RunArgs{Name: "sized", Cwd: cwd, Cmd: []string{"sh", "-c", "sleep 600"}, Cols: 90, Rows: 30}); err != nil {
		t.Fatal(err)
	}
	shutdownWithin(t, e.srv, 10*time.Second)

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no saved list: %v", err)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
	for _, bad := range []string{"hunter2", "AGENTD_TOKEN", "SUPERSECRET"} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("saved list leaks %q:\n%s", bad, raw)
		}
	}
	var f daemon.LastSessionsFile
	if err := json.Unmarshal(raw, &f); err != nil || len(f.Sessions) != 3 {
		t.Fatalf("bad file (%v): %s", err, raw)
	}
	for _, s := range f.Sessions {
		if s.Name == "sized" && (s.Cols != 90 || s.Rows != 30) {
			t.Fatalf("explicit size lost: %+v", s)
		}
		if s.Name == "one" && (s.Cols != 0 || s.Labels["k"] != "v" || s.Cwd != cwd) {
			t.Fatalf("entry one: %+v", s)
		}
	}

	// A second stop with nothing running keeps the list.
	e2 := startServer(t, nil, func(s *daemon.Server) { s.LastSessionsFile = path })
	shutdownWithin(t, e2.srv, 10*time.Second)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("list wiped by an empty stop: %v", err)
	}

	// New daemon, same list: dry run, then restore.
	e3 := startServer(t, nil, func(s *daemon.Server) { s.LastSessionsFile = path })
	c3 := e3.dial(t)
	if _, err := c3.Run(proto.RunArgs{Name: "two", Cmd: []string{"sh", "-c", "sleep 600"}}); err != nil {
		t.Fatal(err)
	}
	dry, err := c3.Restore(proto.RestoreArgs{DryRun: true})
	if err != nil || len(dry.Sessions) != 3 {
		t.Fatalf("dry: %+v %v", dry, err)
	}
	for _, s := range dry.Sessions {
		if s.Started {
			t.Fatalf("dry run started %s", s.Name)
		}
	}
	res, err := c3.Restore(proto.RestoreArgs{EnvBase: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]proto.RestoreEntry{}
	for _, s := range res.Sessions {
		got[s.Name] = s
	}
	if !got["one"].Started || !got["sized"].Started {
		t.Fatalf("not started: %+v", res)
	}
	if got["two"].Started || got["two"].Code != proto.CodeExists {
		t.Fatalf("two should be exists: %+v", got["two"])
	}
	ls, err := c3.Ls()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]proto.SessionInfo{}
	for _, s := range ls {
		names[s.Name] = s
	}
	if names["one"].Cwd != cwd || names["one"].Labels["k"] != "v" || names["sized"].Cols != 90 {
		t.Fatalf("restored sessions differ: %+v", names)
	}
	left, _ := readFile(t, path)
	if len(left.Sessions) != 1 || left.Sessions[0].Name != "two" {
		t.Fatalf("file should keep only the failed entry: %+v", left)
	}
	// Restoring it once the name is free empties and removes the file.
	if err := c3.Kill("two", "KILL"); err != nil {
		t.Fatal(err)
	}
	waitExited(t, c3, "two")
	if err := c3.Rm("two"); err != nil {
		t.Fatal(err)
	}
	if _, err := c3.Restore(proto.RestoreArgs{Names: []string{"two"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file should be gone: %v", err)
	}
	empty, err := c3.Restore(proto.RestoreArgs{})
	if err != nil || len(empty.Sessions) != 0 {
		t.Fatalf("empty: %+v %v", empty, err)
	}
}

func readFile(t *testing.T, path string) (daemon.LastSessionsFile, error) {
	t.Helper()
	var f daemon.LastSessionsFile
	b, err := os.ReadFile(path)
	if err != nil {
		return f, err
	}
	return f, json.Unmarshal(b, &f)
}

func waitExited(t *testing.T, c *client.Client, name string) {
	t.Helper()
	for i := 0; i < 100; i++ {
		ls, _ := c.Ls()
		for _, s := range ls {
			if s.Name == name && s.State == "exited" {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("%s did not exit", name)
}

func TestRestoreFeatureAdvertised(t *testing.T) {
	e := startServer(t, nil, withLastSessions)
	// A relay or session caller is covered by the dispatch checks; here the
	// feature is advertised.
	c := e.dial(t)
	info, err := c.Info()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range info.Features {
		found = found || f == proto.FeatureRestore
	}
	if !found {
		t.Fatalf("features %v lack restore", info.Features)
	}
}
