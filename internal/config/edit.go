package config

// Text editing of config.toml for ops config_get / config_set: only the
// [relay], [push] and [team.<name>] tables are rewritten; everything else in
// the file (other tables, comments, layout) is kept byte for byte, and inside
// a managed table only the values of the keys this editor owns change (their
// lines' comments, the other lines and unknown keys are kept). No TOML writer
// library: the file is split into tables and statements with a small lexer
// that knows strings, comments and multi-line arrays, and the result is checked twice before it replaces the old
// file: every other key decodes exactly as before, and the managed tables
// read back (through Load) as intended.

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// ErrUnmanageable marks a file whose managed tables cannot be rewritten
// safely as text (keys defined outside their table, sub-tables, a rewrite that
// would change other settings): the user has to edit it by hand.
var ErrUnmanageable = errors.New("config: managed tables cannot be rewritten safely")

// TableEdit names the managed tables to replace; nil / missing = untouched.
// Relay is written as given (an inline join_token included when non-empty);
// Push and Teams entries are written with their zero values omitted.
type TableEdit struct {
	Relay *RelayConfig
	Push  *PushConfig
	Teams map[string]TeamConfig
	// Delivery replaces [delivery] (zero values and defaults omitted).
	Delivery *DeliveryConfig
}

// Empty reports whether the edit changes nothing.
func (e TableEdit) Empty() bool {
	return e.Relay == nil && e.Push == nil && len(e.Teams) == 0 && e.Delivery == nil
}

// tomlHeader is one table header line of a TOML document.
type tomlHeader struct {
	start int      // offset of the line start
	keys  []string // dotted key, unquoted
	array bool     // [[...]]
}

// scanHeaders returns the table headers of doc in order. A header is a line
// whose first non-blank byte is '[' outside any string, comment, array or
// inline table.
func scanHeaders(doc []byte) ([]tomlHeader, error) {
	var out []tomlHeader
	depth := 0 // [] and {} nesting of values
	lineStart := true
	i := 0
	n := len(doc)
	for i < n {
		c := doc[i]
		if lineStart && depth == 0 {
			// Skip leading blanks and look for a header.
			j := i
			for j < n && (doc[j] == ' ' || doc[j] == '\t') {
				j++
			}
			if j < n && doc[j] == '[' {
				h, end, err := parseHeader(doc, i, j)
				if err != nil {
					return nil, err
				}
				out = append(out, h)
				i = end
				lineStart = false
				continue
			}
		}
		lineStart = false
		switch {
		case c == '\n':
			lineStart = true
			i++
		case c == '#':
			for i < n && doc[i] != '\n' {
				i++
			}
		case bytes.HasPrefix(doc[i:], []byte(`"""`)):
			end := bytes.Index(doc[i+3:], []byte(`"""`))
			for end >= 0 && escaped(doc[i+3:], end) {
				next := bytes.Index(doc[i+3+end+1:], []byte(`"""`))
				if next < 0 {
					end = -1
					break
				}
				end = end + 1 + next
			}
			if end < 0 {
				return nil, errors.New("unterminated multi-line string")
			}
			i += 3 + end + 3
			for i < n && doc[i] == '"' { // up to two quotes may close the content
				i++
			}
		case bytes.HasPrefix(doc[i:], []byte(`'''`)):
			end := bytes.Index(doc[i+3:], []byte(`'''`))
			if end < 0 {
				return nil, errors.New("unterminated multi-line literal string")
			}
			i += 3 + end + 3
			for i < n && doc[i] == '\'' {
				i++
			}
		case c == '"':
			j := i + 1
			for j < n && doc[j] != '"' && doc[j] != '\n' {
				if doc[j] == '\\' {
					j++
				}
				j++
			}
			if j >= n || doc[j] != '"' {
				return nil, errors.New("unterminated string")
			}
			i = j + 1
		case c == '\'':
			j := bytes.IndexAny(doc[i+1:], "'\n")
			if j < 0 || doc[i+1+j] != '\'' {
				return nil, errors.New("unterminated literal string")
			}
			i += j + 2
		case c == '[' || c == '{':
			depth++
			i++
		case c == ']' || c == '}':
			if depth > 0 {
				depth--
			}
			i++
		default:
			i++
		}
	}
	return out, nil
}

