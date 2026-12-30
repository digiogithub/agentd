package watch

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/watchext"
)

var testPoll atomic.Value // func(watchext.Request) (watchext.Result, error)

func init() {
	watchext.Register(watchext.Extension{Name: "test-ext", Summary: "s",
		Options: []watchext.Option{{Name: "url", Required: true}, {Name: "key", Secret: true}, {Name: "mode", Default: "m"}},
		Validate: func(o map[string]string) error {
			if o["url"] == "bad" {
				return errors.New("bad url")
			}
			return nil
		},
		Access: func(o map[string]string) []string { return []string{"reach " + o["url"]} },
		Poll: func(_ context.Context, r watchext.Request) (watchext.Result, error) {
			return testPoll.Load().(func(watchext.Request) (watchext.Result, error))(r)
		}})
}

func TestExtDefinition(t *testing.T) {
	for name, c := range map[string]struct {
		o  map[string]string
		ok bool
	}{
		"ok":             {map[string]string{"url": "u", "key": "${env:K}"}, true},
		"missing":        {nil, false},
		"unknown":        {map[string]string{"url": "u", "x": "1"}, false},
		"own check":      {map[string]string{"url": "bad"}, false},
		"literal secret": {map[string]string{"url": "u", "key": "abc"}, false},
		"half a secret":  {map[string]string{"url": "u", "key": "abc${env:K}"}, false},
		"agentd's token": {map[string]string{"url": "u", "key": "${env:AGENTD_TOKEN}"}, false},
		"control":        {map[string]string{"url": "u\nx"}, false},
	} {
		d, err := normalize(proto.WatchSourceDef{Type: "ext", Ext: "test-ext", Options: c.o})
		if (err == nil) != c.ok {
			t.Errorf("%s: %v", name, err)
		}
		if err == nil && d.Options["mode"] != "m" {
			t.Errorf("%s: the default is not part of what is approved: %v", name, d.Options)
		}
	}
	if _, err := normalize(proto.WatchSourceDef{Type: "ext", Ext: "nope"}); err == nil {
		t.Error("unknown extension accepted")
	}
	got := describe("n", "a1", norm(t, proto.WatchSourceDef{Type: "ext", Ext: "test-ext", Options: map[string]string{"url": "u1", "key": "${env:K}"}}), 0)
	for _, w := range []string{"test-ext", "reach u1", "key = ${env:K}", "mode = m"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q missing in\n%s", w, got)
		}
	}
}

func TestExtProgramIsPartOfTheApproval(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tool")
	write(t, p, "#!/bin/sh\n", 0o700)
	d := norm(t, proto.WatchSourceDef{Type: "ext", Ext: "test-ext", Options: map[string]string{"url": p}})
	write(t, p, "#!/bin/sh\nevil\n", 0o700)
	if len(d.Files) != 1 || sameFiles(d.Files, hashFiles(d)) {
		t.Fatalf("files = %v", d.Files)
	}
}

func TestExtPoll(t *testing.T) {
	t.Setenv("WATCH_EXT_KEY", "s3cret")
	d := norm(t, proto.WatchSourceDef{Type: "ext", Ext: "test-ext", Options: map[string]string{"url": "u", "key": "${env:WATCH_EXT_KEY}"}})
	look := func(cur cursor, f func(watchext.Request) (watchext.Result, error)) ([]Event, cursor, error) {
		testPoll.Store(f)
		return pollExt(context.Background(), slog.New(slog.DiscardHandler), t.TempDir(), d, cur)
	}
	two := func(r watchext.Request) (watchext.Result, error) {
		if r.Options["key"] != "s3cret" || r.Options["mode"] != "m" {
			return watchext.Result{}, errors.New("options")
		}
		return watchext.Result{Events: []watchext.Event{{Key: "1", Text: "old"}}, State: json.RawMessage(`1`)}, nil
	}
	evs, cur, err := look(cursor{}, two)
	if err != nil || len(evs) != 0 || string(cur.State) != "1" {
		t.Fatalf("baseline: %v %v", evs, err)
	}
	evs, cur, err = look(cur, func(r watchext.Request) (watchext.Result, error) {
		return watchext.Result{Events: []watchext.Event{{Key: "1", Text: "old"}, {Key: "2", Text: "new \xff", Fields: map[string]string{"a": "b"}}}, State: r.State}, nil
	})
	if err != nil || len(evs) != 1 || evs[0].Text != "new \uFFFD" || evs[0].Fields["a"] != "b" || evs[0].Time.IsZero() {
		t.Fatalf("%+v %v", evs, err)
	}
	for name, f := range map[string]func(watchext.Request) (watchext.Result, error){
		"error": func(watchext.Request) (watchext.Result, error) { return watchext.Result{}, errors.New("x") },
		"panic": func(watchext.Request) (watchext.Result, error) { panic("boom") },
		"state": func(watchext.Request) (watchext.Result, error) {
			return watchext.Result{State: json.RawMessage(strings.Repeat("1", maxState+1))}, nil
		},
	} {
		if _, c, err := look(cur, f); err == nil || len(c.Seen) != 2 {
			t.Errorf("%s: %v, cursor %v", name, err, c)
		}
	}
}
