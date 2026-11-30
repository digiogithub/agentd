package transcript

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/digiogithub/agentd/internal/chat"
)

type codexRecord struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

type codexPayload struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Role      string          `json:"role"`
	Content   []codexContent  `json:"content"`
	Summary   []codexContent  `json:"summary"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"` // a JSON string (function_call) or an object
	Input     string          `json:"input"`
	CallID    string          `json:"call_id"`
	Output    json.RawMessage `json:"output"`
	Action    *struct {
		Type    string   `json:"type"`
		Command []string `json:"command"`
		Query   string   `json:"query"`
	} `json:"action"`
}

type codexContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

var exitCodeRe = regexp.MustCompile(`(?m)^(?:Process exited with code|Exit code:) (-?\d+)$`)

func (d *Doc) applyCodex(line []byte) {
	var r codexRecord
	if json.Unmarshal(line, &r) != nil {
		return
	}
	if r.Type == "compacted" {
		d.add(chat.Item{Kind: chat.KindSystem, Text: "Context compacted", Time: r.Timestamp})
		return
	}
	if r.Type != "response_item" {
		return
	}
	var p codexPayload
	if json.Unmarshal(r.Payload, &p) != nil {
		return
	}
	ts := r.Timestamp
	switch p.Type {
	case "message":
		text := joinContent(p.Content)
		switch p.Role {
		case "user":
			// Context Codex adds as user turns: <environment_context>, AGENTS.md.
			if t := strings.TrimSpace(text); t != "" && !injectedRe.MatchString(t) && !strings.HasPrefix(t, "# AGENTS.md") {
				d.add(chat.Item{ID: p.ID, Kind: chat.KindUser, Text: t, Time: ts})
			}
		case "assistant":
			if t := strings.TrimSpace(text); t != "" {
				d.add(chat.Item{ID: p.ID, Kind: chat.KindAgent, Text: t, Time: ts})
			}
		}
	case "reasoning":
		if t := strings.TrimSpace(joinContent(p.Summary)); t != "" {
			d.add(chat.Item{ID: p.ID, Kind: chat.KindReasoning, Text: t, Time: ts})
		}
	case "function_call", "tool_search_call":
		var args map[string]any
		var s string
		if json.Unmarshal(p.Arguments, &s) == nil {
			args = parseArgs(s)
		} else if json.Unmarshal(p.Arguments, &args) != nil {
			args = map[string]any{}
		}
		name := p.Name
		if name == "" {
			name = strings.TrimSuffix(p.Type, "_call")
		}
		d.codexCall(p.CallID, name, args, ts)
	case "custom_tool_call":
		d.codexCall(p.CallID, p.Name, map[string]any{"input": p.Input}, ts)
	case "local_shell_call":
		args := map[string]any{}
		if p.Action != nil {
			cmd := make([]any, len(p.Action.Command))
			for i, c := range p.Action.Command {
				cmd[i] = c
			}
			args["command"] = cmd
		}
		d.codexCall(p.CallID, "shell", args, ts)
	case "web_search_call":
		q := ""
		if p.Action != nil {
			q = p.Action.Query
		}
		ok := true
		d.add(chat.Item{Kind: chat.KindTool, Tool: "web_search", Title: "web_search(" + capHead(q, maxTitle) + ")", OK: &ok, Time: ts})
	case "function_call_output", "custom_tool_call_output", "local_shell_call_output":
		d.codexOutput(p.CallID, p.Output)
	case "tool_search_output":
		d.result(p.CallID, "", nil)
	}
}

func (d *Doc) codexCall(id, name string, args map[string]any, ts string) {
	if id == "" {
		return
	}
	title, call := toolTitle(name, args)
	if in, ok := args["input"].(string); ok && len(args) == 1 {
		// apply_patch and friends: the input is the body, the title its first line.
		first, _, _ := strings.Cut(strings.TrimSpace(in), "\n")
		title, call = name+"("+capHead(first, maxTitle)+")", ""
		if strings.Contains(strings.TrimSpace(in), "\n") {
			call = capHead(in, MaxText)
		}
	}
	d.add(chat.Item{ID: id, Kind: chat.KindTool, Tool: name, Title: title, Call: call, Running: true, Time: ts})
}

// codexOutput attaches a call's output: a string ("Exit code: 0\nWall time:
// …\nOutput:\n…") or an object {output, metadata{exit_code}}.
func (d *Doc) codexOutput(id string, raw json.RawMessage) {
	var out string
	var exit *int
	var s string
	if json.Unmarshal(raw, &s) == nil {
		var obj struct {
			Output   string `json:"output"`
			Metadata struct {
				ExitCode *int `json:"exit_code"`
			} `json:"metadata"`
		}
		if strings.HasPrefix(strings.TrimSpace(s), "{") && json.Unmarshal([]byte(s), &obj) == nil && (obj.Output != "" || obj.Metadata.ExitCode != nil) {
			out, exit = obj.Output, obj.Metadata.ExitCode
		} else {
			out = s
		}
	} else {
		var obj struct {
			Output   string `json:"output"`
			Metadata struct {
				ExitCode *int `json:"exit_code"`
			} `json:"metadata"`
		}
		if json.Unmarshal(raw, &obj) == nil {
			out, exit = obj.Output, obj.Metadata.ExitCode
		}
	}
	if exit == nil {
		if m := exitCodeRe.FindStringSubmatch(out); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				exit = &n
			}
		}
	}
	if _, body, ok := strings.Cut(out, "\nOutput:\n"); ok {
		out = body
	}
	var isErr *bool
	if exit != nil {
		e := *exit != 0
		isErr = &e
	}
	d.result(id, strings.TrimRight(out, "\n"), isErr)
}

func joinContent(cs []codexContent) string {
	var parts []string
	for _, c := range cs {
		switch c.Type {
		case "input_text", "output_text", "text", "summary_text":
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n")
}
