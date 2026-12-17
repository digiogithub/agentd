// Package acp is a small client for the Agent Client Protocol (ACP, protocol
// version 1, https://agentclientprotocol.com/protocol/overview): JSON-RPC 2.0
// as newline-delimited JSON over an agent's stdio.
//
// It types only the client subset agentd uses (plan
// docs/plans/agentd/plans/acp-sessions_plan.md): initialize, session/new,
// session/load, session/resume, session/prompt, session/cancel,
// session/set_mode, the session/update notifications that make a chat
// (State) and the agent's session/request_permission request. Unknown
// fields are ignored, unknown updates are skipped and unknown agent requests
// are answered with -32601. Stdlib only: the connection state (request ids,
// pending calls, a partial line) can be exported and rebuilt across the
// daemon's in-place upgrade (Conn.Export, NewConnFromState).
package acp

import (
	"bytes"
	"encoding/json"
)

// ProtocolVersion is the ACP major version this client speaks.
const ProtocolVersion = 1

// Method names.
const (
	MethodInitialize        = "initialize"
	MethodAuthenticate      = "authenticate"
	MethodSessionNew        = "session/new"
	MethodSessionLoad       = "session/load"
	MethodSessionResume     = "session/resume"
	MethodSessionPrompt     = "session/prompt"
	MethodSessionCancel     = "session/cancel"
	MethodSessionSetMode    = "session/set_mode"
	MethodSessionUpdate     = "session/update"
	MethodRequestPermission = "session/request_permission"
)

// Implementation names a client or an agent (clientInfo, agentInfo).
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

// FileSystemCapability: the client offers fs/read_text_file and
// fs/write_text_file. agentd offers neither (the agent uses its own tools).
type FileSystemCapability struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

// ClientCapabilities: agentd sends fs false, terminal false.
type ClientCapabilities struct {
	FS       FileSystemCapability `json:"fs"`
	Terminal bool                 `json:"terminal"`
}

// InitializeParams is the initialize request.
type InitializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities ClientCapabilities `json:"clientCapabilities"`
	ClientInfo         *Implementation    `json:"clientInfo,omitempty"`
}

// PromptCapabilities: content the agent accepts in session/prompt beyond
// text and resource links.
type PromptCapabilities struct {
	Image           bool `json:"image"`
	Audio           bool `json:"audio"`
	EmbeddedContext bool `json:"embeddedContext"`
}

// SessionCapabilities: each entry is an object ({} = supported), omitted or
// null = not supported. Kept raw so an agent sending another shape (true)
// does not break initialize.
type SessionCapabilities struct {
	List   json.RawMessage `json:"list,omitempty"`
	Resume json.RawMessage `json:"resume,omitempty"`
	Close  json.RawMessage `json:"close,omitempty"`
}

// CanList reports sessionCapabilities.list.
func (s SessionCapabilities) CanList() bool { return capOn(s.List) }

// CanResume reports sessionCapabilities.resume (session/resume).
func (s SessionCapabilities) CanResume() bool { return capOn(s.Resume) }

func capOn(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && !bytes.Equal(t, []byte("null")) && !bytes.Equal(t, []byte("false"))
}

// AgentCapabilities from the initialize result.
type AgentCapabilities struct {
	LoadSession         bool                `json:"loadSession"`
	PromptCapabilities  PromptCapabilities  `json:"promptCapabilities"`
	SessionCapabilities SessionCapabilities `json:"sessionCapabilities"`
}

// AuthMethod is one way to log in the agent offers. agentd never drives a
// login; it only reports them.
type AuthMethod struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"` // "" = agent, "terminal"
}

// InitializeResult is the initialize answer.
type InitializeResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         *Implementation   `json:"agentInfo,omitempty"`
	AuthMethods       []AuthMethod      `json:"authMethods,omitempty"`
}

// EnvVariable is one environment variable of an MCP server.
type EnvVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// McpServer is a stdio MCP server the agent should connect to. Args and Env
// are always sent (as [] when empty): the schema requires them.
type McpServer struct {
	Name    string        `json:"name"`
	Command string        `json:"command"`
	Args    []string      `json:"args"`
	Env     []EnvVariable `json:"env"`
}

func normServers(s []McpServer) []McpServer {
	out := make([]McpServer, len(s))
	for i, m := range s {
		if m.Args == nil {
			m.Args = []string{}
		}
		if m.Env == nil {
			m.Env = []EnvVariable{}
		}
		out[i] = m
	}
	return out
}

// NewSessionParams is the session/new request.
type NewSessionParams struct {
	Cwd        string      `json:"cwd"`
	McpServers []McpServer `json:"mcpServers"`
}

// SessionMode is one mode the agent offers.
type SessionMode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// SessionModeState is the agent's modes and the current one.
type SessionModeState struct {
	CurrentModeID  string        `json:"currentModeId"`
	AvailableModes []SessionMode `json:"availableModes"`
}

