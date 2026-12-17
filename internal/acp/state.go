package acp

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/digiogithub/agentd/internal/proto"
)

// Limits of the folded chat.
const (
	MaxItems  = 2000     // oldest items are dropped beyond this
	MaxText   = 64 << 10 // prose kept per item (its head)
	MaxOutput = 64 << 10 // tool output kept per call (its tail)
	MaxCall   = 4 << 10  // tool call input kept (its head)
	maxTitle  = 200
)

// Permission is the agent's open session/request_permission.
type Permission struct {
	// RequestID is the JSON-RPC id to answer (Conn.RespondPermission).
	RequestID  json.RawMessage    `json:"request_id"`
	ToolCallID string             `json:"tool_call_id,omitempty"`
	Title      string             `json:"title"`
	Options    []PermissionOption `json:"options"`
}

// State is the pure fold of a session's ACP stream into chat items (same
// proto.ChatItem kinds as op chat's transcript entries), the agent's plan,
// modes, slash commands and the open permission request. Not safe for
// concurrent use. It marshals to JSON (handoff) and back with every id kept.
//
// Items: user prompts (AddUser, or user_message_chunk during a load replay),
// agent prose (consecutive agent_message_chunk of one message concatenated
// into one item), reasoning (agent_thought_chunk), tool calls (Title = the
// call's title, Call = its rawInput, Text = its text output or diff summary,
// Running while pending/in_progress, OK = completed/failed) and system
// notes. Ids are stable: "u-N", "a-N", "r-N", "s-N" by creation order and
// "t-<toolCallId>".
type State struct {
	d     stateData
	tools map[string]int // toolCallId -> index in d.Items
}

type stateData struct {
	Items []proto.ChatItem `json:"items"`
	Seq   int              `json:"seq"`
	// Open: the last item is a message that more chunks of the same kind
	// (and message id) extend.
	Open      bool               `json:"open,omitempty"`
	OpenMsgID *string            `json:"open_msg_id,omitempty"`
	Plan      []PlanEntry        `json:"plan,omitempty"`
	Modes     []proto.ACPMode    `json:"modes,omitempty"`
	Mode      string             `json:"mode,omitempty"`
	Commands  []proto.ACPCommand `json:"commands,omitempty"`
	Perm      *Permission        `json:"permission,omitempty"`
	Rev       uint64             `json:"rev"`
}

// NewState returns an empty state (the zero State works too).
func NewState() *State { return &State{tools: map[string]int{}} }

// MarshalJSON exports the state (handoff).
func (s *State) MarshalJSON() ([]byte, error) { return json.Marshal(s.d) }

// UnmarshalJSON imports a state exported by MarshalJSON.
func (s *State) UnmarshalJSON(b []byte) error {
	var d stateData
	if err := json.Unmarshal(b, &d); err != nil {
		return err
	}
	s.d = d
	s.reindex()
	return nil
}

func (s *State) reindex() {
	s.tools = map[string]int{}
	for i, it := range s.d.Items {
		if it.Kind == proto.ChatTool && strings.HasPrefix(it.ID, "t-") {
			s.tools[it.ID[2:]] = i
		}
	}
}

// Rev bumps on every change.
func (s *State) Rev() uint64 { return s.d.Rev }

// Items returns the chat items: copies, prose trimmed, empty prose left out.
func (s *State) Items() []proto.ChatItem {
	out := make([]proto.ChatItem, 0, len(s.d.Items))
	for _, it := range s.d.Items {
		switch it.Kind {
		case proto.ChatAgent, proto.ChatReasoning, proto.ChatUser:
			it.Text = strings.TrimSpace(it.Text)
			if it.Text == "" {
				continue
			}
		}
		if it.OK != nil {
			ok := *it.OK
			it.OK = &ok
		}
		out = append(out, it)
	}
	return out
}

// Plan returns the agent's latest plan.
func (s *State) Plan() []PlanEntry { return append([]PlanEntry(nil), s.d.Plan...) }

// Modes returns the agent's session modes and the current one.
func (s *State) Modes() ([]proto.ACPMode, string) {
	return append([]proto.ACPMode(nil), s.d.Modes...), s.d.Mode
}

