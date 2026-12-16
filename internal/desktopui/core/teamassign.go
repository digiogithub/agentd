package core

import (
	"context"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
)

// Assigning @user team messages and the project team memory (AGED-US-0080,
// AGED-US-0079): daemon ops on a fresh connection each. The daemon enforces
// who may call them (relay devices: owner kind, operate or admin, not
// session-limited); the UI hides the features on an error of an older daemon.

// TeamMessageAssign implements backend.Backend (op team_message_assign).
func (b *Backend) TeamMessageAssign(ctx context.Context, hostID string, id int64, session string, channels []string) (*proto.TeamMessageAssignResult, error) {
	var out proto.TeamMessageAssignResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamMessageAssign(id, session, channels)
		return err
	})
	if err != nil {
		return nil, err
	}
	b.boardChanged(hostID)
	return &out, nil
}

// TeamMessageDismiss implements backend.Backend (op team_message_dismiss).
func (b *Backend) TeamMessageDismiss(ctx context.Context, hostID string, id int64) error {
	err := b.withClient(ctx, hostID, func(c *client.Client) error {
		_, err := c.TeamMessageDismiss(id)
		return err
	})
	if err != nil {
		return err
	}
	b.boardChanged(hostID)
	return nil
}

// TeamProjects implements backend.Backend (op team_projects).
func (b *Backend) TeamProjects(ctx context.Context, hostID, team string) ([]proto.TeamProject, error) {
	var out proto.TeamProjectsResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamProjects(team)
		return err
	})
	if err != nil {
		return nil, err
	}
	if out.Projects == nil {
		out.Projects = []proto.TeamProject{}
	}
	return out.Projects, nil
}

// TeamProjectSet implements backend.Backend (op team_project_set).
func (b *Backend) TeamProjectSet(ctx context.Context, hostID, dir string, remember bool) (*proto.TeamProject, error) {
	var out proto.TeamProject
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamProjectSet(dir, remember)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamProjectForget implements backend.Backend (op team_project_forget).
func (b *Backend) TeamProjectForget(ctx context.Context, hostID, dir string) error {
	return b.withClient(ctx, hostID, func(c *client.Client) error {
		_, err := c.TeamProjectForget(dir)
		return err
	})
}

// TeamAgents implements backend.Backend (op team_agents).
func (b *Backend) TeamAgents(ctx context.Context, hostID, team string) (*proto.TeamAgentsResult, error) {
	var out proto.TeamAgentsResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamAgents(team)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// boardChanged asks the host's board to refresh (a team message left the
// mailbox).
func (b *Backend) boardChanged(hostID string) { b.notesChanged(hostID) }
