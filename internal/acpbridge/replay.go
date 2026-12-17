package acpbridge

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/digiogithub/agentd/internal/acp"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/transcript"
)

func (a *Agent) handlePrompt(req acp.Request) {
	var p acp.PromptParams
	if err := json.Unmarshal(req.Params, &p); err != nil {
		a.respond(req.ID, nil, invalidParams(err))
		return
	}
	s := a.session(p.SessionID)
	if s == nil {
		a.respond(req.ID, nil, invalidParams(errors.New("unknown session "+p.SessionID)))
		return
	}
	stop, err := s.prompt(p.Prompt)
	if err != nil {
		a.respond(req.ID, nil, err)
		return
	}
	a.respond(req.ID, acp.PromptResult{StopReason: stop}, nil)
}

// replay sends the conversation of a loaded session as session/update
// notifications, read from claude's transcript file
// (<config dir>/projects/<cwd with non-alphanumerics as '-'>/<id>.jsonl).
// Best effort: the file location is documented, its record format is not
// (agentd's internal/transcript decoder is used); a missing or unreadable
// file replays nothing.
func (a *Agent) replay(s *session) {
	path := transcriptPath(a.opt.Env, s.cwd, s.id)
	if path == "" {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	doc := transcript.NewDoc(transcript.Claude)
	br := bufio.NewReaderSize(f, 256<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			doc.Apply(line)
		}
		if err != nil {
			break
		}
	}
	for _, it := range doc.Items() {
		switch it.Kind {
		case proto.ChatUser:
			s.chunk(acp.UpdateUserMessageChunk, it.Text, "")
		case proto.ChatAgent:
			s.chunk(acp.UpdateAgentMessageChunk, it.Text, "")
		case proto.ChatReasoning:
			s.chunk(acp.UpdateAgentThoughtChunk, it.Text, "")
		case proto.ChatTool:
			id := it.ID
			if id == "" {
				id = "replay-" + newUUID()
			}
			status := acp.ToolCompleted
			if it.OK != nil && !*it.OK {
				status = acp.ToolFailed
			}
			title := firstNonEmpty(it.Title, it.Tool)
			u := map[string]any{"sessionUpdate": acp.UpdateToolCall, "toolCallId": id, "title": title,
				"kind": toolKind(it.Tool), "status": status}
			if it.Text != "" {
				tb := acp.TextBlock(it.Text)
				u["content"] = []acp.ToolCallContent{{Type: acp.ToolContentContent, Content: &tb}}
			}
			a.update(s.id, u)
		}
	}
}

func transcriptPath(env []string, cwd, id string) string {
	if strings.ContainsAny(id, "/\\") || id == "" {
		return ""
	}
	get := os.Getenv
	if env != nil {
		get = func(k string) string {
			for i := len(env) - 1; i >= 0; i-- {
				if v, ok := strings.CutPrefix(env[i], k+"="); ok {
					return v
				}
			}
			return ""
		}
	}
	dir := get("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home := get("HOME")
		if home == "" {
			return ""
		}
		dir = filepath.Join(home, ".claude")
	}
	projects := filepath.Join(dir, "projects")
	p := filepath.Join(projects, mungeCwd(cwd), id+".jsonl")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if m, _ := filepath.Glob(filepath.Join(projects, "*", id+".jsonl")); len(m) > 0 {
		return m[0]
	}
	return ""
}

func mungeCwd(cwd string) string {
	b := []byte(cwd)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}