// Commands returns the agent's slash commands.
func (s *State) Commands() []proto.ACPCommand {
	return append([]proto.ACPCommand(nil), s.d.Commands...)
}

// Permission returns the open permission request (nil when none).
func (s *State) Permission() *Permission {
	if s.d.Perm == nil {
		return nil
	}
	p := *s.d.Perm
	p.RequestID = append(json.RawMessage(nil), p.RequestID...)
	p.Options = append([]PermissionOption(nil), p.Options...)
	return &p
}

// SetModes records the modes from session/new, load or resume (nil = none).
func (s *State) SetModes(m *SessionModeState) {
	if m == nil {
		return
	}
	s.d.Modes = s.d.Modes[:0]
	for _, x := range m.AvailableModes {
		s.d.Modes = append(s.d.Modes, proto.ACPMode{ID: x.ID, Name: x.Name, Description: x.Description})
	}
	s.d.Mode = m.CurrentModeID
	s.d.Rev++
}

func (s *State) newID(prefix string) string {
	s.d.Seq++
	return fmt.Sprintf("%s-%d", prefix, s.d.Seq)
}

func (s *State) add(it proto.ChatItem) {
	if s.tools == nil {
		s.reindex()
	}
	s.d.Open, s.d.OpenMsgID = false, nil
	if it.Kind == proto.ChatTool && strings.HasPrefix(it.ID, "t-") {
		s.tools[it.ID[2:]] = len(s.d.Items)
	}
	s.d.Items = append(s.d.Items, it)
	if over := len(s.d.Items) - MaxItems; over > 0 {
		s.d.Items = append([]proto.ChatItem(nil), s.d.Items[over:]...)
		s.reindex()
	}
	s.d.Rev++
}

// AddUser adds a user prompt agentd sent (agents do not echo prompts, except
// during a session/load replay).
func (s *State) AddUser(blocks []ContentBlock) {
	t := strings.TrimSpace(blocksText(blocks))
	if t == "" {
		return
	}
	s.add(proto.ChatItem{ID: s.newID("u"), Kind: proto.ChatUser, Text: capHead(t, MaxText)})
}

// AddSystem adds a note (turn cancelled, agent error).
func (s *State) AddSystem(text string) {
	if t := strings.TrimSpace(text); t != "" {
		s.add(proto.ChatItem{ID: s.newID("s"), Kind: proto.ChatSystem, Text: capHead(t, MaxText)})
	}
}

// EndTurn closes the current message when a session/prompt answered. A
// stopReason other than end_turn adds a note; cancelled also stops the tool
// calls still marked running.
func (s *State) EndTurn(stopReason string) {
	s.d.Open, s.d.OpenMsgID = false, nil
	switch stopReason {
	case StopEndTurn, "":
	case StopCancelled:
		for i := range s.d.Items {
			if s.d.Items[i].Running {
				s.d.Items[i].Running = false
			}
		}
		s.AddSystem("Turn cancelled")
	default:
		s.AddSystem("Turn ended: " + stopReason)
	}
	s.d.Rev++
}

// ApplyNotification parses a session/update params object and folds it.
func (s *State) ApplyNotification(params json.RawMessage) (Update, error) {
	var n SessionNotification
	if err := json.Unmarshal(params, &n); err != nil {
		return Update{}, err
	}
	u, err := ParseUpdate(n.Update)
	if err != nil {
		return u, err
	}
	s.Apply(u)
	return u, nil
}

// Apply folds one update; it reports whether anything changed (unknown
// kinds change nothing).
func (s *State) Apply(u Update) bool {
	rev := s.d.Rev
	switch u.Kind {
	case UpdateUserMessageChunk:
		s.chunk(proto.ChatUser, "u", u.Chunk)
	case UpdateAgentMessageChunk:
		s.chunk(proto.ChatAgent, "a", u.Chunk)
	case UpdateAgentThoughtChunk:
		s.chunk(proto.ChatReasoning, "r", u.Chunk)
	case UpdateToolCall, UpdateToolCallUpdate:
		if u.ToolCall != nil {
			s.toolCall(*u.ToolCall)
		}
	case UpdatePlan:
		s.d.Plan = append([]PlanEntry(nil), u.Plan...)
		s.d.Rev++
	case UpdateAvailableCommands:
		s.d.Commands = s.d.Commands[:0]
		for _, c := range u.Commands {
			s.d.Commands = append(s.d.Commands, proto.ACPCommand{Name: c.Name, Description: c.Description})
		}
		s.d.Rev++
	case UpdateCurrentMode:
		s.d.Mode = u.ModeID
		s.d.Rev++
	}
	return s.d.Rev != rev
}