// NewSessionResult is the session/new answer.
type NewSessionResult struct {
	SessionID string            `json:"sessionId"`
	Modes     *SessionModeState `json:"modes,omitempty"`
}

// LoadSessionParams is the session/load and session/resume request.
type LoadSessionParams struct {
	SessionID  string      `json:"sessionId"`
	Cwd        string      `json:"cwd"`
	McpServers []McpServer `json:"mcpServers"`
}

// LoadSessionResult is the session/load and session/resume answer. load
// replays the conversation as session/update notifications before it.
type LoadSessionResult struct {
	Modes *SessionModeState `json:"modes,omitempty"`
}

// Content block types.
const (
	ContentText         = "text"
	ContentImage        = "image"
	ContentAudio        = "audio"
	ContentResourceLink = "resource_link"
	ContentResource     = "resource"
)

// ContentBlock is a piece of a prompt, a message chunk or tool output.
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"` // image/audio: base64
	MimeType string `json:"mimeType,omitempty"`
	URI      string `json:"uri,omitempty"`  // image (optional), resource_link
	Name     string `json:"name,omitempty"` // resource_link
	// Resource is an embedded resource ({uri, text|blob, mimeType}).
	Resource json.RawMessage `json:"resource,omitempty"`
}

// TextBlock returns a text content block.
func TextBlock(s string) ContentBlock { return ContentBlock{Type: ContentText, Text: s} }

// ImageBlock returns an image content block (data = base64).
func ImageBlock(mimeType, data string) ContentBlock {
	return ContentBlock{Type: ContentImage, MimeType: mimeType, Data: data}
}

// PromptParams is the session/prompt request.
type PromptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// Stop reasons (PromptResult.StopReason).
const (
	StopEndTurn         = "end_turn"
	StopMaxTokens       = "max_tokens"
	StopMaxTurnRequests = "max_turn_requests"
	StopRefusal         = "refusal"
	StopCancelled       = "cancelled"
)

// PromptResult is the session/prompt answer, sent when the turn ends.
type PromptResult struct {
	StopReason string `json:"stopReason"`
}

// CancelParams is the session/cancel notification.
type CancelParams struct {
	SessionID string `json:"sessionId"`
}

// SetModeParams is the session/set_mode request.
type SetModeParams struct {
	SessionID string `json:"sessionId"`
	ModeID    string `json:"modeId"`
}

// Session update kinds (sessionUpdate discriminator).
const (
	UpdateUserMessageChunk  = "user_message_chunk"
	UpdateAgentMessageChunk = "agent_message_chunk"
	UpdateAgentThoughtChunk = "agent_thought_chunk"
	UpdateToolCall          = "tool_call"
	UpdateToolCallUpdate    = "tool_call_update"
	UpdatePlan              = "plan"
	UpdateAvailableCommands = "available_commands_update"
	UpdateCurrentMode       = "current_mode_update"
)

// Tool call statuses.
const (
	ToolPending    = "pending"
	ToolInProgress = "in_progress"
	ToolCompleted  = "completed"
	ToolFailed     = "failed"
)

// Tool call content types.
const (
	ToolContentContent  = "content"
	ToolContentDiff     = "diff"
	ToolContentTerminal = "terminal"
)

// ToolCallContent is one element of a tool call's content.
type ToolCallContent struct {
	Type       string        `json:"type"`
	Content    *ContentBlock `json:"content,omitempty"` // type content
	Path       string        `json:"path,omitempty"`    // type diff
	OldText    *string       `json:"oldText,omitempty"`
	NewText    string        `json:"newText,omitempty"`
	TerminalID string        `json:"terminalId,omitempty"` // type terminal
}

// ToolCallLocation is a file a tool call touches.
type ToolCallLocation struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}

// ToolCall is a tool_call or tool_call_update (and the toolCall of a
// permission request). Nil fields are unchanged on an update; Content, when
// present, replaces the whole list.
type ToolCall struct {
	ToolCallID string             `json:"toolCallId"`
	Title      *string            `json:"title,omitempty"`
	Name       *string            `json:"name,omitempty"`
	Kind       *string            `json:"kind,omitempty"`
	Status     *string            `json:"status,omitempty"`
	Content    []ToolCallContent  `json:"content,omitempty"`
	Locations  []ToolCallLocation `json:"locations,omitempty"`
	RawInput   json.RawMessage    `json:"rawInput,omitempty"`
	RawOutput  json.RawMessage    `json:"rawOutput,omitempty"`
	// HasContent is set by ParseUpdate when the update carried a content
	// field (an empty list clears the content).
	HasContent bool `json:"-"`
}

// ContentChunk is a user_message_chunk, agent_message_chunk or
// agent_thought_chunk.
type ContentChunk struct {
	Content   ContentBlock `json:"content"`
	MessageID *string      `json:"messageId,omitempty"`
}

