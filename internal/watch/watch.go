// Package watch is the engine of the agentd-watch service (plan
// docs/plans/agentd/plans/watch-subscriptions_plan.md): it runs sources,
// filters their events for each subscription, batches the matches and hands
// them to the daemon's mailbox. No model is involved until a notice wakes an
// agent. It never talks to agents directly: the Daemon interface is the link.
package watch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/digiogithub/agentd/internal/proto"
)

// Limits.
const (
	MinEvery       = 5 * time.Second
	DefaultEvery   = time.Minute
	DefaultTimeout = 30 * time.Second
	MaxTimeout     = 10 * time.Minute
	DefaultBatch   = 15 * time.Second
	DefaultPerHour = 6
	DefaultTTL     = 7 * 24 * time.Hour
	MaxTTL         = 90 * 24 * time.Hour
	MaxSources     = 100
	MaxSubsPerSess = 20
	maxPending     = 500
	maxText        = 2000
	maxScript      = 64 << 10
	maxBody        = 16 << 10
	ringSize       = 200
	maxSeen        = 5000
)

// AgentdSource is the built-in source of agentd's own session events.
const AgentdSource = "agentd"

// Event is one thing a source read.
type Event struct {
	Key    string            `json:"key,omitempty"`
	Time   time.Time         `json:"time"`
	Title  string            `json:"title,omitempty"`
	Text   string            `json:"text"`
	Fields map[string]string `json:"fields,omitempty"`
	Link   string            `json:"link,omitempty"`
	// Raw: the text already holds the fields; they only serve the filters.
	Raw bool `json:"raw,omitempty"`
	// At is when the service read it (batching and backlog age); Time is what
	// the source says.
	At time.Time `json:"at,omitzero"`
}

func (e Event) line() string {
	if e.Title == "" {
		return e.Text
	}
	if e.Text == "" {
		return e.Title
	}
	return e.Title + " " + e.Text
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// Daemon is what the engine needs from agentd (the link).
type Daemon interface {
	Deliver(ctx context.Context, d proto.WatchDeliver) (proto.WatchDelivered, error)
	Ask(ctx context.Context, a proto.WatchAsk) (proto.WatchDelivered, error)
	States(ctx context.Context, ids []int64) (map[int64]string, error)
	Sessions(ctx context.Context) ([]proto.WatchSession, error)
	Launch(ctx context.Context, name string) (string, error)
	CloseQuestion(ctx context.Context, c proto.WatchClose) error
	Changed(ctx context.Context) error
}

// filter is the compiled pattern of a subscription.
type filter struct {
	match, exclude *regexp.Regexp
	where          map[string]string
}

func compile(match, exclude string, where map[string]string) (*filter, error) {
	f := &filter{where: where}
	for _, x := range []struct {
		what, src string
		dst       **regexp.Regexp
	}{{"match", match, &f.match}, {"exclude", exclude, &f.exclude}} {
		if x.src == "" {
			continue
		}
		if len(x.src) > 1000 {
			return nil, proto.Errorf(proto.CodeInvalid, "%s: pattern too long", x.what)
		}
		re, err := regexp.Compile(x.src)
		if err != nil {
			return nil, proto.Errorf(proto.CodeInvalid, "%s: %v", x.what, err)
		}
		*x.dst = re
	}
	for k, g := range where {
		if _, err := path.Match(g, ""); err != nil || k == "" {
			return nil, proto.Errorf(proto.CodeInvalid, "where: bad field or glob %q=%q", k, g)
		}
	}
	return f, nil
}

func (f *filter) ok(e Event) bool {
	l := e.line()
	if f.match != nil && !f.match.MatchString(l) || f.exclude != nil && f.exclude.MatchString(l) {
		return false
	}
	for k, g := range f.where {
		if ok, _ := path.Match(g, e.Fields[k]); !ok {
			return false
		}
	}
	return true
}

// hashFiles hashes the code files the command names (relative to cwd), so
// an approved source cannot change behind the human's back. Data files, such as
// the log a source follows, are not included: they are meant to change. A program found
// through PATH is not included: package updates replace those.
func hashFiles(def proto.WatchSourceDef) map[string]string {
	out := map[string]string{}
	hashArgv(def.Cmd, def.Cwd, out)
	for _, a := range def.Allow { // programs a Lua script may run
		if argv, ok := strings.CutPrefix(a, "run:"); ok {
			hashArgv(strings.Fields(argv), "/", out)
		}
	}
	for _, v := range def.Options { // a program an extension runs
		if filepath.IsAbs(v) {
			hashArgv([]string{"", v}, "/", out)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func hashArgv(cmd []string, cwd string, out map[string]string) {
	for i, a := range cmd {
		if a == "" || i == 0 && !strings.Contains(a, "/") {
			continue
		}
		p := expandHome(a)
		if !filepath.IsAbs(p) {
			p = filepath.Join(cwd, p)
		}
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() || i > 0 && !isCode(p, fi) {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		h := sha256.Sum256(b)
		out[p] = hex.EncodeToString(h[:])
	}
}

func expandHome(p string) string {
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

var codeExt = map[string]bool{".sh": true, ".bash": true, ".zsh": true, ".fish": true, ".py": true, ".js": true, ".mjs": true, ".cjs": true,
	".ts": true, ".rb": true, ".pl": true, ".php": true, ".lua": true, ".awk": true, ".jq": true, ".sql": true}

func isCode(p string, fi os.FileInfo) bool {
	if fi.Mode().Perm()&0o111 != 0 || codeExt[strings.ToLower(filepath.Ext(p))] {
		return true
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [2]byte
	n, _ := f.Read(b[:])
	return n == 2 && string(b[:]) == "#!"
}

// visible escapes what a terminal or a phone would hide or reorder (controls,
// bidi marks), so the text a human approves is the text that runs.
func visible(s string, keep string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsPrint(r) || strings.ContainsRune(keep, r) {
			b.WriteRune(r)
		} else {
			fmt.Fprintf(&b, "\\u{%x}", r)
		}
	}
	return b.String()
}

func defHash(def proto.WatchSourceDef) string {
	b, _ := json.Marshal(def)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])[:16]
}

func quoteArgv(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsAny(a, " \t\n'\"\\$`|&;<>()*?[]{}~#!") {
			a = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}
