package acpbridge

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/digiogithub/agentd/internal/acp"
)

// Tool call kinds (ACP ToolKind).
const (
	kindRead    = "read"
	kindEdit    = "edit"
	kindDelete  = "delete"
	kindMove    = "move"
	kindSearch  = "search"
	kindExecute = "execute"
	kindThink   = "think"
	kindFetch   = "fetch"
	kindOther   = "other"
)

// toolKind maps a Claude Code tool name to an ACP tool kind.
func toolKind(name string) string {
	switch name {
	case "Read", "NotebookRead":
		return kindRead
	case "Edit", "MultiEdit", "Write", "NotebookEdit":
		return kindEdit
	case "Bash", "BashOutput", "KillShell", "KillBash", "PowerShell":
		return kindExecute
	case "Grep", "Glob", "LS", "WebSearch", "ToolSearch":
		return kindSearch
	case "WebFetch":
		return kindFetch
	case "Agent", "Task":
		return kindThink
	}
	return kindOther
}

// toolTitle is the one-line title of a call: the command, the path, the
// pattern or the URL when the input has one, else the tool name.
func toolTitle(name string, input map[string]any) string {
	s := func(k string) string {
		v, _ := input[k].(string)
		return strings.TrimSpace(v)
	}
	var arg string
	switch name {
	case "Bash", "PowerShell":
		if d := s("description"); d != "" && s("command") == "" {
			arg = d
		} else {
			arg = s("command")
		}
	case "Read", "Edit", "MultiEdit", "Write":
		arg = s("file_path")
	case "NotebookEdit", "NotebookRead":
		arg = s("notebook_path")
	case "Grep", "Glob":
		arg = s("pattern")
		if p := s("path"); p != "" && arg != "" {
			arg += " in " + p
		}
	case "WebFetch":
		arg = s("url")
	case "WebSearch":
		arg = s("query")
	case "Agent", "Task":
		arg = s("description")
	}
	if i := strings.IndexByte(arg, '\n'); i >= 0 {
		arg = arg[:i] + " …"
	}
	if r := []rune(arg); len(r) > 200 {
		arg = string(r[:199]) + "…"
	}
	if arg == "" {
		return name
	}
	return name + " " + arg
}

// toolLocations lists the file a call touches, when its input names one.
func toolLocations(input map[string]any) []acp.ToolCallLocation {
	for _, k := range []string{"file_path", "notebook_path"} {
		if p, ok := input[k].(string); ok && p != "" {
			return []acp.ToolCallLocation{{Path: p}}
		}
	}
	return nil
}

// planEntries turns a TodoWrite input ({todos: [{content, status,
// activeForm}]}) into ACP plan entries. ok is false when the input has no
// todos list.
func planEntries(input map[string]any) ([]acp.PlanEntry, bool) {
	raw, ok := input["todos"].([]any)
	if !ok {
		return nil, false
	}
	out := make([]acp.PlanEntry, 0, len(raw))
	for _, t := range raw {
		m, _ := t.(map[string]any)
		content, _ := m["content"].(string)
		status, _ := m["status"].(string)
		switch status {
		case acp.PlanInProgress, acp.PlanCompleted:
		default:
			status = acp.PlanPending
		}
		out = append(out, acp.PlanEntry{Content: content, Priority: "medium", Status: status})
	}
	return out, true
}

// promptContent converts an ACP prompt into Anthropic message content
// blocks for a stream-json user message: text as is, images as base64
// image blocks, resource links and embedded resources as text.
func promptContent(blocks []acp.ContentBlock) []map[string]any {
	var out []map[string]any
	for _, b := range blocks {
		switch b.Type {
		case acp.ContentText:
			out = append(out, map[string]any{"type": "text", "text": b.Text})
		case acp.ContentImage:
			if b.Data == "" {
				if b.URI != "" {
					out = append(out, map[string]any{"type": "text", "text": b.URI})
				}
				continue
			}
			out = append(out, map[string]any{"type": "image", "source": map[string]any{
				"type": "base64", "media_type": b.MimeType, "data": b.Data,
			}})
		case acp.ContentResourceLink:
			out = append(out, map[string]any{"type": "text", "text": b.URI})
		case acp.ContentResource:
			var r struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			}
			_ = json.Unmarshal(b.Resource, &r)
			text := r.Text
			if r.URI != "" {
				text = fmt.Sprintf("<context ref=%q>\n%s\n</context>", r.URI, r.Text)
			}
			out = append(out, map[string]any{"type": "text", "text": text})
		}
	}
	if len(out) == 0 {
		out = append(out, map[string]any{"type": "text", "text": ""})
	}
	return out
}

// resultText flattens a tool_result content (a string or a list of blocks)
// to text; image blocks become "[image]".
func resultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "image":
			parts = append(parts, "[image]")
		}
	}
	return strings.Join(parts, "\n")
}

// stopReason maps a result message to an ACP stop reason. ok is false when
// the result is an error the turn must report instead.
func stopReason(subtype, reason string, isError bool) (string, bool) {
	switch subtype {
	case "error_max_turns":
		return acp.StopMaxTurnRequests, true
	case "success", "":
	default:
		return "", false
	}
	if isError {
		return "", false
	}
	switch reason {
	case "max_tokens":
		return acp.StopMaxTokens, true
	case "refusal":
		return acp.StopRefusal, true
	}
	return acp.StopEndTurn, true
}

// isAuthText reports whether a result or error text is Claude Code's
// "not logged in" family (errors reference: "Not logged in · Please run
// /login", "Login expired · Please run /login", "Authentication required").
func isAuthText(s string) bool {
	l := strings.ToLower(s)
	return strings.Contains(l, "/login") || strings.Contains(l, "not logged in") ||
		strings.Contains(l, "authentication required") || strings.Contains(l, "login expired") ||
		strings.Contains(l, "invalid api key")
}
