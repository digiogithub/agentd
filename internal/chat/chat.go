// Package chat turns a session's output into chat entries: user prompts,
// agent prose, tool calls with their output, and status notes. Two sources
// feed it: the semantic view's transcript lines (any harness, FromLines) and
// the transcript file a known harness writes (internal/transcript), which the
// daemon prefers when it can read it (plan docs/plans/agentd/chat-transcript_plan.md).
package chat

import (
	"regexp"
	"strings"

	"github.com/digiogithub/agentd/internal/proto"
)

// Kind is the role of a chat entry.
type Kind string

// Entry kinds.
const (
	KindUser      Kind = "user"
	KindAgent     Kind = "agent"
	KindReasoning Kind = "reasoning"
	KindTool      Kind = "tool"
	KindSystem    Kind = "system"
)

// Item is one chat entry.
type Item struct {
	// ID is stable for transcript items (record id, tool call id); screen
	// items have none.
	ID    string `json:"id,omitempty"`
	Kind  Kind   `json:"kind"`
	Title string `json:"title,omitempty"` // tool: the call, its first line ("Bash(go test ./...)")
	Call  string `json:"call,omitempty"`  // tool: the whole call when it spans several lines
	Meta  string `json:"meta,omitempty"`  // tool: "4,1 s", "+42 −7"
	Text  string `json:"text,omitempty"`  // prose (agent: CommonMark), prompt, or the tool's output
	OK    *bool  `json:"ok,omitempty"`    // tool outcome when known
	// Tool is the tool name when the source tells it (transcript items).
	Tool string `json:"tool,omitempty"`
	// Running: a tool call whose result has not arrived yet.
	Running bool `json:"running,omitempty"`
	// Live: taken from the screen while the transcript has not caught up yet.
	Live bool   `json:"live,omitempty"`
	Time string `json:"time,omitempty"` // RFC 3339, transcript items
}

// LineOpts tells FromLines about the session.
type LineOpts struct {
	// HideDialog leaves dialog lines out (the client shows the dialog as a
	// question card).
	HideDialog bool
	// Working: the session's status is working, so the newest tool call may
	// still be writing its output.
	Working bool
}

var (
	userPrefix = []string{"❯ ", "› ", "> "}
	toolMarks  = []string{"● ", "• ", "⏺ ", "✓ ", "✗ ", "✔ ", "✘ "}
	toolCallRe = regexp.MustCompile(`^(?:[A-Z][A-Za-z]+\(.*\)|(?:Edited|Ran|Read|Wrote|Updated|Created|Deleted|Searched|Explored)\b.*|[a-z][\w.-]* .*)$`)
	durationRe = regexp.MustCompile(`\s+(\d+(?:[.,]\d+)?\s?(?:ms|s|min))$`)
	diffRe     = regexp.MustCompile(`\s*\((\+\d+\s*[−-]\d+)\)$`)
	// turnEndRe is the line a harness prints when a turn ends ("✻ Brewed for
	// 8s · done 15:16"): a status note, not agent prose.
	turnEndRe = regexp.MustCompile(`^[✻✶✳✢✽·*] \p{Lu}\p{L}* for \d`)
)

// CodeFence opens and closes the code blocks FromLines writes into agent prose.
const CodeFence = "````"

// boldCall reports whether md (a line's chat markup after its mark) starts
// with a bold name followed by "(" or by nothing: how a harness draws a tool
// call header ("**Bash**(go test ./...", "**Read**" while the call is still
// being written). The header may be the first of several lines.
func boldCall(md string) bool {
	rest, ok := strings.CutPrefix(md, "**")
	if !ok {
		return false
	}
	name, after, ok := strings.Cut(rest, "**")
	return ok && strings.TrimSpace(name) != "" && (after == "" || strings.HasPrefix(after, "("))
}

