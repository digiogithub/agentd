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
	"sort"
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

// normalize validates def and fills its defaults and file hashes.
func normalize(def proto.WatchSourceDef) (proto.WatchSourceDef, error) {
	bad := func(f string, a ...any) (proto.WatchSourceDef, error) {
		return def, proto.Errorf(proto.CodeInvalid, "source: "+f, a...)
	}
	if def.Type == "" {
		def.Type = "exec"
	}
	if def.Type != "exec" {
		return bad("unknown type %q", def.Type)
	}
	if len(def.Cmd) == 0 || strings.TrimSpace(def.Cmd[0]) == "" {
		return bad("a command is required")
	}
	if len(def.Script) > maxScript {
		return bad("script larger than %d bytes", maxScript)
	}
	if !filepath.IsAbs(def.Cwd) {
		return bad("cwd must be an absolute path")
	}
	if fi, err := os.Stat(def.Cwd); err != nil || !fi.IsDir() {
		return bad("cwd %s is not a directory", def.Cwd)
	}
	if def.Stream {
		if def.Emit != "" && def.Emit != proto.WatchEmitLines && def.Emit != proto.WatchEmitJSONL {
			return bad("a stream emits lines or jsonl")
		}
		def.EverySec, def.TimeoutSec = 0, 0
	} else {
		if def.EverySec == 0 {
			def.EverySec = int(DefaultEvery / time.Second)
		}
		if def.TimeoutSec == 0 {
			def.TimeoutSec = int(DefaultTimeout / time.Second)
		}
		if time.Duration(def.EverySec)*time.Second < MinEvery || def.EverySec > 7*86400 {
			return bad("every must be between %s and 7 days", MinEvery)
		}
		if def.TimeoutSec < 1 || time.Duration(def.TimeoutSec)*time.Second > MaxTimeout {
			return bad("timeout must be between 1s and %s", MaxTimeout)
		}
	}
	switch def.Emit {
	case "":
		def.Emit = proto.WatchEmitLines
	case proto.WatchEmitLines, proto.WatchEmitJSONL, proto.WatchEmitChange, proto.WatchEmitExit:
	default:
		return bad("unknown emit %q", def.Emit)
	}
	def.Files = hashFiles(def)
	return def, nil
}

// hashFiles hashes the code files the command names (relative to cwd), so
// an approved source cannot change behind the human's back. Data files, such as
// the log a source follows, are not included: they are meant to change. A program found
// through PATH is not included: package updates replace those.
func hashFiles(def proto.WatchSourceDef) map[string]string {
	out := map[string]string{}
	for i, a := range def.Cmd {
		if a == "" || i == 0 && !strings.Contains(a, "/") {
			continue
		}
		p := a
		if strings.HasPrefix(p, "~/") {
			if h, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(h, p[2:])
			}
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(def.Cwd, p)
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
	if len(out) == 0 {
		return nil
	}
	return out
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

// describe is the text a human approves.
func describe(name, by string, def proto.WatchSourceDef) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s quiere crear la fuente «%s». Se ejecutará sin supervisión, con tus permisos, aunque el agente se cierre.\n\n", by, name)
	fmt.Fprintf(&b, "Comando: %s\nDirectorio: %s\n", visible(quoteArgv(def.Cmd), ""), visible(def.Cwd, ""))
	if def.Stream {
		b.WriteString("Frecuencia: conexión continua\n")
	} else {
		fmt.Fprintf(&b, "Frecuencia: cada %s\n", time.Duration(def.EverySec)*time.Second)
	}
	files := make([]string, 0, len(def.Files))
	for f := range def.Files {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		fmt.Fprintf(&b, "Fichero: %s (sha256 %s)\n", visible(f, ""), def.Files[f][:12])
	}
	if def.Script != "" {
		s := visible(def.Script, "\n\t")
		if len(s) > 3000 {
			fmt.Fprintf(&b, "\nEl script tiene %d bytes y aquí solo ves el principio. Revísalo entero: agentd watch source show %s\n", len(s), name)
			s = clip(s, 3000)
		}
		b.WriteString("\nScript:\n" + s + "\n")
	}
	fmt.Fprintf(&b, "\nHuella: %s. Si cambia algo, se volverá a preguntar.", defHash(def))
	return b.String()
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
