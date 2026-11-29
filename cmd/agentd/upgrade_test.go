package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

// TestDaemonUpgradeKeepsSessions builds agentd, runs it as a daemon with a
// shell session, upgrades it in place twice (real exec, same binary) and
// checks the session survives: same pid, screen kept, input and identity work,
// its exit is still observed.
func TestDaemonUpgradeKeepsSessions(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "agentd")
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	sock := filepath.Join(dir, "run", "agentd.sock")
	state := filepath.Join(dir, "state")
	cfgPath := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(cfgPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, config.EnvSocket + "=" + sock,
		config.EnvStateDir + "=" + state, config.EnvConfig + "=" + cfgPath}
	d := exec.Command(bin, "daemon")
	d.Env = env
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- d.Wait() }()
	t.Cleanup(func() {
		if c, err := client.Dial(sock); err == nil {
			_ = c.Shutdown()
			c.Close()
		}
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			_ = d.Process.Kill()
		}
	})

	dial := func() *client.Client {
		t.Helper()
		for i := 0; i < 100; i++ {
			if c, err := client.Dial(sock); err == nil {
				if _, err := c.Ping(); err == nil {
					return c
				}
				c.Close()
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("daemon not answering")
		return nil
	}
	waitScreen := func(want string) string {
		t.Helper()
		var last string
		for i := 0; i < 200; i++ {
			c := dial()
			txt, err := c.Dump(proto.DumpArgs{Name: "sh@test"})
			c.Close()
			if err == nil && strings.Contains(txt, want) {
				return txt
			}
			last = txt
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("screen never showed %q:\n%s", want, last)
		return ""
	}

	c := dial()
	info, err := c.Run(proto.RunArgs{Name: "sh@test", Cwd: dir, Cmd: []string{"sh", "-c",
		`echo before upgrade; while read l; do echo "got:$l"; "$0" whoami; done`, bin},
		EnvBase: env, Cols: 100, Rows: 20})
	c.Close()
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	waitScreen("before upgrade")

	// A binary that cannot take over is refused before anything stops.
	c = dial()
	if _, err := c.Upgrade("/bin/false"); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("upgrade to /bin/false: %v", err)
	}
	c.Close()

	for round, word := range []string{"one", "two"} {
		c := dial()
		before, _ := c.Ping()
		res, err := c.Upgrade("")
		c.Close()
		if err != nil {
			t.Fatalf("upgrade %d: %v", round, err)
		}
		if res.Sessions != 1 || res.Pid != before.Pid {
			t.Fatalf("upgrade answer %+v", res)
		}
		var after proto.PingResult
		for i := 0; i < 200; i++ {
			time.Sleep(50 * time.Millisecond)
			if c, err := client.Dial(sock); err == nil {
				after, err = c.Ping()
				c.Close()
				if err == nil && after.Epoch != before.Epoch {
					break
				}
			}
		}
		if after.Epoch == before.Epoch || after.Pid != before.Pid {
			t.Fatalf("round %d: before %+v after %+v", round, before, after)
		}
		c = dial()
		ss, err := c.Ls()
		c.Close()
		if err != nil || len(ss) != 1 || ss[0].Pid != info.Pid || ss[0].State != "running" {
			t.Fatalf("round %d: ls %+v err %v (want pid %d running)", round, ss, err, info.Pid)
		}
		waitScreen("before upgrade") // the screen was handed over
		c = dial()
		if err := c.Type(proto.TypeArgs{Name: "sh@test", Text: word, Submit: true}); err != nil {
			t.Fatalf("type: %v", err)
		}
		c.Close()
		waitScreen("got:" + word)
		waitScreen("sh@test (via process)") // whoami still resolves the session (ancestry)
	}

	// Delivery runs again on the reopened mailbox.
	c = dial()
	if _, err := c.Send(proto.SendArgs{To: "sh@test", Body: "after the upgrade"}); err != nil {
		t.Fatalf("send: %v", err)
	}
	c.Close()
	waitScreen("after the upgrade")

	c = dial()
	if err := c.Kill("sh@test", "KILL"); err != nil {
		t.Fatal(err)
	}
	c.Close()
	for i := 0; i < 100; i++ {
		c := dial()
		ss, _ := c.Ls()
		c.Close()
		if len(ss) == 1 && ss[0].State == "exited" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("exit of the adopted session not observed")
}