// escaped reports whether the byte at off of s is preceded by an odd number
// of backslashes.
func escaped(s []byte, off int) bool {
	k := 0
	for off-1-k >= 0 && s[off-1-k] == '\\' {
		k++
	}
	return k%2 == 1
}

// parseHeader parses the header at doc[j] ('[') of the line starting at
// lineStart and returns it with the offset just past its line.
func parseHeader(doc []byte, lineStart, j int) (tomlHeader, int, error) {
	h := tomlHeader{start: lineStart}
	k := j + 1
	if k < len(doc) && doc[k] == '[' {
		h.array = true
		k++
	}
	var keys []string
	var cur strings.Builder
	have := false
	for {
		for k < len(doc) && (doc[k] == ' ' || doc[k] == '\t') {
			k++
		}
		if k >= len(doc) || doc[k] == '\n' {
			return h, 0, errors.New("unterminated table header")
		}
		switch c := doc[k]; {
		case c == '"':
			e := k + 1
			for e < len(doc) && doc[e] != '"' && doc[e] != '\n' {
				if doc[e] == '\\' {
					e++
				}
				e++
			}
			if e >= len(doc) || doc[e] != '"' {
				return h, 0, errors.New("bad quoted key in table header")
			}
			s, err := strconv.Unquote(string(doc[k : e+1]))
			if err != nil {
				s = string(doc[k+1 : e])
			}
			cur.WriteString(s)
			have = true
			k = e + 1
		case c == '\'':
			e := bytes.IndexAny(doc[k+1:], "'\n")
			if e < 0 || doc[k+1+e] != '\'' {
				return h, 0, errors.New("bad literal key in table header")
			}
			cur.Write(doc[k+1 : k+1+e])
			have = true
			k += e + 2
		case c == '.':
			if !have {
				return h, 0, errors.New("empty key in table header")
			}
			keys = append(keys, cur.String())
			cur.Reset()
			have = false
			k++
		case c == ']':
			if !have {
				return h, 0, errors.New("empty key in table header")
			}
			keys = append(keys, cur.String())
			k++
			if h.array {
				if k >= len(doc) || doc[k] != ']' {
					return h, 0, errors.New("bad array table header")
				}
				k++
			}
			h.keys = keys
			for k < len(doc) && doc[k] != '\n' {
				k++
			}
			if k < len(doc) {
				k++
			}
			return h, k, nil
		default:
			e := k
			for e < len(doc) && isBareKeyByte(doc[e]) {
				e++
			}
			if e == k {
				return h, 0, fmt.Errorf("unexpected %q in table header", c)
			}
			cur.Write(doc[k:e])
			have = true
			k = e
		}
	}
}

func isBareKeyByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// block is the byte range of one table: its header line through the line
// before the next header.
type block struct {
	h          tomlHeader
	start, end int
}

func splitBlocks(doc []byte, hs []tomlHeader) []block {
	out := make([]block, len(hs))
	for i, h := range hs {
		end := len(doc)
		if i+1 < len(hs) {
			end = hs[i+1].start
		}
		out[i] = block{h: h, start: h.start, end: end}
	}
	return out
}

