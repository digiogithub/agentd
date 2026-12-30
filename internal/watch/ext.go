package watch

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/watchext"
)

// extDef checks an extension source and fills the defaults of its options.
func extDef(def *proto.WatchSourceDef) error {
	x, ok := watchext.Get(def.Ext)
	if !ok {
		return invalid("no extension %q in this agentd-watch (agentd watch exts)", clip(def.Ext, 64))
	}
	o := maps.Clone(def.Options)
	if o == nil {
		o = map[string]string{}
	}
	known := map[string]bool{}
	for _, p := range x.Options {
		known[p.Name] = true
		v := o[p.Name]
		if v == "" {
			v = p.Default
		}
		if v == "" {
			if p.Required {
				return invalid("%s needs the option %s", x.Name, p.Name)
			}
			delete(o, p.Name)
			continue
		}
		if len(v) > 2000 || strings.ContainsFunc(v, func(r rune) bool { return r < ' ' || r == 0x7f }) {
			return invalid("bad value of the option %s", p.Name)
		}
		if p.Secret {
			// The whole value is one reference: nothing in clear is stored.
			if m := secretRe.FindString(v); m != v {
				return invalid("the option %s is secret: write it as ${env:NAME} or ${file:PATH}, it is stored and shown", p.Name)
			}
			if err := checkRef(v[2 : len(v)-1]); err != nil {
				return invalid("option %s: %v", p.Name, err)
			}
		}
		o[p.Name] = v
	}
	for k := range o {
		if !known[k] {
			return invalid("%s has no option %q (agentd watch exts)", x.Name, clip(k, 64))
		}
	}
	if x.Validate != nil {
		if err := x.Validate(extOptions(x, o)); err != nil {
			return invalid("%s: %v", x.Name, err)
		}
	}
	def.Options = o
	return nil
}

// extOptions is o with every option of x present.
func extOptions(x watchext.Extension, o map[string]string) map[string]string {
	all := make(map[string]string, len(x.Options))
	for _, p := range x.Options {
		all[p.Name] = o[p.Name]
	}
	return all
}

func extAccess(def proto.WatchSourceDef) []string {
	x, ok := watchext.Get(def.Ext)
	if !ok {
		return []string{"(extensión no incluida en este agentd-watch)"}
	}
	return x.Access(extOptions(x, def.Options))
}

func listExts() []proto.WatchExtInfo {
	out := []proto.WatchExtInfo{}
	for _, x := range watchext.All() {
		i := proto.WatchExtInfo{Name: x.Name, Summary: x.Summary}
		for _, p := range x.Options {
			i.Options = append(i.Options, proto.WatchExtOption{Name: p.Name, Help: p.Help, Default: p.Default, Required: p.Required, Secret: p.Secret})
		}
		out = append(out, i)
	}
	return out
}

func pollExt(ctx context.Context, log *slog.Logger, dir string, def proto.WatchSourceDef, cur cursor) (evs []Event, next cursor, err error) {
	x, ok := watchext.Get(def.Ext)
	if !ok {
		return nil, cur, fmt.Errorf("this agentd-watch has no extension %q", def.Ext)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(def.TimeoutSec)*time.Second)
	defer cancel()
	defer func() {
		if p := recover(); p != nil {
			evs, next, err = nil, cur, fmt.Errorf("extension %s failed: %v", x.Name, p)
		}
	}()
	o := extOptions(x, def.Options)
	for _, p := range x.Options {
		if p.Secret && o[p.Name] != "" {
			v, err := expandSecrets(o[p.Name], func(ref string) (string, error) { return readRef(ref, maxSecret) })
			if err != nil {
				return nil, cur, fmt.Errorf("option %s: %w", p.Name, err)
			}
			o[p.Name] = strings.TrimSpace(v)
		}
	}
	res, err := x.Poll(ctx, watchext.Request{Options: o, State: slices.Clone(cur.State), Dir: dir, Log: log})
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			err = fmt.Errorf("timed out after %ds", def.TimeoutSec)
		}
		return nil, cur, err
	}
	if len(res.State) > maxState {
		return nil, cur, fmt.Errorf("state larger than %d bytes", maxState)
	}
	out := make([]Event, 0, len(res.Events))
	now := time.Now()
	valid := func(s string, n int) string { return clip(strings.ToValidUTF8(s, "\uFFFD"), n) }
	for _, e := range res.Events {
		ev := Event{Key: e.Key, Time: e.Time, Title: valid(e.Title, 300), Text: valid(e.Text, maxText), Link: valid(e.Link, 500), Fields: map[string]string{}}
		if ev.Time.IsZero() {
			ev.Time = now
		}
		for _, k := range sortedKeys(e.Fields)[:min(len(e.Fields), 40)] {
			if e.Fields[k] != "" {
				ev.Fields[valid(k, 100)] = valid(e.Fields[k], 200)
			}
		}
		out = append(out, ev)
	}
	evs, seen := unseen(out, cur)
	return evs, cursor{Primed: true, State: res.State, Seen: seen}, nil
}

// unseen drops the events whose key was reported and remembers the new keys.
// The first look is the baseline and returns none.
func unseen(evs []Event, cur cursor) ([]Event, []string) {
	had := map[string]bool{}
	for _, k := range cur.Seen {
		had[k] = true
	}
	seen := slices.Clone(cur.Seen)
	var out []Event
	for _, ev := range evs {
		if ev.Key != "" {
			k := hash(ev.Key)
			if had[k] {
				continue
			}
			had[k] = true
			seen = append(seen, k)
		}
		out = append(out, ev)
	}
	if n := len(seen) - maxSeen; n > 0 {
		seen = seen[n:]
	}
	if !cur.Primed {
		out = nil
	}
	return out, seen
}
