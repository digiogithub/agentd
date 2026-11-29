package session_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/session"
)

// roundTrip detaches s and adopts it again in this process (as the next
// daemon would after exec), through JSON like the real handoff file.
func roundTrip(t *testing.T, s *session.Session) *session.Session {
	t.Helper()
	st, fd, err := s.Detach()
	if err != nil {
		t.Fatalf("detach: %v", err)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back session.State
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	s2, err := session.Adopt(back, fd)
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	return s2
}

func TestDetachAdoptKeepsChildRunning(t *testing.T) {
	s := start(t, session.Spec{
		Name: "h", Cmd: []string{"sh", "-c", `printf 'line one\nbefore upgrade\n'; while read l; do echo "got:$l"; done`},
		Cols: 80, Rows: 10, Env: map[string]string{"AGENTD_TOKEN": "secret"},
	})
	waitScreen(t, s, "before upgrade")
	pid := s.Pid()

	s2 := roundTrip(t, s)
	if s2.Pid() != pid || s2.State() != session.StateRunning {
		t.Fatalf("adopted pid %d state %s, want %d running", s2.Pid(), s2.State(), pid)
	}
	if got := s2.Spec().Env["AGENTD_TOKEN"]; got != "secret" {
		t.Fatalf("token not kept: %q", got)
	}
	if !strings.Contains(s2.Screen(), "before upgrade") || !strings.Contains(s2.Screen(), "line one") {
		t.Fatalf("screen not restored:\n%s", s2.Screen())
	}
	if c, r := s2.Size(); c != 80 || r != 10 {
		t.Fatalf("size %dx%d", c, r)
	}
	if _, err := s2.Write([]byte("after\r"), false); err != nil {
		t.Fatalf("write: %v", err)
	}
	waitScreen(t, s2, "got:after")
	if _, err := s.Write([]byte("x\r"), false); err == nil {
		t.Fatal("the detached session still accepts input")
	}
	_ = s2.Close()
	waitDone(t, s2)
}

func TestDetachKeepsUnreadOutput(t *testing.T) {
	s := start(t, session.Spec{
		Name: "h", Cmd: []string{"sh", "-c", `echo ready; read l; sleep 0.3; echo "late output"; read l`},
		Cols: 80, Rows: 10,
	})
	waitScreen(t, s, "ready")
	if _, err := s.Write([]byte("go\r"), false); err != nil {
		t.Fatal(err)
	}
	s2 := roundTrip(t, s) // "late output" is written while (or after) the reader is stopped
	waitScreen(t, s2, "late output")
}

func TestAdoptExitedSession(t *testing.T) {
	s := start(t, session.Spec{Name: "h", Cmd: []string{"sh", "-c", "echo bye; exit 3"}, Cols: 80, Rows: 10})
	waitDone(t, s)
	st, fd, err := s.Detach()
	if err != nil || fd != -1 || !st.Exited || st.ExitCode != 3 {
		t.Fatalf("detach exited: fd %d st.Exited %v code %d err %v", fd, st.Exited, st.ExitCode, err)
	}
	s2, err := session.Adopt(st, fd)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-s2.Done():
	case <-time.After(time.Second):
		t.Fatal("adopted exited session not done")
	}
	if code, ok := s2.ExitCode(); !ok || code != 3 || !strings.Contains(s2.Screen(), "bye") {
		t.Fatalf("code %d %v screen %q", code, ok, s2.Screen())
	}
}

func TestAdoptRestoresModes(t *testing.T) {
	s := start(t, session.Spec{
		Name: "h", Cmd: []string{"sh", "-c", `printf '\033[?2004h\033[?1004h\033]0;my title\007ok\n'; read l`},
		Cols: 80, Rows: 10,
	})
	waitScreen(t, s, "ok")
	s2 := roundTrip(t, s)
	if !s2.BracketedPasteEnabled() || !s2.DECMode(1004) || s2.Title() != "my title" {
		t.Fatalf("modes not restored: 2004=%v 1004=%v title=%q", s2.BracketedPasteEnabled(), s2.DECMode(1004), s2.Title())
	}
}