// RewriteTables returns doc with the tables named by e replaced (appended at
// the end when missing). It refuses a document whose managed keys are defined
// outside their own table header (dotted keys, inline tables), and checks
// that every key outside the edited tables decodes exactly as before.
func RewriteTables(doc []byte, e TableEdit) ([]byte, error) {
	var oldMap map[string]any
	if _, err := toml.Decode(string(doc), &oldMap); err != nil {
		return nil, fmt.Errorf("%w: current file is not valid TOML: %v", ErrUnmanageable, err)
	}
	hs, err := scanHeaders(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot split the current file into tables: %v", ErrUnmanageable, err)
	}
	blocks := splitBlocks(doc, hs)

	type repl struct {
		keys []string
		spec tableSpec
	}
	var repls []repl
	if e.Relay != nil {
		repls = append(repls, repl{[]string{"relay"}, relaySpec(*e.Relay)})
	}
	if e.Push != nil {
		repls = append(repls, repl{[]string{"push"}, pushSpec(*e.Push)})
	}
	if e.Delivery != nil {
		repls = append(repls, repl{[]string{"delivery"}, deliverySpec(*e.Delivery)})
	}
	names := make([]string, 0, len(e.Teams))
	for n := range e.Teams {
		if err := validTeamName(n); err != nil {
			return nil, fmt.Errorf("team: %w", err)
		}
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		repls = append(repls, repl{[]string{"team", n}, teamSpec(n, e.Teams[n])})
	}

	// Locate each edited table; a sub-table or array of one of them is not
	// something this editor writes.
	idx := make([]int, len(repls))
	for ri, r := range repls {
		idx[ri] = -1
		for bi, b := range blocks {
			if slices.Equal(b.h.keys, r.keys) && !b.h.array {
				idx[ri] = bi
				continue
			}
			if len(b.h.keys) > len(r.keys) && slices.Equal(b.h.keys[:len(r.keys)], r.keys) || b.h.array && slices.Equal(b.h.keys, r.keys) {
				return nil, fmt.Errorf("%w: [%s] has a sub-table or array table; edit the file by hand", ErrUnmanageable, strings.Join(r.keys, "."))
			}
		}
	}

	// Keys of an edited table defined elsewhere (dotted keys, inline tables)
	// would survive the rewrite or clash with it: refuse.
	var rest []byte
	cut := map[int]bool{}
	for _, bi := range idx {
		if bi >= 0 {
			cut[bi] = true
		}
	}
	last := 0
	for bi, b := range blocks {
		if cut[bi] {
			rest = append(rest, doc[last:b.start]...)
			last = b.end
		}
	}
	rest = append(rest, doc[last:]...)
	var restMap map[string]any
	if _, err := toml.Decode(string(rest), &restMap); err != nil {
		return nil, fmt.Errorf("%w: managed tables are not self-contained (%v); edit the file by hand", ErrUnmanageable, err)
	}
	for _, r := range repls {
		if hasPath(restMap, r.keys) {
			return nil, fmt.Errorf("%w: keys of [%s] are defined outside its table (dotted keys or an inline table); move them under a [%s] header first",
				ErrUnmanageable, strings.Join(r.keys, "."), strings.Join(r.keys, "."))
		}
	}

	// Build the new document: existing tables are merged in place (comments
	// kept), missing ones appended.
	var out bytes.Buffer
	last = 0
	byBlock := map[int]tableSpec{}
	var appendText []string
	for ri, r := range repls {
		if idx[ri] >= 0 {
			byBlock[idx[ri]] = r.spec
		} else {
			appendText = append(appendText, r.spec.text())
		}
	}
	for bi, b := range blocks {
		spec, ok := byBlock[bi]
		if !ok {
			continue
		}
		bodyStart := b.end
		if nl := bytes.IndexByte(doc[b.start:b.end], '\n'); nl >= 0 {
			bodyStart = b.start + nl + 1
		}
		body, err := mergeTable(doc, bodyStart, b.end, spec)
		if err != nil {
			return nil, fmt.Errorf("%w: [%s]: %v; edit the file by hand", ErrUnmanageable, strings.Join(b.h.keys, "."), err)
		}
		out.Write(doc[last:bodyStart])
		if bodyStart == b.end && b.end > 0 && doc[b.end-1] != '\n' {
			out.WriteByte('\n') // header on the last line without a newline
		}
		out.Write(body)
		last = b.end
	}
	out.Write(doc[last:])
	for _, t := range appendText {
		cur := out.Bytes()
		if len(cur) > 0 && cur[len(cur)-1] != '\n' {
			out.WriteByte('\n')
		}
		if out.Len() > 0 && !bytes.HasSuffix(out.Bytes(), []byte("\n\n")) {
			out.WriteByte('\n')
		}
		out.WriteString(t)
	}
	newDoc := out.Bytes()

	// Everything outside the edited tables must decode as before.
	var newMap map[string]any
	if _, err := toml.Decode(string(newDoc), &newMap); err != nil {
		return nil, fmt.Errorf("%w: rewritten file is not valid TOML: %v", ErrUnmanageable, err)
	}
	for _, r := range repls {
		dropPath(oldMap, r.keys)
		dropPath(newMap, r.keys)
	}
	if !reflect.DeepEqual(oldMap, newMap) {
		return nil, fmt.Errorf("%w: rewriting the managed tables would change other settings; edit the file by hand", ErrUnmanageable)
	}
	return newDoc, nil
}

