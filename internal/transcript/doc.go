package transcript

import (
	"encoding/json"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/digiogithub/agentd/internal/chat"
)

// Format is a transcript file format.
type Format string

// Known formats.
const (
	Claude Format = "claude" // Claude Code ~/.claude/projects/<cwd>/<session>.jsonl
	Codex  Format = "codex"  // Codex ~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl
)

// Limits of decoded items.
const (
	MaxItems  = 2000     // oldest items are dropped beyond this
	MaxOutput = 64 << 10 // tool output kept per call (its tail)
	MaxText   = 64 << 10 // prose kept per item
	maxTitle  = 200
)

// Doc is the decoded transcript: chat items in file order, tool results
// attached to their call by id. Not safe for concurrent use.
type Doc struct {
	format Format
	items  []chat.Item
	calls  map[string]int // tool call id -> index in items
	// Rev bumps whenever items change.
	Rev uint64
}

// NewDoc decodes records of format f.
func NewDoc(f Format) *Doc { return &Doc{format: f, calls: map[string]int{}} }

// Format is the doc's format.
func (d *Doc) Format() Format { return d.format }

// Reset drops everything (the file was replaced).
func (d *Doc) Reset() {
	d.items, d.calls = nil, map[string]int{}
	d.Rev++
}

// Items returns a copy of the items.
func (d *Doc) Items() []chat.Item { return append([]chat.Item(nil), d.items...) }

// Len is the number of items.
func (d *Doc) Len() int { return len(d.items) }

// Apply decodes one JSONL record; unknown or malformed records are ignored.
func (d *Doc) Apply(line []byte) {
	switch d.format {
	case Claude:
		d.applyClaude(line)
	case Codex:
		d.applyCodex(line)
	}
}

func (d *Doc) add(it chat.Item) {
	it.Text = capHead(it.Text, MaxText)
	if it.ID != "" && it.Kind == chat.KindTool {
		d.calls[it.ID] = len(d.items)
	}
	d.items = append(d.items, it)
	if over := len(d.items) - MaxItems; over > 0 {
		d.items = append([]chat.Item(nil), d.items[over:]...)
		d.calls = map[string]int{}
		for i, x := range d.items {
			if x.Kind == chat.KindTool && x.ID != "" {
				d.calls[x.ID] = i
			}
		}
	}
	d.Rev++
}

// result attaches output to the call with id; unknown ids are dropped (the
// call is older than the window read).
func (d *Doc) result(id, output string, isErr *bool) {
	i, ok := d.calls[id]
	if !ok {
		return
	}
	it := &d.items[i]
	if it.Text != "" && output != "" {
		it.Text += "\n"
	}
	it.Text = capTail(it.Text+output, MaxOutput)
	it.Running = false
	if isErr != nil {
		ok := !*isErr
		it.OK = &ok
	} else if it.OK == nil {
		ok := true
		it.OK = &ok
	}
	d.Rev++
}

// toolTitle is the one-line header of a call: Name(argument), the argument
// being the most telling field of the input.
func toolTitle(name string, input map[string]any) (title, call string) {
	arg := ""
	for _, k := range []string{"command", "cmd", "file_path", "path", "pattern", "url", "query", "description", "prompt", "notebook_path"} {
		if v, ok := input[k]; ok {
			if s := argString(v); s != "" {
				arg = s
				break
			}
		}
	}
	if arg == "" {
		keys := make([]string, 0, len(input))
		for k := range input {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s, ok := input[k].(string); ok && strings.TrimSpace(s) != "" {
				arg = s
				break
			}
		}
	}
	first, _, multi := strings.Cut(strings.TrimSpace(arg), "\n")
	title = name
	if arg != "" {
		title = name + "(" + capHead(first, maxTitle) + ")"
	}
	if multi {
		call = name + "(" + capHead(arg, MaxText) + ")"
	}
	return title, call
}

func argString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		parts := make([]string, 0, len(x))
		for _, p := range x {
			if s, ok := p.(string); ok {
				parts = append(parts, s)
			}
		}
		// ["bash", "-lc", "go test"] -> the script.
		if len(parts) == 3 && (parts[1] == "-lc" || parts[1] == "-c") {
			return parts[2]
		}
		return strings.Join(parts, " ")
	}
	return ""
}

// parseArgs decodes a JSON object given as a string (Codex function_call
// arguments); anything else is an empty map.
func parseArgs(s string) map[string]any {
	var m map[string]any
	if json.Unmarshal([]byte(s), &m) != nil {
		return map[string]any{}
	}
	return m
}

func capHead(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}

func capTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	for len(s) > 0 && !utf8.RuneStart(s[0]) {
		s = s[1:]
	}
	return "…" + s
}
