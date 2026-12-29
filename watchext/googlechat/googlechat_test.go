package googlechat_test

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/watchext"
	_ "github.com/digiogithub/agentd/watchext/gmail"
	_ "github.com/digiogithub/agentd/watchext/googlechat"
)

// gwork writes a fake gwork that records its arguments and prints out.
func gwork(t *testing.T, script string) (prog, args string) {
	t.Helper()
	d := t.TempDir()
	prog, args = filepath.Join(d, "gwork"), filepath.Join(d, "args")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\necho \"$*\" >> "+args+"\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return prog, args
}

func poll(t *testing.T, ext string, set map[string]string, state []byte) (watchext.Result, error) {
	t.Helper()
	x, ok := watchext.Get(ext)
	if !ok {
		t.Fatal("not registered")
	}
	o := map[string]string{}
	for _, p := range x.Options {
		o[p.Name] = p.Default
	}
	maps.Copy(o, set)
	if err := x.Validate(o); err != nil {
		t.Fatal(err)
	}
	return x.Poll(context.Background(), watchext.Request{Options: o, State: state, Log: slog.New(slog.DiscardHandler)})
}

const chatState = `{"start":"2026-12-01T08:00:00Z","last":"2026-12-01T09:30:00Z"}`

func TestUnread(t *testing.T) {
	g, args := gwork(t, `cat <<'J'
{"spaces":[{"space":{"name":"spaces/A","display_name":"Ops","type":"SPACE","uri":"https://chat.example/A"},"messages":[
 {"name":"spaces/A/messages/0","space":"spaces/A","create_time":"2026-11-01T10:00:00Z","sender":{"name":"users/1"},"text":"old and never read"},
 {"name":"spaces/A/messages/1","space":"spaces/A","create_time":"2026-12-01T10:00:00Z","sender":{"name":"users/1","display_name":"Ana"},"text":"deploy failed","attachments":[]},
 {"name":"spaces/A/messages/2","space":"spaces/A","create_time":"2026-12-01T10:00:00Z","sender":{"name":"users/2"},"text":"","attachments":[]}],"more":false}],
 "spaces_checked":2,"spaces_total":2,"failed_spaces":[]}
J`)
	r, err := poll(t, "google-chat", map[string]string{"gwork": g, "space": "spaces/A, B", "account": "ana@example.com"}, []byte(chatState))
	if err != nil || len(r.Events) != 2 {
		t.Fatalf("%+v %v", r, err)
	}
	e := r.Events[0]
	if e.Key != "spaces/A/messages/1" || e.Title != "Ana in Ops:" || e.Text != "deploy failed" || e.Link != "https://chat.example/A" || e.Fields["space"] != "spaces/A" || e.Time.IsZero() {
		t.Fatalf("event = %+v", e)
	}
	b, _ := os.ReadFile(args)
	if s := strings.TrimSpace(string(b)); s != "--json --account ana@example.com chat unread --max-per-space 100 --space spaces/A --space B" {
		t.Fatalf("args = %s", s)
	}
}

