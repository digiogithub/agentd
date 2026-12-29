package watchext

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Command prepares a program the way agentd-watch runs them: no shell, its own
// process group (killed as a whole when ctx ends), no stdin, and none of
// agentd's or the agent's variables in its environment.
func Command(ctx context.Context, dir string, argv ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Dir = dir
	c.Env = []string{}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AGENTD_") && !strings.HasPrefix(kv, "CLAUDE") {
			c.Env = append(c.Env, kv)
		}
	}
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
	return c
}

// maxOutput bounds what Output keeps.
const maxOutput = 8 << 20

type capped struct {
	bytes.Buffer
	max int
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	n := len(p)
	if room := c.max - c.Len(); n > room {
		c.cut = true
		p = p[:max(room, 0)]
	}
	c.Buffer.Write(p)
	return n, nil
}

// Output runs a program to its end and returns what it printed. A code other
// than 0 is an error with the end of its stderr.
func Output(ctx context.Context, argv ...string) ([]byte, error) {
	c := Command(ctx, "/", argv...)
	out, errOut := &capped{max: maxOutput}, &capped{max: 4 << 10}
	c.Stdout, c.Stderr = out, errOut
	err := c.Run()
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		var ee *exec.ExitError
		if msg := strings.TrimSpace(errOut.String()); errors.As(err, &ee) && msg != "" {
			return nil, fmt.Errorf("%s: %w: %s", argv[0], err, msg)
		}
		return nil, fmt.Errorf("%s: %w", argv[0], err)
	case out.cut:
		return nil, fmt.Errorf("%s: output larger than %d bytes", argv[0], maxOutput)
	}
	return out.Bytes(), nil
}
