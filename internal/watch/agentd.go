package watch

import (
	"fmt"
	"strconv"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

// quietMarks: a running session whose view did not change for this long
// emits one "quiet" event per mark.
var quietMarks = []time.Duration{10 * time.Minute, 20 * time.Minute, time.Hour}

type sessSeen struct {
	s     proto.WatchSession
	since time.Time // last revision change
	marks int
}

// diffSessions turns two looks at the session list into events: status
// changes, exits, removals, newly blocked tasks and long silences.
func diffSessions(prev map[string]*sessSeen, cur []proto.WatchSession, now time.Time, first bool) []Event {
	var evs []Event
	add := func(name, event, text string, extra ...string) {
		f := map[string]string{"session": name, "event": event}
		for i := 0; i+1 < len(extra); i += 2 {
			f[extra[i]] = extra[i+1]
		}
		evs = append(evs, Event{Time: now, Text: name + " " + text, Fields: f})
	}
	here := map[string]bool{}
	for _, c := range cur {
		here[c.Name] = true
		p := prev[c.Name]
		if p == nil {
			prev[c.Name] = &sessSeen{s: c, since: now}
			if !first {
				add(c.Name, "started", "started")
			}
			continue
		}
		switch {
		case c.State == "exited" && p.s.State != "exited":
			code := "?"
			if c.ExitCode != nil {
				code = strconv.Itoa(*c.ExitCode)
			}
			add(c.Name, "exited", "exited with code "+code, "exit", code)
		case c.State != "exited" && p.s.State == "exited":
			add(c.Name, "started", "started")
		case c.Status != p.s.Status && c.Status != "" && c.State == "running":
			add(c.Name, "status", fmt.Sprintf("status %s -> %s", p.s.Status, c.Status), "status", c.Status)
		}
		if c.Blocked > p.s.Blocked {
			add(c.Name, "blocked", fmt.Sprintf("has %d blocked task(s)", c.Blocked))
		}
		if c.Revision != p.s.Revision || c.State != p.s.State {
			p.since, p.marks = now, 0
		}
		p.s = c
		for c.State == "running" && p.marks < len(quietMarks) && now.Sub(p.since) >= quietMarks[p.marks] {
			m := int(quietMarks[p.marks] / time.Minute)
			p.marks++
			add(c.Name, "quiet", fmt.Sprintf("quiet for %d minutes (status %s)", m, c.Status), "minutes", strconv.Itoa(m), "status", c.Status)
		}
	}
	for n := range prev {
		if !here[n] {
			delete(prev, n)
			add(n, "removed", "was removed")
		}
	}
	return evs
}