func hasPath(m map[string]any, keys []string) bool {
	cur := m
	for i, k := range keys {
		v, ok := cur[k]
		if !ok {
			return false
		}
		if i == len(keys)-1 {
			return true
		}
		next, ok := v.(map[string]any)
		if !ok {
			return true // a value where a table should be
		}
		cur = next
	}
	return false
}

// dropPath deletes keys from m, then every parent table it leaves empty.
func dropPath(m map[string]any, keys []string) {
	if len(keys) == 0 || m == nil {
		return
	}
	if len(keys) == 1 {
		delete(m, keys[0])
		return
	}
	next, ok := m[keys[0]].(map[string]any)
	if !ok {
		return
	}
	dropPath(next, keys[1:])
	if len(next) == 0 {
		delete(m, keys[0])
	}
}

// tomlString quotes s as a TOML basic string.
func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func tomlStrings(v []string) string {
	q := make([]string, len(v))
	for i, s := range v {
		q[i] = tomlString(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// tomlKey quotes a key when it is not a bare key.
func tomlKey(k string) string {
	for i := 0; i < len(k); i++ {
		if !isBareKeyByte(k[i]) {
			return tomlString(k)
		}
	}
	if k == "" {
		return `""`
	}
	return k
}

// kv is one key = value line of a managed table; val is TOML text.
type kv struct{ key, val string }

// tableSpec is the generated content of one managed table: its header, the
// keys this editor owns (any other key in the table is left alone), the
// wanted key/values and the values that equal the defaults (a key absent from
// the file whose wanted value is its default is not added).
type tableSpec struct {
	header   string
	known    []string
	pairs    []kv
	defaults map[string]string
	always   map[string]bool // written even when equal to the default
}

func (t tableSpec) text() string {
	var b strings.Builder
	b.WriteString(t.header + "\n")
	for _, p := range t.pairs {
		if !t.always[p.key] && t.defaults[p.key] == p.val {
			continue
		}
		fmt.Fprintf(&b, "%s = %s\n", p.key, p.val)
	}
	return b.String()
}

type pairWriter struct{ out []kv }

func (w *pairWriter) str(k, v string) {
	if v != "" {
		w.out = append(w.out, kv{k, tomlString(v)})
	}
}
func (w *pairWriter) boolean(k string, v bool) { w.out = append(w.out, kv{k, fmt.Sprintf("%t", v)}) }
func (w *pairWriter) dur(k string, d Duration) {
	if d != 0 {
		w.str(k, time.Duration(d).String())
	}
}
func (w *pairWriter) strs(k string, v []string) {
	if len(v) > 0 {
		w.out = append(w.out, kv{k, tomlStrings(v)})
	}
}

func pairMap(ps []kv) map[string]string {
	m := make(map[string]string, len(ps))
	for _, p := range ps {
		m[p.key] = p.val
	}
	return m
}

var (
	relayKeys    = []string{"enabled", "url", "label", "join_token", "join_token_env", "join_token_file", "max_scope", "max_devices"}
	pushKeys     = []string{"enabled", "credentials_file", "on", "include_preview", "debounce", "host_label", "android_mode"}
	deliveryKeys = []string{"mode", "on_message", "spawn_max", "sessions"}
	teamKeys     = []string{"enabled", "delivery", "outbound", "digest_interval", "secret_patterns"}
)

func relayPairs(r RelayConfig) []kv {
	var w pairWriter
	w.boolean("enabled", r.Enabled)
	w.str("url", r.URL)
	w.str("label", r.Label)
	w.str("join_token", r.JoinToken)
	w.str("join_token_env", r.JoinTokenEnv)
	w.str("join_token_file", r.JoinTokenFile)
	w.str("max_scope", r.MaxScope)
	if r.MaxDevices > 0 {
		w.out = append(w.out, kv{"max_devices", fmt.Sprintf("%d", r.MaxDevices)})
	}
	return w.out
}

func relaySpec(r RelayConfig) tableSpec {
	return tableSpec{header: "[relay]", known: relayKeys, pairs: relayPairs(r), always: map[string]bool{"enabled": true}}
}

func pushPairs(p PushConfig) []kv {
	var w pairWriter
	w.boolean("enabled", p.Enabled)
	w.str("credentials_file", p.CredentialsFile)
	w.strs("on", p.On)
	w.boolean("include_preview", p.IncludePreview)
	w.dur("debounce", p.Debounce)
	w.str("host_label", p.HostLabel)
	w.str("android_mode", p.AndroidMode)
	return w.out
}

func pushSpec(p PushConfig) tableSpec {
	var d PushConfig
	d.applyDefaults()
	return tableSpec{header: "[push]", known: pushKeys, pairs: pushPairs(p), defaults: pairMap(pushPairs(d)), always: map[string]bool{"enabled": true}}
}

func deliveryPairs(d DeliveryConfig) []kv {
	var w pairWriter
	w.str("mode", d.Mode)
	w.str("on_message", d.OnMessage)
	if d.SpawnMax > 0 {
		w.out = append(w.out, kv{"spawn_max", fmt.Sprintf("%d", d.SpawnMax)})
	}
	w.strs("sessions", d.Sessions)
	return w.out
}

func deliverySpec(d DeliveryConfig) tableSpec {
	var def DeliveryConfig
	def.applyDefaults()
	return tableSpec{header: "[delivery]", known: deliveryKeys, pairs: deliveryPairs(d), defaults: pairMap(deliveryPairs(def))}
}

func teamPairs(t TeamConfig) []kv {
	var w pairWriter
	if t.Enabled != nil {
		w.boolean("enabled", *t.Enabled)
	}
	w.str("delivery", t.Delivery)
	w.str("outbound", t.Outbound)
	w.dur("digest_interval", t.DigestInterval)
	w.strs("secret_patterns", t.SecretPatterns)
	return w.out
}

func teamSpec(name string, t TeamConfig) tableSpec {
	var d TeamConfig
	d.applyDefaults()
	return tableSpec{header: "[team." + tomlKey(name) + "]", known: teamKeys, pairs: teamPairs(t), defaults: pairMap(teamPairs(d)), always: map[string]bool{"enabled": true}}
}

// stmt is one key = value statement inside a table body: the byte ranges of
// the whole statement (line start through its newline), of the value text and
// of the key as written.
type stmt struct {
	key              string // unquoted key ("" for dotted or unparsable keys)
	start, end       int
	valStart, valEnd int
}

// scanStatements returns the key/value statements of doc[from:to] (a table
// body: no headers inside). Comments and blank lines are not statements.
func scanStatements(doc []byte, from, to int) ([]stmt, error) {
	var out []stmt
	i := from
	for i < to {
		ls := i
		j := i
		for j < to && (doc[j] == ' ' || doc[j] == '\t') {
			j++
		}
		if j >= to || doc[j] == '\n' || doc[j] == '\r' || doc[j] == '#' {
			nl := bytes.IndexByte(doc[j:to], '\n')
			if nl < 0 {
				i = to
			} else {
				i = j + nl + 1
			}
			continue
		}
		eq := -1
		k := j
		for k < to && doc[k] != '\n' {
			if doc[k] == '"' || doc[k] == '\'' {
				q := doc[k]
				k++
				for k < to && doc[k] != q && doc[k] != '\n' {
					if q == '"' && doc[k] == '\\' {
						k++
					}
					k++
				}
			} else if doc[k] == '=' {
				eq = k
				break
			}
			k++
		}
		if eq < 0 {
			return nil, errors.New("line without '=' in a managed table")
		}
		key := strings.TrimSpace(string(doc[j:eq]))
		if len(key) >= 2 && (key[0] == '"' && key[len(key)-1] == '"' || key[0] == '\'' && key[len(key)-1] == '\'') {
			key = key[1 : len(key)-1]
		} else if strings.ContainsAny(key, ". \t") {
			key = ""
		}
		v := eq + 1
		for v < to && (doc[v] == ' ' || doc[v] == '\t') {
			v++
		}
		vEnd, lineEnd, err := scanValue(doc, v, to)
		if err != nil {
			return nil, err
		}
		out = append(out, stmt{key: key, start: ls, end: lineEnd, valStart: v, valEnd: vEnd})
		i = lineEnd
	}
	return out, nil
}

// scanValue returns the end of the value starting at v (trailing blanks
// trimmed, before any comment) and the offset just past its last line.
func scanValue(doc []byte, v, to int) (int, int, error) {
	depth := 0
	i := v
	lastNonBlank := v
	for i < to {
		c := doc[i]
		switch {
		case c == '\n':
			if depth == 0 {
				return lastNonBlank, i + 1, nil
			}
			i++
			continue
		case c == '#':
			nl := bytes.IndexByte(doc[i:to], '\n')
			if depth == 0 {
				if nl < 0 {
					return lastNonBlank, to, nil
				}
				return lastNonBlank, i + nl + 1, nil
			}
			if nl < 0 {
				return 0, 0, errors.New("unterminated array")
			}
			i += nl
			continue
		case bytes.HasPrefix(doc[i:], []byte(`"""`)) || bytes.HasPrefix(doc[i:], []byte(`'''`)):
			q := doc[i : i+3]
			end := bytes.Index(doc[i+3:to], q)
			for end >= 0 && q[0] == '"' && escaped(doc[i+3:], end) {
				next := bytes.Index(doc[i+3+end+1:to], q)
				if next < 0 {
					end = -1
					break
				}
				end = end + 1 + next
			}
			if end < 0 {
				return 0, 0, errors.New("unterminated multi-line string")
			}
			i += 3 + end + 3
			for i < to && doc[i] == q[0] {
				i++
			}
		case c == '"':
			j := i + 1
			for j < to && doc[j] != '"' && doc[j] != '\n' {
				if doc[j] == '\\' {
					j++
				}
				j++
			}
			if j >= to || doc[j] != '"' {
				return 0, 0, errors.New("unterminated string")
			}
			i = j + 1
		case c == '\'':
			j := bytes.IndexAny(doc[i+1:to], "'\n")
			if j < 0 || doc[i+1+j] != '\'' {
				return 0, 0, errors.New("unterminated literal string")
			}
			i += j + 2
		case c == '[' || c == '{':
			depth++
			i++
		case c == ']' || c == '}':
			if depth > 0 {
				depth--
			}
			i++
		default:
			i++
		}
		if c != ' ' && c != '\t' && c != '\r' {
			lastNonBlank = i
		}
	}
	if depth != 0 {
		return 0, 0, errors.New("unterminated array or inline table")
	}
	return lastNonBlank, to, nil
}

// sameValue reports whether two TOML value texts decode to the same value.
func sameValue(a, b string) bool {
	if a == b {
		return true
	}
	var ma, mb map[string]any
	if _, err := toml.Decode("v = "+a, &ma); err != nil {
		return false
	}
	if _, err := toml.Decode("v = "+b, &mb); err != nil {
		return false
	}
	return reflect.DeepEqual(ma, mb)
}

// mergeTable rewrites the body doc[bodyStart:bodyEnd] of an existing table in
// place: owned keys get their new value (the line's indentation, key spelling,
// spacing and trailing comment kept; an unchanged value keeps its exact text),
// owned keys no longer wanted are removed (their line only: comments around
// them stay), new keys are added after the last statement. Comments, blank
// lines and keys this editor does not own are kept byte for byte.
func mergeTable(doc []byte, bodyStart, bodyEnd int, t tableSpec) ([]byte, error) {
	sts, err := scanStatements(doc, bodyStart, bodyEnd)
	if err != nil {
		return nil, err
	}
	known := map[string]bool{}
	for _, k := range t.known {
		known[k] = true
	}
	want := pairMap(t.pairs)
	seen := map[string]bool{}
	var out bytes.Buffer
	last := bodyStart
	insertAt := bodyStart
	for _, st := range sts {
		insertAt = st.end
		if st.key == "" || !known[st.key] {
			continue
		}
		if seen[st.key] {
			return nil, fmt.Errorf("key %q is defined twice", st.key)
		}
		seen[st.key] = true
		out.Write(doc[last:st.start])
		last = st.end
		val, ok := want[st.key]
		switch {
		case !ok:
			// Removed: drop the statement.
		case sameValue(string(doc[st.valStart:st.valEnd]), val):
			out.Write(doc[st.start:st.end])
		default:
			out.Write(doc[st.start:st.valStart])
			out.WriteString(val)
			out.Write(doc[st.valEnd:st.end])
		}
	}
	// New keys go after the last statement (before trailing comments).
	var add strings.Builder
	for _, p := range t.pairs {
		if seen[p.key] || (!t.always[p.key] && t.defaults[p.key] == p.val) {
			continue
		}
		fmt.Fprintf(&add, "%s = %s\n", p.key, p.val)
	}
	if insertAt < last {
		insertAt = last
	}
	out.Write(doc[last:insertAt])
	if add.Len() > 0 {
		if insertAt > 0 && doc[insertAt-1] != '\n' {
			out.WriteByte('\n')
		}
		out.WriteString(add.String())
	}
	out.Write(doc[insertAt:bodyEnd])
	return out.Bytes(), nil
}

// SameRelay reports whether two [relay] tables hold the same settings.
func SameRelay(a, b RelayConfig) bool { return a == b }

// SamePush compares two [push] tables after defaults.
func SamePush(a, b PushConfig) bool {
	a.applyDefaults()
	b.applyDefaults()
	return a.Enabled == b.Enabled && a.CredentialsFile == b.CredentialsFile && slices.Equal(a.On, b.On) &&
		a.IncludePreview == b.IncludePreview && a.Debounce == b.Debounce && a.HostLabel == b.HostLabel &&
		a.AndroidMode == b.AndroidMode
}

// SameTeam compares two [team.<name>] tables after defaults.
func SameTeam(a, b TeamConfig) bool {
	a.applyDefaults()
	b.applyDefaults()
	return *a.Enabled == *b.Enabled && a.Delivery == b.Delivery && a.Outbound == b.Outbound &&
		a.DigestInterval == b.DigestInterval && slices.Equal(a.SecretPatterns, b.SecretPatterns)
}

// SameTeams compares two sets of [team.<name>] tables (nil = none).
func SameTeams(a, b map[string]TeamConfig) bool {
	if len(a) != len(b) {
		return false
	}
	for n, ta := range a {
		tb, ok := b[n]
		if !ok || !SameTeam(ta, tb) {
			return false
		}
	}
	return true
}

// Validate checks the tables of e with the rules of Load.
func (e TableEdit) Validate() error {
	if e.Relay != nil {
		if err := e.Relay.validate(); err != nil {
			return err
		}
	}
	if e.Push != nil {
		p := *e.Push
		p.On = slices.Clone(p.On)
		p.applyDefaults()
		if err := p.validate(); err != nil {
			return err
		}
		if _, err := p.CredentialsPath(); err != nil {
			return err
		}
	}
	if e.Delivery != nil {
		if err := e.Delivery.validate(); err != nil {
			return err
		}
	}
	for n, t := range e.Teams {
		if err := validTeamName(n); err != nil {
			return fmt.Errorf("team: %w", err)
		}
		t.applyDefaults()
		if err := t.validate(); err != nil {
			return fmt.Errorf("team.%s: %w", n, err)
		}
	}
	return nil
}

// EditFile rewrites the tables named by e in the config file at path (see
// RewriteTables), after checking that the result loads and that the edited
// tables read back as given. The previous file is copied to path+".bak"
// (0600) first; the new file replaces the old one with a rename and keeps its
// mode (0600 for a new file; a missing directory is created 0700). It returns
// the backup path ("" when there was no file) and the loaded new config.
func EditFile(path string, e TableEdit) (string, *Config, error) {
	if !filepath.IsAbs(path) {
		return "", nil, fmt.Errorf("config: path %q is not absolute", path)
	}
	if err := e.Validate(); err != nil {
		return "", nil, err
	}
	old, err := os.ReadFile(path)
	existed := err == nil
	mode := fs.FileMode(0o600)
	switch {
	case err == nil:
		fi, serr := os.Lstat(path)
		if serr != nil {
			return "", nil, serr
		}
		if !fi.Mode().IsRegular() {
			return "", nil, fmt.Errorf("config: %s is not a regular file", path)
		}
		mode = fi.Mode().Perm()
	case errors.Is(err, fs.ErrNotExist):
		old = nil
	default:
		return "", nil, err
	}
	newDoc, err := RewriteTables(old, e)
	if err != nil {
		return "", nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	tmp, err := os.CreateTemp(dir, ".config.toml.new-*")
	if err != nil {
		return "", nil, err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return "", nil, err
	}
	if _, err := tmp.Write(newDoc); err != nil {
		_ = tmp.Close()
		return "", nil, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", nil, err
	}
	if err := tmp.Close(); err != nil {
		return "", nil, err
	}
	cfg, err := Load(tmpName)
	if err != nil {
		return "", nil, fmt.Errorf("%w: the rewritten file does not load: %v", ErrUnmanageable, err)
	}
	if err := checkReadBack(cfg, e); err != nil {
		return "", nil, err
	}
	backup := ""
	if existed {
		backup = path + ".bak"
		if err := WritePrivateFile(backup, old); err != nil {
			return "", nil, fmt.Errorf("config: write backup: %w", err)
		}
	}
	if err := os.Rename(tmpName, path); err != nil {
		return "", nil, err
	}
	cfg.Path = path
	return backup, cfg, nil
}

func checkReadBack(cfg *Config, e TableEdit) error {
	bad := func(t string) error {
		return fmt.Errorf("%w: [%s] does not read back as written; edit the file by hand", ErrUnmanageable, t)
	}
	if e.Relay != nil && !SameRelay(cfg.Relay, *e.Relay) {
		return bad("relay")
	}
	if e.Push != nil && !SamePush(cfg.Push, *e.Push) {
		return bad("push")
	}
	if e.Delivery != nil && !SameDelivery(cfg.Delivery, *e.Delivery) {
		return bad("delivery")
	}
	for n, t := range e.Teams {
		got, ok := cfg.Team[n]
		if !ok || !SameTeam(got, t) {
			return bad("team." + n)
		}
	}
	return nil
}

// WritePrivateFile writes data to path with mode 0600 through an exclusive
// temp file in the same directory and a rename (the directory is created
// 0700 when missing). An existing path that is not a regular file (a
// symlink, a directory) is refused.
func WritePrivateFile(path string, data []byte) error {
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*") // O_EXCL, 0600
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// CheckJoinTokenFile reports whether a join_token_file can be used (regular
// file owned by the user, no group/other bits, not empty). The error never
// carries the token.
func CheckJoinTokenFile(path string) error {
	_, err := readTokenFile(path)
	return err
}

// ExpandHome expands a leading "~/" (or "~") of p.
func ExpandHome(p string) (string, error) { return expandHomePath(p) }

// PushReasons lists the accepted reasons of [push] on.
func PushReasons() []string {
	return []string{"question", "permission", "waiting", "blocked", "exited", "turn_done",
		"team_ask", "team_confirm", "team_group_request", "team_lease", "team_direct", "approval"}
}

// WithDefaults returns t with the defaults Load applies.
func (t TeamConfig) WithDefaults() TeamConfig {
	t.applyDefaults()
	return t
}
