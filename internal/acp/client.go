package acp

import (
	"context"
	"encoding/json"
)

// Initialize negotiates the protocol: protocol version 1, no fs and no
// terminal capabilities (the agent uses its own tools on disk).
func (c *Conn) Initialize(ctx context.Context, info *Implementation) (InitializeResult, error) {
	var res InitializeResult
	err := c.Call(ctx, MethodInitialize, InitializeParams{
		ProtocolVersion: ProtocolVersion, ClientInfo: info,
	}, &res)
	return res, err
}

// NewSession creates a session in cwd (absolute) with the given MCP servers.
func (c *Conn) NewSession(ctx context.Context, cwd string, servers []McpServer) (NewSessionResult, error) {
	var res NewSessionResult
	err := c.Call(ctx, MethodSessionNew, NewSessionParams{Cwd: cwd, McpServers: normServers(servers)}, &res)
	return res, err
}

// LoadSession reopens a session; the agent replays the conversation as
// session/update notifications before answering. Only when the agent
// advertised loadSession.
func (c *Conn) LoadSession(ctx context.Context, p LoadSessionParams) (LoadSessionResult, error) {
	p.McpServers = normServers(p.McpServers)
	var res LoadSessionResult
	err := c.Call(ctx, MethodSessionLoad, p, &res)
	return res, err
}

// ResumeSession reopens a session without replay. Only when the agent
// advertised sessionCapabilities.resume.
func (c *Conn) ResumeSession(ctx context.Context, p LoadSessionParams) (LoadSessionResult, error) {
	p.McpServers = normServers(p.McpServers)
	var res LoadSessionResult
	err := c.Call(ctx, MethodSessionResume, p, &res)
	return res, err
}

// Prompt sends a user turn and waits until the agent ends it.
func (c *Conn) Prompt(ctx context.Context, sessionID string, prompt []ContentBlock) (PromptResult, error) {
	var res PromptResult
	err := c.Call(ctx, MethodSessionPrompt, PromptParams{SessionID: sessionID, Prompt: prompt}, &res)
	return res, err
}

// Cancel asks the agent to stop the current turn (notification); the
// pending Prompt then ends with stopReason cancelled. Open permission
// requests must be answered Cancelled() by the caller.
func (c *Conn) Cancel(sessionID string) error {
	return c.Notify(MethodSessionCancel, CancelParams{SessionID: sessionID})
}

// SetMode switches the session's mode.
func (c *Conn) SetMode(ctx context.Context, sessionID, modeID string) error {
	return c.Call(ctx, MethodSessionSetMode, SetModeParams{SessionID: sessionID, ModeID: modeID}, nil)
}

// RespondPermission answers a session/request_permission request.
func (c *Conn) RespondPermission(id json.RawMessage, res RequestPermissionResult) error {
	return c.Respond(id, res, nil)
}
