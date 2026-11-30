package transcript

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/digiogithub/agentd/internal/chat"
)

// claudeRecord is the part of a Claude Code JSONL record the decoder reads.
type claudeRecord struct {
	Type        string          `json:"type"`
	UUID        string          `json:"uuid"`
	Timestamp   string          `json:"timestamp"`
	IsMeta      bool            `json:"isMeta"`
	IsSidechain bool            `json:"isSidechain"`
	IsCompact   bool            `json:"isCompactSummary"`
	Message     json.RawMessage `json:"message"`
}

type claudeMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     map[string]any  `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   *bool           `json:"is_error"`
}

// injectedRe matches a user text Claude Code adds itself (slash command
// echoes, reminders, local command output): "<command-name>…", "<system-reminder>".
var injectedRe = regexp.MustCompile(`^<[a-z][a-z0-9_-]*[ >/]`)

func (d *Doc) applyClaude(line []byte) {
	var r claudeRecord
	if json.Unmarshal(line, &r) != nil || r.IsSidechain || r.IsMeta {
		return
	}
	if r.Type != "user" && r.Type != "assistant" {
		return
	}
	if r.IsCompact {
		d.add(chat.Item{ID: r.UUID, Kind: chat.KindSystem, Text: "Context compacted", Time: r.Timestamp})
		return
	}
	var m claudeMessage
	if json.Unmarshal(r.Message, &m) != nil || len(m.Content) == 0 {
		return
	}
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		if r.Type == "user" {
			d.userText(r.UUID, r.Timestamp, s)
		} else if strings.TrimSpace(s) != "" {
			d.add(chat.Item{ID: r.UUID, Kind: chat.KindAgent, Text: strings.TrimSpace(s), Time: r.Timestamp})
		}
		return
	}
	var blocks []claudeBlock
	if json.Unmarshal(m.Content, &blocks) != nil {
		return
	}
	for i, b := range blocks {
		id := r.UUID
		if len(blocks) > 1 {
			id += "#" + strconv.Itoa(i)
		}
		switch b.Type {
		case "text":
			if r.Type == "user" {
				d.userText(id, r.Timestamp, b.Text)
			} else if t := strings.TrimSpace(b.Text); t != "" {
				d.add(chat.Item{ID: id, Kind: chat.KindAgent, Text: t, Time: r.Timestamp})
			}
		case "thinking":
			if t := strings.TrimSpace(b.Thinking); t != "" {
				d.add(chat.Item{ID: id, Kind: chat.KindReasoning, Text: t, Time: r.Timestamp})
			}
		case "tool_use":
			if b.ID == "" {
				continue
			}
			title, call := toolTitle(b.Name, b.Input)
			d.add(chat.Item{ID: b.ID, Kind: chat.KindTool, Tool: b.Name, Title: title, Call: call, Running: true, Time: r.Timestamp})
		case "tool_result":
			d.result(b.ToolUseID, claudeResultText(b.Content), b.IsError)
		}
	}
}

func (d *Doc) userText(id, ts, text string) {
	t := strings.TrimSpace(text)
	if t == "" || injectedRe.MatchString(t) || strings.HasPrefix(t, "[Request interrupted") {
		return
	}
	d.add(chat.Item{ID: id, Kind: chat.KindUser, Text: t, Time: ts})
}

// claudeResultText is the text of a tool_result content: a string or a list
// of blocks (text kept, images and references named).
func claudeResultText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimRight(s, "\n")
	}
	var blocks []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ToolName string `json:"tool_name"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, strings.TrimRight(b.Text, "\n"))
		case "image":
			parts = append(parts, "[image]")
		case "tool_reference":
			parts = append(parts, b.ToolName)
		}
	}
	return strings.Join(parts, "\n")
}