// Plan entry priorities and statuses.
const (
	PlanPending    = "pending"
	PlanInProgress = "in_progress"
	PlanCompleted  = "completed"
)

// PlanEntry is one step of the agent's plan.
type PlanEntry struct {
	Content  string `json:"content"`
	Priority string `json:"priority"`
	Status   string `json:"status"`
}

// AvailableCommand is a slash command the agent offers.
type AvailableCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Input       *struct {
		Hint string `json:"hint"`
	} `json:"input,omitempty"`
}

// Update is a parsed session/update. Kind is the sessionUpdate value; the
// field matching it is set (Chunk for *_chunk, ToolCall for tool_call and
// tool_call_update, Plan, Commands, ModeID). Unknown kinds have only Kind.
type Update struct {
	Kind     string
	Chunk    *ContentChunk
	ToolCall *ToolCall
	Plan     []PlanEntry
	Commands []AvailableCommand
	ModeID   string
}

// SessionNotification is the session/update params.
type SessionNotification struct {
	SessionID string          `json:"sessionId"`
	Update    json.RawMessage `json:"update"`
}

// ParseUpdate decodes a session/update's update object.
func ParseUpdate(raw json.RawMessage) (Update, error) {
	var head struct {
		Kind string `json:"sessionUpdate"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return Update{}, err
	}
	u := Update{Kind: head.Kind}
	switch head.Kind {
	case UpdateUserMessageChunk, UpdateAgentMessageChunk, UpdateAgentThoughtChunk:
		var c ContentChunk
		if err := json.Unmarshal(raw, &c); err != nil {
			return u, err
		}
		u.Chunk = &c
	case UpdateToolCall, UpdateToolCallUpdate:
		tc, err := parseToolCall(raw)
		if err != nil {
			return u, err
		}
		u.ToolCall = &tc
	case UpdatePlan:
		var p struct {
			Entries []PlanEntry `json:"entries"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return u, err
		}
		u.Plan = p.Entries
		if u.Plan == nil {
			u.Plan = []PlanEntry{}
		}
	case UpdateAvailableCommands:
		var p struct {
			Commands []AvailableCommand `json:"availableCommands"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return u, err
		}
		u.Commands = p.Commands
	case UpdateCurrentMode:
		var p struct {
			ID string `json:"currentModeId"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return u, err
		}
		u.ModeID = p.ID
	}
	return u, nil
}

func parseToolCall(raw json.RawMessage) (ToolCall, error) {
	var tc ToolCall
	if err := json.Unmarshal(raw, &tc); err != nil {
		return tc, err
	}
	var probe struct {
		Content json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(raw, &probe)
	tc.HasContent = capOn(probe.Content)
	if isNull(tc.RawInput) {
		tc.RawInput = nil
	}
	if isNull(tc.RawOutput) {
		tc.RawOutput = nil
	}
	return tc, nil
}

func isNull(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || bytes.Equal(t, []byte("null"))
}

// Permission option kinds.
const (
	PermAllowOnce    = "allow_once"
	PermAllowAlways  = "allow_always"
	PermRejectOnce   = "reject_once"
	PermRejectAlways = "reject_always"
)

// PermissionOption is one answer the agent offers.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// RequestPermissionParams is the agent's session/request_permission.
type RequestPermissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  ToolCall           `json:"toolCall"`
	Options   []PermissionOption `json:"options"`
}

// ParseRequestPermission decodes session/request_permission params.
func ParseRequestPermission(raw json.RawMessage) (RequestPermissionParams, error) {
	var p struct {
		SessionID string             `json:"sessionId"`
		ToolCall  json.RawMessage    `json:"toolCall"`
		Options   []PermissionOption `json:"options"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return RequestPermissionParams{}, err
	}
	out := RequestPermissionParams{SessionID: p.SessionID, Options: p.Options}
	if len(p.ToolCall) > 0 {
		tc, err := parseToolCall(p.ToolCall)
		if err != nil {
			return out, err
		}
		out.ToolCall = tc
	}
	return out, nil
}

// Permission outcomes.
const (
	OutcomeSelected  = "selected"
	OutcomeCancelled = "cancelled"
)

// PermissionOutcome is the client's decision.
type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

// RequestPermissionResult is the answer to session/request_permission:
// {"outcome": {"outcome": "selected", "optionId": "..."}} or
// {"outcome": {"outcome": "cancelled"}}.
type RequestPermissionResult struct {
	Outcome PermissionOutcome `json:"outcome"`
}

// Selected answers a permission request with an option.
func Selected(optionID string) RequestPermissionResult {
	return RequestPermissionResult{Outcome: PermissionOutcome{Outcome: OutcomeSelected, OptionID: optionID}}
}

// Cancelled answers a permission request as cancelled (the turn was
// cancelled).
func Cancelled() RequestPermissionResult {
	return RequestPermissionResult{Outcome: PermissionOutcome{Outcome: OutcomeCancelled}}
}
