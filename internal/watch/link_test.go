package watch_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/watch"
)

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for: %s", what)
}

// The whole path on a real daemon: an agent proposes a source, the user
// approves it by answering a mailbox question, an event is typed into the
// agent as a minimal notice, and an exited agent is launched again.
func TestEndToEnd(t *testing.T) {
	dir, err := os.MkdirTemp("", "agentd-w")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	t.Setenv(config.EnvSocket, sock)
	t.Setenv("AGENTD_ID", "") // the tests may run inside a session
	t.Setenv("AGENTD_TOKEN", "")
	t.Setenv(config.EnvStateDir, filepath.Join(dir, "state"))
	t.Setenv(config.EnvConfig, filepath.Join(dir, "config.toml"))
	if err := config.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	st, err := mailbox.Open(filepath.Join(dir, "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	srv := daemon.New(nil, nil, st, nil)
	srv.LastSessionsFile = filepath.Join(dir, "last.json")
	l := srv.NewDeliveryLoop(nil)
	l.Interval = 50 * time.Millisecond
	srv.Delivery = l
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(context.Background()) }()
	t.Cleanup(srv.Shutdown)

	c, err := client.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Watch(proto.WatchArgs{Action: proto.WatchStatus}); client.ErrorCode(err) != proto.CodeNotReady {
		t.Fatalf("without the service: %v", err)
	}

	e, err := watch.New(watch.Options{Dir: filepath.Join(dir, "watch"), Version: "t", Tick: 50 * time.Millisecond, StateEvery: 100 * time.Millisecond, WarnAge: 4 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = e.Run(ctx) }()
	go e.Link(ctx, sock)
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, "link", func() bool { _, err := c.Watch(proto.WatchArgs{Action: proto.WatchStatus}); return err == nil })

	tok := filepath.Join(dir, "tok")
	if _, err := c.Run(proto.RunArgs{Name: "bot", Cwd: dir, Cmd: []string{"sh", "-c", `printf %s "$AGENTD_TOKEN" > "$1.t"; mv "$1.t" "$1"; echo ready; exec cat`, "sh", tok}}); err != nil {
		t.Fatal(err)
	}
	var token []byte
	waitFor(t, "token", func() bool { token, err = os.ReadFile(tok); return err == nil })
	bot := asSession(t, sock, "bot", string(token))

	log := filepath.Join(dir, "app.log")
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := bot.Watch(proto.WatchArgs{Action: proto.WatchSourceAdd, Source: "app",
		Def: &proto.WatchSourceDef{Cmd: []string{"tail", "-n0", "-f", "app.log"}, Cwd: dir, Stream: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := bot.Watch(proto.WatchArgs{Action: proto.WatchAdd, Source: "app", Match: "ERROR", BatchSec: 1}); err != nil {
		t.Fatal(err)
	}
	question := func(sub string) (id int64) {
		waitFor(t, "question "+sub, func() bool {
			q, err := st.OpenQuestions(ctx, "bot", "")
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range q {
				if strings.Contains(m.Subject, sub) {
					id = m.ID
				}
			}
			return id != 0
		})
		return id
	}
	id := question("aprobar")
	events, err := client.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer events.Close()
	sub, err := events.Subscribe(proto.SubscribeArgs{Kinds: []string{"watch"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := c.Watch(proto.WatchArgs{Action: proto.WatchSourceShow, Source: "app"}); err != nil || !strings.Contains(r.Sources[0].Review, "tail -n0 -f app.log") {
		t.Fatalf("review: %+v %v", r, err)
	}
	if _, err := bot.Watch(proto.WatchArgs{Action: proto.WatchSourceApprove, Source: "app"}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("the agent approved itself: %v", err)
	}
	if m, err := c.Reply(id, "Aprobar"); err != nil || m.Warning != "" {
		t.Fatalf("approve: %+v %v", m, err)
	}
	waitFor(t, "watch.changed", func() bool {
		select {
		case ev := <-sub.Events:
			return ev.Kind == proto.EvWatchChanged && strings.Contains(string(ev.Data), "true")
		default:
			return false
		}
	})
	waitFor(t, "source running", func() bool {
		r, err := c.Watch(proto.WatchArgs{Action: proto.WatchSourceShow, Source: "app"})
		return err == nil && r.Sources[0].Running
	})
	time.Sleep(300 * time.Millisecond) // tail opens the file
	f, _ := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("INFO ok\nERROR secret-payload\n")
	_ = f.Close()
	dump := ""
	waitFor(t, "typed notice", func() bool {
		d, err := c.Dump(proto.DumpArgs{Name: "bot"})
		dump = strings.Join(strings.Fields(d), " ")
		return err == nil && strings.Contains(dump, "1 new event from app")
	})
	if !strings.Contains(dump, "[agentd watch #") || strings.Contains(dump, "secret-payload") || !strings.Contains(dump, "untrusted") {
		t.Fatalf("typed: %s", dump)
	}
	in, err := bot.Inbox("", true)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range in {
		if m.Kind == proto.KindWatch && strings.Contains(m.Body, "ERROR secret-payload") && !strings.Contains(m.Body, "INFO ok") {
			found = true
		}
	}
	if !found {
		t.Fatalf("inbox = %+v", in)
	}

	// The agent dies without reading: the user is asked and launches it.
	if err := c.Kill("bot", "KILL"); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(tok)
	id = question("sin atender")
	if m, err := c.Reply(id, "Lanzar agente"); err != nil || m.Warning != "" {
		t.Fatalf("launch: %+v %v", m, err)
	}
	waitFor(t, "relaunched", func() bool { _, err := os.Stat(tok); return err == nil })
}

func asSession(t *testing.T, sock, id, token string) *client.Client {
	t.Helper()
	t.Setenv("AGENTD_ID", id)
	t.Setenv("AGENTD_TOKEN", token)
	c, err := client.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Unsetenv("AGENTD_ID")
	_ = os.Unsetenv("AGENTD_TOKEN")
	t.Cleanup(func() { _ = c.Close() })
	return c
}