// FromLines turns view lines into chat entries. Agent prose is built from the
// lines' chat markup (ViewLine.Md, else the text), with a blank line kept as a
// paragraph break; runs of code lines (ViewLine.Code) become fenced code
// blocks. A tool call takes the indented lines under its header: those before
// the output mark (⎿) continue the call, the rest are its output.
//
// Output that lost its indentation (a redraw sampled mid-frame, a wrapped
// line) must not turn into prose: once the transcript has shown marked prose
// (the harness marks every prose paragraph, "● text"), or while the session
// is working, an unmarked line right under a tool call is that call's output.
// The newest tool call of a working session is Running until another entry
// follows it.
func FromLines(lines []proto.ViewLine, o LineOpts) []Item {
	var out []Item
	last := func() *Item {
		if len(out) == 0 {
			return nil
		}
		return &out[len(out)-1]
	}
	blank := false       // a blank line since the last agent text
	inCode := false      // the last agent item ends inside an open code fence
	output := false      // the last tool item has reached its output
	markedProse := false // the harness marks its prose paragraphs
	closeCode := func() {
		if inCode {
			out[len(out)-1].Text += "\n" + CodeFence
			inCode = false
		}
	}
	push := func(it Item) {
		closeCode()
		out = append(out, it)
		blank, output = false, false
	}
	addOutput := func(it *Item, body string) {
		output = true
		if it.Text != "" {
			if blank {
				it.Text += "\n"
			}
			it.Text += "\n"
		}
		it.Text += body
		blank = false
	}
	// addAgent appends one line to agent item it: md is its chat markup, raw
	// its text as code (indentation kept).
	addAgent := func(it *Item, md, raw string, code bool) {
		// An unhighlighted line right under code (a lone brace) is code too.
		if code || (inCode && !blank) {
			switch {
			case !inCode && it.Text == "":
				it.Text = CodeFence + "\n"
			case !inCode:
				it.Text += "\n\n" + CodeFence + "\n"
			case blank:
				it.Text += "\n\n"
			default:
				it.Text += "\n"
			}
			it.Text += raw
			inCode, blank = true, false
			return
		}
		if inCode {
			closeCode()
			blank = true
		}
		switch {
		case it.Text == "":
		case blank:
			it.Text += "\n\n"
		default:
			it.Text += "\n"
		}
		it.Text += md
		blank = false
	}
	for _, l := range lines {
		text := strings.TrimRight(l.Text, " ")
		md := l.Md
		if md == "" {
			md = l.Text
		}
		md = strings.TrimRight(md, " ")
		switch l.Role {
		case "dialog":
			if o.HideDialog {
				continue
			}
		case "gap":
			push(Item{Kind: KindSystem, Text: "…"})
			continue
		case "status":
			if strings.TrimSpace(text) != "" {
				push(Item{Kind: KindSystem, Text: strings.TrimSpace(text)})
			}
			continue
		}
		if strings.TrimSpace(text) == "" {
			blank = true
			continue
		}
		if p, ok := cutAny(text, userPrefix); ok {
			push(Item{Kind: KindUser, Text: p})
			continue
		}
		indented := strings.HasPrefix(text, " ") || strings.HasPrefix(text, "⎿")
		if indented {
			trimmed := strings.TrimSpace(text)
			body := strings.TrimLeft(trimmed, "⎿  ")
			mdBody := strings.TrimLeft(strings.TrimSpace(md), "⎿  ")
			// Agent prose is indented two columns under its mark.
			raw := strings.TrimPrefix(strings.TrimPrefix(text, " "), " ")
			if it := last(); it != nil && it.Kind == KindAgent {
				addAgent(it, mdBody, raw, l.Code)
				continue
			}
			if it := last(); it != nil && it.Kind == KindUser {
				// A prompt of several lines: only its first carries the mark.
				if blank {
					it.Text += "\n"
				}
				it.Text += "\n" + trimmed
				blank = false
				continue
			}
			if it := last(); it != nil && it.Kind == KindTool {
				if !output && !strings.HasPrefix(trimmed, "⎿") {
					// The call goes on: a wrapped path, a multi-line command.
					if it.Call == "" {
						it.Call = it.Title
					}
					it.Call += "\n" + raw
					continue
				}
				addOutput(it, body)
				continue
			}
			push(Item{Kind: KindAgent})
			addAgent(last(), mdBody, raw, l.Code)
			continue
		}
		mark := ""
		for _, m := range toolMarks {
			if strings.HasPrefix(text, m) {
				mark = m
				break
			}
		}
		rest := strings.TrimPrefix(text, mark)
		mdRest := strings.TrimPrefix(md, mark)
		outcome := strings.HasPrefix(mark, "✓") || strings.HasPrefix(mark, "✗") || strings.HasPrefix(mark, "✔") || strings.HasPrefix(mark, "✘")
		if mark != "" && !l.Code && (boldCall(mdRest) || ((toolCallRe.MatchString(rest) || outcome) && len(rest) < 160)) {
			it := Item{Kind: KindTool, Title: rest}
			if m := durationRe.FindStringSubmatch(it.Title); m != nil {
				it.Meta, it.Title = m[1], strings.TrimSpace(strings.TrimSuffix(it.Title, m[0]))
			} else if m := diffRe.FindStringSubmatch(it.Title); m != nil {
				it.Meta, it.Title = strings.ReplaceAll(m[1], "-", "−"), strings.TrimSpace(strings.TrimSuffix(it.Title, m[0]))
			}
			switch {
			case strings.HasPrefix(mark, "✓"), strings.HasPrefix(mark, "✔"):
				ok := true
				it.OK = &ok
			case strings.HasPrefix(mark, "✗"), strings.HasPrefix(mark, "✘"):
				ok := false
				it.OK = &ok
			}
			push(it)
			continue
		}
		if mark == "" && turnEndRe.MatchString(text) {
			push(Item{Kind: KindSystem, Text: text})
			continue
		}
		if mark == "" {
			if it := last(); it != nil && it.Kind == KindTool && (markedProse || o.Working) {
				// Output that lost its indentation.
				addOutput(it, strings.TrimSpace(text))
				continue
			}
			if it := last(); it != nil && it.Kind == KindAgent {
				addAgent(it, mdRest, text, l.Code)
				continue
			}
		} else {
			markedProse = true
		}
		push(Item{Kind: KindAgent})
		addAgent(last(), mdRest, rest, l.Code)
	}
	closeCode()
	if it := last(); o.Working && it != nil && it.Kind == KindTool && it.OK == nil {
		it.Running = true
	}
	return out
}

func cutAny(s string, prefixes []string) (string, bool) {
	for _, p := range prefixes {
		if after, ok := strings.CutPrefix(s, p); ok {
			return strings.TrimSpace(after), true
		}
	}
	return "", false
}
