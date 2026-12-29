package watch

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

const (
	maxOutput = 1 << 20
	maxLine   = 8 << 10
)

// command builds the source's process: own process group, no stdin, and no
// agentd identity in its environment.
func command(ctx context.Context, def proto.WatchSourceDef, scriptPath string) *exec.Cmd {
	argv := append([]string{}, def.Cmd...)
	if h, err := os.UserHomeDir(); err == nil {
		for i, a := range argv {
			if strings.HasPrefix(a, "~/") {
				argv[i] = filepath.Join(h, a[2:])
			}
		}
	}
	if def.Script != "" {
		argv = append(argv, scriptPath)
	}
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Dir = def.Cwd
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

// limited keeps the first max bytes and discards the rest.
type limited struct {
	bytes.Buffer
	max int
	cut bool
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.max - l.Len(); len(p) > room {
		l.cut = true
		if room > 0 {
			l.Buffer.Write(p[:room])
		}
		return len(p), nil
	}
	return l.Buffer.Write(p)
}

// poll runs the command once. seen/primed are the cursor; the new cursor is
// returned with the events the previous run did not produce.
func poll(ctx context.Context, def proto.WatchSourceDef, script string, seen []string, primed bool) ([]Event, []string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	c := command(ctx, def, script)
	out, errOut := &limited{max: maxOutput}, &limited{max: 2 << 10}
	c.Stdout, c.Stderr = out, errOut
	err := c.Run()
	if ctx.Err() != nil {
		return nil, seen, fmt.Errorf("timed out or stopped after %ds", def.TimeoutSec)
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		return nil, seen, err
	}
	now := time.Now()
	text := strings.TrimSpace(strings.ToValidUTF8(out.String(), "�"))
	if def.Emit == proto.WatchEmitExit {
		cur, old := fmt.Sprint(code), "0"
		if len(seen) > 0 {
			old = seen[0]
		}
		if cur == old {
			return nil, []string{cur}, nil
		}
		if text == "" {
			text = strings.TrimSpace(strings.ToValidUTF8(errOut.String(), "�"))
		}
		return []Event{{Time: now, Title: fmt.Sprintf("exit %s -> %s", old, cur), Text: tail(text, maxText),
			Fields: map[string]string{"exit": cur}}}, []string{cur}, nil
	}
	if code != 0 {
		return nil, seen, fmt.Errorf("exit code %d: %s", code, clip(strings.TrimSpace(errOut.String()), 300))
	}
	if def.Emit == proto.WatchEmitChange {
		h := hash(text)
		if !primed || len(seen) > 0 && seen[0] == h {
			return nil, []string{h}, nil
		}
		return []Event{{Time: now, Text: clip(text, maxText)}}, []string{h}, nil
	}
	had := make(map[string]bool, len(seen))
	for _, k := range seen {
		had[k] = true
	}
	var evs []Event
	var cur []string
	lines := strings.Split(text, "\n")
	if out.cut && len(lines) > 1 {
		lines = lines[:len(lines)-1] // the last one is incomplete
	}
	for _, l := range lines {
		e, ok, err := lineEvent(def.Emit, l, now)
		if err != nil {
			return nil, seen, err
		}
		if !ok {
			continue
		}
		k := hash(e.Key)
		if e.Key == "" {
			k = hash(l)
		}
		if len(cur) < maxSeen {
			cur = append(cur, k)
		}
		if had[k] {
			continue
		}
		had[k] = true
		evs = append(evs, e)
	}
	if !primed {
		return nil, cur, nil // the first run is the baseline
	}
	return evs, cur, nil
}

func hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:8])
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + strings.ToValidUTF8(s[len(s)-n:], "")
}

func lineEvent(emit, l string, now time.Time) (Event, bool, error) {
	l = strings.TrimRight(strings.ToValidUTF8(l, "�"), "\r\n ")
	if strings.TrimSpace(l) == "" {
		return Event{}, false, nil
	}
	if emit != proto.WatchEmitJSONL {
		return Event{Time: now, Text: clip(l, maxText)}, true, nil
	}
	var e Event
	if err := json.Unmarshal([]byte(l), &e); err != nil {
		return Event{}, false, fmt.Errorf("not a JSON event: %s", clip(l, 120))
	}
	if e.Time.IsZero() {
		e.Time = now
	}
	e.Text, e.Title, e.Link = clip(e.Text, maxText), clip(e.Title, 200), clip(e.Link, 500)
	return e, e.Text != "" || e.Title != "", nil
}

// stream runs the command until it ends, calling emit for each line.
func stream(ctx context.Context, def proto.WatchSourceDef, script string, emit func(Event)) error {
	c := command(ctx, def, script)
	errOut := &limited{max: 2 << 10}
	c.Stderr = errOut
	pipe, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	r := bufio.NewReaderSize(pipe, maxLine)
	for {
		b, long, rerr := r.ReadLine()
		if rerr != nil {
			break
		}
		l := string(b)
		for long && rerr == nil { // drop the rest of an over-long line
			_, long, rerr = r.ReadLine()
		}
		e, ok, perr := lineEvent(def.Emit, l, time.Now())
		if perr != nil {
			e, ok = Event{Time: time.Now(), Text: clip(l, maxText)}, true
		}
		if ok {
			emit(e)
		}
	}
	_, _ = io.Copy(io.Discard, pipe)
	err = c.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		err = errors.New("the command ended")
	}
	if s := strings.TrimSpace(errOut.String()); s != "" {
		err = fmt.Errorf("%w: %s", err, clip(s, 300))
	}
	return err
}