// Without a space only the ones that moved since the last look are checked.
func TestUnreadChecksActiveSpacesOnly(t *testing.T) {
	list := `[{"name":"spaces/OLD","last_active_time":"2026-12-01T09:00:00Z"},{"name":"spaces/NEW","last_active_time":"2026-12-01T10:00:00Z"}`
	g, args := gwork(t, `case "$*" in *"chat spaces"*) echo '`+list+`]';; *) echo '{"spaces":[],"failed_spaces":[]}';; esac`)
	r, err := poll(t, "google-chat", map[string]string{"gwork": g, "type": "dm"}, []byte(chatState))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(args)
	if s := strings.TrimSpace(string(b)); s != "--json chat spaces --max 1000 --type dm\n--json chat unread --max-per-space 100 --space spaces/NEW" {
		t.Fatalf("args = %s", s)
	}
	if string(r.State) != `{"start":"2026-12-01T08:00:00Z","last":"2026-12-01T10:00:00Z"}` {
		t.Fatalf("state = %s", r.State)
	}
	// The first look only takes the time: nothing moved since.
	if err := os.WriteFile(args, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r, err = poll(t, "google-chat", map[string]string{"gwork": g}, nil); err != nil || len(r.Events) != 0 || r.State == nil {
		t.Fatalf("%+v %v", r, err)
	}
	if b, _ := os.ReadFile(args); strings.Contains(string(b), "unread") {
		t.Fatalf("args = %s", b)
	}
	// More than one look can check: the rest comes next.
	var many []string
	for i := range 45 {
		many = append(many, fmt.Sprintf(`{"name":"spaces/S%02d","last_active_time":"2026-12-01T10:00:%02dZ"}`, i, i))
	}
	g, args = gwork(t, `case "$*" in *"chat spaces"*) echo '[`+strings.Join(many, ",")+`]';; *) echo '{"spaces":[],"failed_spaces":[]}';; esac`)
	st := []byte(chatState)
	for range 3 {
		r, err := poll(t, "google-chat", map[string]string{"gwork": g}, st)
		if err != nil {
			t.Fatal(err)
		}
		st = r.State
	}
	b, _ = os.ReadFile(args)
	for i := range 45 {
		if n := strings.Count(string(b), fmt.Sprintf("spaces/S%02d", i)); n != 1 {
			t.Errorf("space %d checked %d times", i, n)
		}
	}
}

func TestUnreadFailures(t *testing.T) {
	for _, s := range []string{`echo "token expired" >&2; exit 1`, `echo nope`, `echo '{"spaces":[],"failed_spaces":[{"space":"spaces/B","error":"denied"}]}'`} {
		g, _ := gwork(t, s)
		if _, err := poll(t, "google-chat", map[string]string{"gwork": g, "space": "B"}, nil); err == nil {
			t.Errorf("%s: no error", s)
		}
	}
	if _, err := poll(t, "google-chat", map[string]string{"gwork": "/nonexistent/gwork"}, nil); err == nil {
		t.Error("no program: no error")
	}
}

func TestAllKeepsTimePerSpace(t *testing.T) {
	g, args := gwork(t, `echo '[{"name":"spaces/A/messages/1","sender":{"display_name":"Ana"},"text":"hi","create_time":"2026-12-01T10:00:00Z"}]'`)
	set := map[string]string{"gwork": g, "space": "spaces/A", "mode": "all"}
	r, err := poll(t, "google-chat", set, []byte(`{"spaces/A":"2026-12-01T09:00:00Z"}`))
	if err != nil || len(r.Events) != 1 || r.Events[0].Fields["space"] != "spaces/A" || !strings.Contains(string(r.State), "spaces/A") {
		t.Fatalf("%+v %v", r, err)
	}
	if b, _ := os.ReadFile(args); !strings.Contains(string(b), "chat messages spaces/A --order asc --max 200 --since 2026-12-01T09:00:00Z") {
		t.Fatalf("args = %s", b)
	}
}

func TestGmail(t *testing.T) {
	g, args := gwork(t, `echo '[{"id":"m2","thread_id":"t","from":"Bo <bo@example.com>","subject":"Two","snippet":"s2","labels":["INBOX","UNREAD"]},{"id":"m1","from":"a","subject":"One"}]'`)
	r, err := poll(t, "gmail", map[string]string{"gwork": g, "query": "-from:x is:unread"}, nil)
	if err != nil || len(r.Events) != 2 || r.Events[1].Title != "Bo <bo@example.com>: Two" || r.Events[1].Fields["labels"] != "INBOX,UNREAD" || r.Events[0].Key != "m1" {
		t.Fatalf("%+v %v", r, err)
	}
	if b, _ := os.ReadFile(args); strings.TrimSpace(string(b)) != "--json gmail search --max 100 -- -from:x is:unread" {
		t.Fatalf("args = %s", b)
	}
}

func TestValidate(t *testing.T) {
	x, _ := watchext.Get("google-chat")
	for _, o := range []map[string]string{{"mode": "x"}, {"mode": "all"}, {"mode": "unread", "space": "--help"}, {"mode": "unread", "type": "x"},
		{"mode": "unread", "section": "-x"}, {"mode": "unread", "account": "--x"}, {"mode": "unread", "gwork": "./gwork"}} {
		if x.Validate(o) == nil {
			t.Errorf("%v accepted", o)
		}
	}
}
