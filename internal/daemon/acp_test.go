package daemon_test

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/testutil"
)

// acpConfig is a config whose claude profile starts fakeacp in ACP mode.
func acpConfig(t *testing.T) *config.Config {
	t.Helper()
	bin := testutil.BuildFakeACP(t)
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, fmt.Appendf(nil, "[profiles.claude]\nacp_cmd = [%q]\n", bin), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// acpScript writes a fakeacp script.
func acpScript(t *testing.T, lines ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "script")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func runACP(t *testing.T, c *client.Client, name string, env map[string]string) proto.SessionInfo {
	t.Helper()
	info, err := c.Run(proto.RunArgs{Name: name, Harness: "claude", Cwd: t.TempDir(), Mode: proto.RunModeACP, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func waitACPStatus(t *testing.T, c *client.Client, name, status string) proto.View {
	t.Helper()
	var v proto.View
	testutil.WaitFor(t, timeout, func() bool {
		var err error
		v, err = c.View(proto.ViewArgs{Name: name})
		return err == nil && v.Status == status
	}, name+" should be "+status, func() string { return fmt.Sprintf("%+v", v) })
	return v
}

func waitChat(t *testing.T, c *client.Client, name, want string) proto.ChatResult {
	t.Helper()
	var r proto.ChatResult
	testutil.WaitFor(t, timeout, func() bool {
		var err error
		r, err = c.Chat(proto.ChatArgs{Name: name})
		if err != nil {
			return false
		}
		for _, it := range r.Items {
			if strings.Contains(it.Text, want) {
				return true
			}
		}
		return false
	}, name+" chat should contain "+want, func() string { return fmt.Sprintf("%+v", r) })
	return r
}

func TestACPRunChatViewAndRefusals(t *testing.T) {
	e := startDaemonWith(t, acpConfig(t))
	c := e.dial(t)
	info := runACP(t, c, "a1", nil)
	if info.Mode != proto.RunModeACP || info.Cols != 0 {
		t.Fatalf("run info: %+v", info)
	}
	waitACPStatus(t, c, "a1", "idle")
	s := findSession(t, c, "a1")
	if s.ACP == nil || s.ACP.Agent == nil || s.ACP.Agent.Name != "fakeacp" || s.ACP.SessionID != "fake-1" {
		t.Fatalf("ls acp info: %+v", s.ACP)
	}
	inf, err := c.Info()
	if err != nil || !slices.Contains(inf.Features, proto.FeatureACP) {
		t.Fatalf("features %v %v", inf.Features, err)
	}

	res, err := c.Act(proto.ActArgs{Name: "a1", Action: proto.ActPrompt, Text: "hello there"})
	if err != nil || !res.Submitted {
		t.Fatalf("prompt: %+v %v", res, err)
	}
	r := waitChat(t, c, "a1", "GOT: hello there")
	if r.Source != proto.ChatSourceACP || len(r.Items) < 2 || r.Items[0].Kind != proto.ChatUser || r.Items[0].Text != "hello there" {
		t.Fatalf("chat: %+v", r)
	}
	nm, err := c.Chat(proto.ChatArgs{Name: "a1", SinceDigest: r.Digest})
	if err != nil || !nm.NotModified {
		t.Fatalf("since_digest: %+v %v", nm, err)
	}
	v := waitACPStatus(t, c, "a1", "idle")
	joined := ""
	for _, l := range v.Lines {
		joined += l.Text + "\n"
	}
	if !strings.Contains(joined, "❯ hello there") || !strings.Contains(joined, "GOT: hello there") {
		t.Fatalf("view lines:\n%s", joined)
	}
	testutil.WaitFor(t, timeout, func() bool {
		ts, _ := c.Turns("a1")
		return len(ts) == 1 && ts[0].Origin == daemon.OriginAct && ts[0].Outcome == "completed"
	}, "one completed act turn", nil)
	txt, err := c.Dump(proto.DumpArgs{Name: "a1"})
	if err != nil || !strings.Contains(txt, "GOT: hello there") {
		t.Fatalf("dump: %q %v", txt, err)
	}

	// No terminal: attach, type, keys, ansi dump.
	if _, err := c.Attach("a1", 80, 24); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("attach: %v", err)
	}
	if err := c.Type(proto.TypeArgs{Name: "a1", Text: "x"}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("type: %v", err)
	}
	if _, err := c.Act(proto.ActArgs{Name: "a1", Action: proto.ActKeys, Keys: []string{"enter"}}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("keys: %v", err)
	}
	if _, err := c.Dump(proto.DumpArgs{Name: "a1", ANSI: true}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("dump ansi: %v", err)
	}
	if _, err := c.Act(proto.ActArgs{Name: "a1", Action: proto.ActInterrupt}); client.ErrorCode(err) != proto.CodeNotReady {
		t.Fatalf("interrupt at idle: %v", err)
	}

	// Run refusals.
	dir := t.TempDir()
	for _, a := range []proto.RunArgs{
		{Name: "x1", Harness: "claude", Cwd: dir, Mode: proto.RunModeACP, Cmd: []string{"claude"}},
		{Name: "x2", Harness: proto.HarnessShell, Cwd: dir, Mode: proto.RunModeACP},
		{Name: "x3", Harness: "sh", Cwd: dir, Mode: proto.RunModeACP},
		{Name: "x4", Harness: "claude", Cwd: dir, Mode: "bogus"},
		{Name: "x5", Cwd: dir, Mode: proto.RunModeACP},
	} {
		if _, err := c.Run(a); client.ErrorCode(err) != proto.CodeInvalid {
			t.Fatalf("run %s: want invalid, got %v", a.Name, err)
		}
	}

	// kill + rm.
	if err := c.Kill("a1", ""); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, timeout, func() bool { return findSession(t, c, "a1").State == "exited" }, "a1 exits", nil)
	if err := c.Rm("a1"); err != nil {
		t.Fatal(err)
	}
}

func TestACPPermissionChoose(t *testing.T) {
	e := startDaemonWith(t, acpConfig(t))
	c := e.dial(t)
	script := acpScript(t, "tool t1 rm -rf build", "permission t1", "done t1 removed")
	runACP(t, c, "p1", map[string]string{"FAKEACP_SCRIPT": script})
	waitACPStatus(t, c, "p1", "idle")
	if _, err := c.Act(proto.ActArgs{Name: "p1", Action: proto.ActPrompt, Text: "clean"}); err != nil {
		t.Fatal(err)
	}
	v := waitACPStatus(t, c, "p1", "waiting")
	if len(v.Options) != 2 || v.Options[0].Kind != daemon.OptionKindPermission || v.Options[0].Label != "Allow" ||
		v.Options[1].Label != "Reject" || v.Dialog == nil || !strings.Contains(v.Dialog.Question, "rm -rf build") || !v.Attention.Set {
		t.Fatalf("permission view: %+v", v)
	}
	// A prompt while a permission is open needs force.
	if _, err := c.Act(proto.ActArgs{Name: "p1", Action: proto.ActPrompt, Text: "other"}); client.ErrorCode(err) != proto.CodeNotReady {
		t.Fatalf("prompt while waiting: %v", err)
	}
	if _, err := c.Act(proto.ActArgs{Name: "p1", Action: proto.ActChoose, OptionID: v.Options[0].ID}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("choose without revision: %v", err)
	}
	res, err := c.Act(proto.ActArgs{Name: "p1", Action: proto.ActChoose, OptionID: v.Options[0].ID, Label: "Allow",
		Revision: v.Revision, Epoch: v.Epoch})
	if err != nil || res.Result != "selected" {
		t.Fatalf("choose: %+v %v", res, err)
	}
	waitChat(t, c, "p1", "permission: allow")
	waitACPStatus(t, c, "p1", "idle")
	// The same option again: the request is gone.
	if _, err := c.Act(proto.ActArgs{Name: "p1", Action: proto.ActChoose, OptionID: v.Options[0].ID,
		Revision: v.Revision, Epoch: v.Epoch}); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("stale choose: %v", err)
	}
}

func TestACPBusyForceAndInterrupt(t *testing.T) {
	e := startDaemonWith(t, acpConfig(t))
	c := e.dial(t)
	script := acpScript(t, "sleep 20s", "say late {prompt}")
	runACP(t, c, "b1", map[string]string{"FAKEACP_SCRIPT": script})
	waitACPStatus(t, c, "b1", "idle")
	if _, err := c.Act(proto.ActArgs{Name: "b1", Action: proto.ActPrompt, Text: "first"}); err != nil {
		t.Fatal(err)
	}
	waitACPStatus(t, c, "b1", "working")
	_, err := c.Act(proto.ActArgs{Name: "b1", Action: proto.ActPrompt, Text: "second"})
	var re *proto.RemoteError
	if client.ErrorCode(err) != proto.CodeBusy || !asRemote(err, &re) || !strings.Contains(string(re.Data), proto.BusyWorking) {
		t.Fatalf("prompt while working: %v", err)
	}
	if _, err := c.Act(proto.ActArgs{Name: "b1", Action: proto.ActPrompt, Text: "second", Force: true}); err != nil {
		t.Fatalf("forced prompt: %v", err)
	}
	waitChat(t, c, "b1", "Turn cancelled")
	waitACPStatus(t, c, "b1", "working")
	if _, err := c.Act(proto.ActArgs{Name: "b1", Action: proto.ActInterrupt}); err != nil {
		t.Fatalf("interrupt: %v", err)
	}
	waitACPStatus(t, c, "b1", "idle")
	testutil.WaitFor(t, timeout, func() bool {
		ts, _ := c.Turns("b1")
		n := 0
		for _, tr := range ts {
			if tr.Outcome == "aborted" {
				n++
			}
		}
		return n >= 1
	}, "an aborted turn", func() string { ts, _ := c.Turns("b1"); return fmt.Sprintf("%+v", ts) })
}

func asRemote(err error, out **proto.RemoteError) bool {
	re, ok := err.(*proto.RemoteError)
	if ok {
		*out = re
	}
	return ok
}

func TestACPDeliveryPlanAndIdentity(t *testing.T) {
	e := startServer(t, acpConfig(t), func(s *daemon.Server) {
		l := s.NewDeliveryLoop(nil)
		l.Interval = 50 * time.Millisecond
		s.Delivery = l
	})
	c := e.dial(t)
	logf := filepath.Join(t.TempDir(), "fake.log")
	script := acpScript(t, "plan in_progress:step one|pending:step two", "say ok")
	runACP(t, c, "d1", map[string]string{"FAKEACP_SCRIPT": script, "FAKEACP_LOG": logf})
	waitACPStatus(t, c, "d1", "idle")
	msg, err := c.Send(proto.SendArgs{To: "d1", Subject: "hi", Body: "please check the build"})
	if err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, timeout, func() bool {
		b, _ := os.ReadFile(logf)
		return strings.Contains(string(b), fmt.Sprintf("[agentd msg #%d from", msg.ID))
	}, "notice delivered as a prompt", func() string { b, _ := os.ReadFile(logf); return string(b) })
	waitChat(t, c, "d1", "ok")
	testutil.WaitFor(t, timeout, func() bool {
		ts, _ := c.Turns("d1")
		return len(ts) == 1 && ts[0].Origin == daemon.OriginMail
	}, "a mail turn", func() string { ts, _ := c.Turns("d1"); return fmt.Sprintf("%+v", ts) })
	tl, err := c.Tasks("d1")
	if err != nil || len(tl.Tasks) != 2 || tl.Tasks[0].ID != "p1" || tl.Tasks[0].Status != proto.TaskInProgress || tl.Tasks[0].Origin != proto.TaskOriginACP {
		t.Fatalf("plan tasks: %+v %v", tl, err)
	}

	// Identity: the session's token (the MCP server the agent starts gets it).
	conn, err := net.Dial("unix", e.sock)
	if err != nil {
		t.Fatal(err)
	}
	ac := client.NewConn(conn, &proto.Auth{ID: "d1", Token: e.srv.SessionTokenForTest("d1")})
	defer func() { _ = ac.Close() }()
	who, err := ac.Whoami()
	if err != nil || who.Identity != "d1" || !who.Session {
		t.Fatalf("whoami: %+v %v", who, err)
	}
	// Its own tasks_set wins over plan updates from then on.
	if err := ac.Call(proto.OpTasksSet, proto.TasksSetArgs{Tasks: []proto.Task{{Title: "mine"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Act(proto.ActArgs{Name: "d1", Action: proto.ActPrompt, Text: "again"}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, timeout, func() bool { ts, _ := c.Turns("d1"); return len(ts) == 2 }, "second turn", nil)
	tl, _ = c.Tasks("d1")
	if len(tl.Tasks) != 1 || tl.Tasks[0].Title != "mine" {
		t.Fatalf("plan replaced the agent's own list: %+v", tl)
	}
}

func TestACPAuthRequired(t *testing.T) {
	e := startDaemonWith(t, acpConfig(t))
	c := e.dial(t)
	runACP(t, c, "auth", map[string]string{"FAKEACP_AUTH": "1"})
	testutil.WaitFor(t, timeout, func() bool { return findSession(t, c, "auth").State == "exited" }, "auth session exits", nil)
	r, err := c.Chat(proto.ChatArgs{Name: "auth"})
	if err != nil || len(r.Items) == 0 || !strings.Contains(r.Items[0].Text, "needs a login") || !strings.Contains(r.Items[0].Text, "Log in") {
		t.Fatalf("auth note: %+v %v", r, err)
	}
}

func TestACPRestoreResumeAndLoad(t *testing.T) {
	cfg := acpConfig(t)
	for _, tc := range []struct{ name, env, want string }{
		{"resume", "FAKEACP_RESUME", "session/resume"},
		{"load", "FAKEACP_LOAD", "session/load"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := startServer(t, cfg, withLastSessions)
			path, _ := config.LastSessionsPath()
			c := e.dial(t)
			logf := filepath.Join(t.TempDir(), "fake.log")
			envBase := append(os.Environ(), "FAKEACP_SESSION_ID=conv-42", tc.env+"=1", "FAKEACP_LOG="+logf)
			if _, err := c.Run(proto.RunArgs{Name: "r1", Harness: "claude", Cwd: t.TempDir(), Mode: proto.RunModeACP, EnvBase: envBase}); err != nil {
				t.Fatal(err)
			}
			waitACPStatus(t, c, "r1", "idle")
			shutdownWithin(t, e.srv, 15*time.Second)
			raw, _ := os.ReadFile(path)
			var f daemon.LastSessionsFile
			if err := json.Unmarshal(raw, &f); err != nil || len(f.Sessions) != 1 || f.Sessions[0].Mode != proto.RunModeACP ||
				f.Sessions[0].ConversationID != "conv-42" || strings.Contains(string(raw), "AGENTD_TOKEN") {
				t.Fatalf("saved: %s %v", raw, err)
			}
			e2 := startServer(t, cfg, func(s *daemon.Server) { s.LastSessionsFile = path })
			c2 := e2.dial(t)
			res, err := c2.Restore(proto.RestoreArgs{EnvBase: envBase})
			if err != nil || len(res.Sessions) != 1 || !res.Sessions[0].Started || !res.Sessions[0].Resumed {
				t.Fatalf("restore: %+v %v", res, err)
			}
			waitACPStatus(t, c2, "r1", "idle")
			b, _ := os.ReadFile(logf)
			if !strings.Contains(string(b), tc.want) {
				t.Fatalf("agent log lacks %s:\n%s", tc.want, b)
			}
			if tc.name == "load" {
				waitChat(t, c2, "r1", "previous answer")
				// The replayed history is not new output.
				if v, _ := c2.View(proto.ViewArgs{Name: "r1"}); v.Attention.Set {
					t.Fatalf("replay set attention: %+v", v.Attention)
				}
			}
			if s := findSession(t, c2, "r1"); s.ACP == nil || s.ACP.SessionID != "conv-42" {
				t.Fatalf("restored session id: %+v", s.ACP)
			}
		})
	}
}

// A run without mode takes the profile's run_mode.
func TestACPRunModeDefault(t *testing.T) {
	bin := testutil.BuildFakeACP(t)
	p := filepath.Join(t.TempDir(), "config.toml")
	_ = os.WriteFile(p, fmt.Appendf(nil, "[profiles.claude]\nacp_cmd = [%q]\nrun_mode = \"acp\"\n", bin), 0o600)
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	e := startDaemonWith(t, cfg)
	c := e.dial(t)
	info, err := c.Run(proto.RunArgs{Name: "dm", Harness: "claude", Cwd: t.TempDir()})
	if err != nil || info.Mode != proto.RunModeACP {
		t.Fatalf("default mode: %+v %v", info, err)
	}
	waitACPStatus(t, c, "dm", "idle")
}

// Agent text outside a prompt sets attention (reason notify), unless it
// trails just behind the prompt's answer.
func TestACPOutOfTurnOutputSetsAttention(t *testing.T) {
	e := startDaemonWith(t, acpConfig(t))
	c := e.dial(t)
	script := acpScript(t, "say hi", "later 300ms trailing words", "later 3s background done")
	runACP(t, c, "o1", map[string]string{"FAKEACP_SCRIPT": script})
	waitACPStatus(t, c, "o1", "idle")
	if _, err := c.Act(proto.ActArgs{Name: "o1", Action: proto.ActPrompt, Text: "go"}); err != nil {
		t.Fatal(err)
	}
	waitChat(t, c, "o1", "hi")
	var v proto.View
	testutil.WaitFor(t, timeout, func() bool {
		v, _ = c.View(proto.ViewArgs{Name: "o1"})
		return v.Status == "idle" && v.Attention.Set && v.Attention.Reason == "turn_done"
	}, "turn_done attention", func() string { return fmt.Sprintf("%+v", v) })
	if _, err := c.ViewAck("o1"); err != nil {
		t.Fatal(err)
	}
	waitChat(t, c, "o1", "trailing words")
	time.Sleep(300 * time.Millisecond)
	if v, _ = c.View(proto.ViewArgs{Name: "o1"}); v.Attention.Set {
		t.Fatalf("trailing chunk set attention: %+v", v.Attention)
	}
	waitChat(t, c, "o1", "background done")
	testutil.WaitFor(t, timeout, func() bool {
		v, _ = c.View(proto.ViewArgs{Name: "o1"})
		return v.Status == "idle" && v.Attention.Set && v.Attention.Reason == "notify"
	}, "notify attention", func() string { return fmt.Sprintf("%+v", v) })
}