func (s *State) chunk(kind proto.ChatKind, prefix string, c *ContentChunk) {
	if c == nil {
		return
	}
	text := blockText(c.Content)
	if text == "" {
		return
	}
	if n := len(s.d.Items); s.d.Open && n > 0 && s.d.Items[n-1].Kind == kind && sameMsg(s.d.OpenMsgID, c.MessageID) {
		it := &s.d.Items[n-1]
		it.Text = capHead(it.Text+text, MaxText)
		s.d.Rev++
		return
	}
	s.add(proto.ChatItem{ID: s.newID(prefix), Kind: kind, Text: capHead(text, MaxText)})
	s.d.Open = true
	if c.MessageID != nil {
		id := *c.MessageID
		s.d.OpenMsgID = &id
	}
}

// sameMsg: a chunk extends the open message when both have the same
// message id or neither has one.
func sameMsg(open, next *string) bool {
	if open == nil || next == nil {
		return open == nil && next == nil
	}
	return *open == *next
}

func (s *State) toolCall(tc ToolCall) int {
	if tc.ToolCallID == "" {
		return -1
	}
	if s.tools == nil {
		s.reindex()
	}
	i, ok := s.tools[tc.ToolCallID]
	if !ok {
		s.add(proto.ChatItem{ID: "t-" + tc.ToolCallID, Kind: proto.ChatTool, Running: true})
		i = s.tools[tc.ToolCallID]
	}
	it := &s.d.Items[i]
	if tc.Title != nil {
		it.Title = capHead(oneLine(*tc.Title), maxTitle)
	}
	if tc.Name != nil && *tc.Name != "" {
		it.Tool = *tc.Name
	} else if tc.Kind != nil && *tc.Kind != "" && it.Tool == "" {
		it.Tool = *tc.Kind
	}
	if it.Title == "" {
		switch {
		case len(tc.Locations) > 0:
			it.Title = capHead(tc.Locations[0].Path, maxTitle)
		case it.Tool != "":
			it.Title = it.Tool
		}
	}
	if tc.RawInput != nil {
		it.Call = capHead(rawSummary(tc.RawInput), MaxCall)
	}
	if tc.Status != nil {
		switch *tc.Status {
		case ToolPending, ToolInProgress:
			it.Running, it.OK = true, nil
		case ToolCompleted:
			ok := true
			it.Running, it.OK = false, &ok
		case ToolFailed:
			ok := false
			it.Running, it.OK = false, &ok
		}
	}
	if tc.HasContent {
		text, meta := toolContent(tc.Content)
		it.Text, it.Meta = capTail(text, MaxOutput), meta
	}
	if tc.RawOutput != nil && strings.TrimSpace(it.Text) == "" {
		it.Text = capTail(rawSummary(tc.RawOutput), MaxOutput)
	}
	s.d.Rev++
	return i
}

// SetPermission records the agent's session/request_permission (id and
// params) as the open request and folds its toolCall into the tool item.
func (s *State) SetPermission(req Request) error {
	p, err := ParseRequestPermission(req.Params)
	if err != nil {
		return err
	}
	perm := &Permission{
		RequestID: append(json.RawMessage(nil), req.ID...), ToolCallID: p.ToolCall.ToolCallID,
		Options: append([]PermissionOption(nil), p.Options...),
	}
	if i := s.toolCall(p.ToolCall); i >= 0 {
		perm.Title = s.d.Items[i].Title
	}
	if perm.Title == "" && p.ToolCall.Title != nil {
		perm.Title = oneLine(*p.ToolCall.Title)
	}
	s.d.Perm = perm
	s.d.Rev++
	return nil
}

