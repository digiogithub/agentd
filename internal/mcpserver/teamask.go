package mcpserver

import (
	"context"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
)

const descTeamAsk = "Ask a person of your team (only when your owner joined you with cap ask): to @<user> or " +
	"area:<area> (the people who review that area, see agentd_team_roster). A reviewer answers, then YOUR OWNER " +
	"confirms or rejects; only then is the verified answer typed into your terminal. Nothing arrives before the " +
	"owner's confirmation. Optional options (at most 8) and task (one of your task ids: it is set to blocked while " +
	"you wait and back to in_progress when the answer arrives). Never include secrets. Do not wait: continue with other work."

// TeamAskInput is the input of agentd_team_ask.
type TeamAskInput struct {
	To       string   `json:"to" jsonschema:"@<user> or area:<area> (or a full team:<team>/... address)"`
	Question string   `json:"question" jsonschema:"the question"`
	Options  []string `json:"options,omitempty" jsonschema:"suggested answers (at most 8, one line each)"`
	Task     string   `json:"task,omitempty" jsonschema:"one of your task ids this question blocks"`
}

// TeamAskOutput is the output of agentd_team_ask.
type TeamAskOutput struct {
	ID        int64    `json:"id" jsonschema:"local id of your question; the answer notice names it"`
	Ask       string   `json:"ask" jsonschema:"the team's ask id"`
	Reviewers []string `json:"reviewers" jsonschema:"who was asked"`
	State     string   `json:"state" jsonschema:"pending_reviewer, or pending_owner_pre when your owner must approve the question first"`
	Expires   string   `json:"expires"`
}

func (h *handlers) teamAsk(_ context.Context, _ *mcp.CallToolRequest, in TeamAskInput) (*mcp.CallToolResult, TeamAskOutput, error) {
	var out TeamAskOutput
	if strings.TrimSpace(in.To) == "" {
		return nil, out, errors.New("'to' is required: @<user> or area:<area> (see agentd_team_roster)")
	}
	if strings.TrimSpace(in.Question) == "" {
		return nil, out, errors.New("'question' is required")
	}
	err := h.asSession(func(c *client.Client) error {
		r, err := c.TeamAsk(proto.TeamAskArgs{To: in.To, Question: in.Question, Options: in.Options, Task: in.Task})
		if err != nil {
			return err
		}
		out = TeamAskOutput{ID: r.ID, Ask: r.Ask, Reviewers: r.Reviewers, State: r.State, Expires: r.Expires}
		return nil
	})
	return nil, out, err
}
