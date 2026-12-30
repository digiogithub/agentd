// Package watchext is the public API of agentd-watch extensions: sources
// written in Go and compiled into the agentd-watch service.
//
// An extension registers itself from init and is imported for that effect:
//
//	package myext
//
//	func init() {
//		watchext.Register(watchext.Extension{
//			Name:    "my-queue",
//			Summary: "New failed jobs of the queue",
//			Options: []watchext.Option{{Name: "url", Required: true}, {Name: "token", Secret: true}},
//			Access:  func(o map[string]string) []string { return []string{"connect to " + o["url"]} },
//			Poll:    poll,
//		})
//	}
//
// Build a service that has it: agentd-watch build --with example.com/myext.
// The official extensions are in the subpackages; package all imports them.
package watchext

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Event is one thing a source read. Its text comes from outside: agents get it
// marked as untrusted data.
type Event struct {
	// Key identifies the event: one already reported is dropped. Empty = never
	// a repetition.
	Key    string
	Time   time.Time // what the source says (zero = now)
	Title  string
	Text   string
	Link   string
	Fields map[string]string // conditions of a subscription (--where)
}

// Option is a setting of a source of this extension.
type Option struct {
	Name     string
	Help     string
	Default  string
	Required bool
	// Secret: the user must give a reference, ${env:NAME} or ${file:PATH}.
	// Poll gets the value; Validate and Access get the reference.
	Secret bool
}

// Request is one look at the source.
type Request struct {
	Options map[string]string // every option, with its default or ""
	State   json.RawMessage   // what the previous Poll returned (nil the first time)
	Dir     string            // private directory of the service (0700) for the sign-ins of extensions
	Log     *slog.Logger      // never log secrets or event text
}

// Result is what a look found.
type Result struct {
	// Events of the first look are the baseline: remembered by key, not reported.
	Events []Event
	State  json.RawMessage // at most 64 KiB; stored once the events are
}

// Extension is a type of source.
type Extension struct {
	Name    string // [a-z0-9-]
	Summary string
	Options []Option
	// Validate, when set, checks the options beyond the required ones.
	Validate func(options map[string]string) error
	// Access lists what the source reaches, for the human who approves it.
	Access func(options map[string]string) []string
	// Poll looks at the source once. It must stop when ctx ends. After an error
	// the state stays as it was.
	Poll func(ctx context.Context, r Request) (Result, error)
}

var (
	mu     sync.RWMutex
	byName = map[string]Extension{}
	nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
)

// Register adds an extension; it panics when it is incomplete or its name is
// taken.
func Register(e Extension) {
	mu.Lock()
	defer mu.Unlock()
	if !nameRe.MatchString(e.Name) || e.Poll == nil || e.Access == nil {
		panic(fmt.Sprintf("watchext: extension %q needs a valid Name, Access and Poll", e.Name))
	}
	if _, ok := byName[e.Name]; ok {
		panic(fmt.Sprintf("watchext: extension %q registered twice", e.Name))
	}
	byName[e.Name] = e
}

// Get returns a registered extension.
func Get(name string) (Extension, bool) {
	mu.RLock()
	defer mu.RUnlock()
	e, ok := byName[name]
	return e, ok
}

// All returns the registered extensions by name.
func All() []Extension {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]Extension, 0, len(byName))
	for _, e := range byName {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