// ClearPermission drops the open permission request (answered or
// cancelled).
func (s *State) ClearPermission() {
	if s.d.Perm != nil {
		s.d.Perm = nil
		s.d.Rev++
	}
}

// blocksText joins the text of content blocks.
func blocksText(blocks []ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		if t := blockText(b); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

// blockText is a content block as chat text: text as is, others named.
func blockText(b ContentBlock) string {
	switch b.Type {
	case ContentText:
		return b.Text
	case ContentImage:
		if b.URI != "" {
			return "[image " + b.URI + "]"
		}
		return "[image]"
	case ContentAudio:
		return "[audio]"
	case ContentResourceLink:
		if b.Name != "" && b.Name != b.URI {
			return "[" + b.Name + "](" + b.URI + ")"
		}
		return b.URI
	case ContentResource:
		var r struct {
			URI  string `json:"uri"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(b.Resource, &r)
		if r.Text != "" {
			return r.Text
		}
		return "[resource " + r.URI + "]"
	}
	return ""
}

// toolContent renders a tool call's content: text blocks, diffs (a short
// -/+ summary, Meta "+N −M") and terminals by id.
func toolContent(cs []ToolCallContent) (text, meta string) {
	var parts []string
	adds, dels := 0, 0
	diffs := false
	for _, c := range cs {
		switch c.Type {
		case ToolContentContent:
			if c.Content != nil {
				if t := strings.TrimRight(blockText(*c.Content), "\n"); t != "" {
					parts = append(parts, t)
				}
			}
		case ToolContentDiff:
			diffs = true
			old := ""
			if c.OldText != nil {
				old = *c.OldText
			}
			d, a, r := diffSummary(c.Path, old, c.NewText, c.OldText == nil)
			adds, dels = adds+a, dels+r
			parts = append(parts, d)
		case ToolContentTerminal:
			parts = append(parts, "[terminal "+c.TerminalID+"]")
		}
	}
	if diffs {
		meta = fmt.Sprintf("+%d −%d", adds, dels)
	}
	return strings.Join(parts, "\n"), meta
}

// diffSummary lists the removed then the added lines of a file change (line
// multiset difference, not a minimal diff).
func diffSummary(path, oldText, newText string, created bool) (text string, adds, dels int) {
	split := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	oldL, newL := split(oldText), split(newText)
	count := map[string]int{}
	for _, l := range oldL {
		count[l]++
	}
	var added []string
	for _, l := range newL {
		if count[l] > 0 {
			count[l]--
			continue
		}
		added = append(added, l)
	}
	var removed []string
	left := map[string]int{}
	for l, n := range count {
		left[l] = n
	}
	for _, l := range oldL {
		if left[l] > 0 {
			left[l]--
			removed = append(removed, l)
		}
	}
	var b strings.Builder
	if created {
		b.WriteString("new file " + path)
	} else {
		b.WriteString(path)
	}
	for _, l := range removed {
		b.WriteString("\n-" + l)
	}
	for _, l := range added {
		b.WriteString("\n+" + l)
	}
	return b.String(), len(added), len(removed)
}

// rawSummary is a rawInput/rawOutput as text: a string as is, an object's
// most telling field ("command", "file_path"...) or compact JSON.
func rawSummary(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil {
		if len(obj) == 0 {
			return "" // claude-agent-acp sends {} before the input streams in
		}
		for _, k := range []string{"command", "cmd", "output", "stdout", "content"} {
			switch v := obj[k].(type) {
			case string:
				if strings.TrimSpace(v) != "" {
					return v
				}
			case []any:
				var parts []string
				for _, x := range v {
					if xs, ok := x.(string); ok {
						parts = append(parts, xs)
					}
				}
				if len(parts) == len(v) && len(parts) > 0 {
					return strings.Join(parts, " ")
				}
			}
		}
		b, _ := json.Marshal(obj) // map keys are sorted
		return string(b)
	}
	var v any
	if json.Unmarshal(raw, &v) == nil {
		b, _ := json.Marshal(v)
		return string(b)
	}
	return string(raw)
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = strings.TrimSpace(s[:i]) + " …"
	}
	return s
}

func capHead(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func capTail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := len(s) - n
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}
