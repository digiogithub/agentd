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
	for i, a := range argv {
		argv[i] = expandHome(a)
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

// poll runs the command once and returns the events the previous run did not
// produce, with the new cursor.
func poll(ctx context.Context, def proto.WatchSourceDef, script string, cur cursor) ([]Event, cursor, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	text, errText, code, cut, err := runOnce(ctx, def, script)
	if err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("timed out or stopped after %ds", def.TimeoutSec)
		}
		return nil, cur, err
	}
	if def.Emit == proto.WatchEmitExit {
		if text == "" {
			text = errText
		}
		evs, next := codeEvent("exit", "0", fmt.Sprint(code), text, cur)
		return evs, next, nil
	}
	if code != 0 {
		return nil, cur, fmt.Errorf("exit code %d: %s", code, clip(errText, 300))
	}
	return parseOutput(def, text, cut, cur)
}

// runOnce runs a command to its end; a code other than 0 is not an error.
func runOnce(ctx context.Context, def proto.WatchSourceDef, script string) (out, errOut string, code int, cut bool, err error) {
	c := command(ctx, def, script)
	o, eo := &limited{max: maxOutput}, &limited{max: 2 << 10}
	c.Stdout, c.Stderr = o, eo
	err = c.Run()
	if ctx.Err() != nil {
		return "", "", 0, false, ctx.Err()
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code, err = ee.ExitCode(), nil
	}
	clean := func(s string) string { return strings.TrimSpace(strings.ToValidUTF8(s, "\uFFFD")) }
	return clean(o.String()), clean(eo.String()), code, o.cut, err
}

// codeEvent reports a code (exit, HTTP status) that changed; start is its
// value before the first look.
func codeEvent(what, start, code, text string, cur cursor) ([]Event, cursor) {
	old := start
	if len(cur.Seen) > 0 {
		old = cur.Seen[0]
	}
	next := cursor{Seen: []string{code}, Primed: true}
	if code == old {
		return nil, next
	}
	return []Event{{Time: time.Now(), Title: fmt.Sprintf("%s %s -> %s", what, old, code), Text: tail(text, maxText),
		Fields: map[string]string{what: code}}}, next
}

// parseOutput turns the text a source read into the events that are new
// since cur. The first look is the baseline and returns none.
func parseOutput(def proto.WatchSourceDef, text string, cut bool, cur cursor) ([]Event, cursor, error) {
	now := time.Now()
	if def.Emit == proto.WatchEmitChange {
		next := cursor{Seen: []string{hash(text)}, Primed: true}
		if !cur.Primed || len(cur.Seen) > 0 && cur.Seen[0] == next.Seen[0] {
			return nil, next, nil
		}
		return []Event{{Time: now, Text: clip(text, maxText)}}, next, nil
	}
	var all []Event
	var keys []string // what identifies each one
	if def.Emit == proto.WatchEmitJSON {
		if cut {
			return nil, cur, fmt.Errorf("output larger than %d bytes", maxOutput)
		}
		var err error
		if all, err = jsonItems([]byte(text), def.Items, def.Key, now); err != nil {
			return nil, cur, err
		}
		for i := range all {
			keys = append(keys, all[i].Key)
			if def.Key == "" {
				all[i].Key = "" // its content, not an id
			}
		}
	} else {
		lines := strings.Split(text, "\n")
		if cut && len(lines) > 1 {
			lines = lines[:len(lines)-1] // the last one is incomplete
		}
		for _, l := range lines {
			e, ok, err := lineEvent(def.Emit, l, now)
			if err != nil {
				return nil, cur, err
			}
			if !ok {
				continue
			}
			k := e.Key
			if k == "" {
				k = l
			}
			all, keys = append(all, e), append(keys, k)
		}
	}
	had := make(map[string]bool, len(cur.Seen))
	for _, k := range cur.Seen {
		had[k] = true
	}
	var evs []Event
	next := cursor{Primed: true}
	for i, e := range all {
		k := hash(keys[i])
		if len(next.Seen) < maxSeen {
			next.Seen = append(next.Seen, k)
		}
		if had[k] {
			continue
		}
		had[k] = true
		evs = append(evs, e)
	}
	if !cur.Primed {
		return nil, next, nil
	}
	return evs, next, nil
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
