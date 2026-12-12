package core

import (
	"context"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// Team ops (design docs/design/team-channels.md §16.1): each one on a fresh
// daemon connection; the daemon enforces who may call them (relay devices:
// owner kind, operate or admin, not session-limited; admin-only ops also
// need the team role). Roster bodies and signatures are never logged here.

// TeamStatus lists the teams the host's daemon is linked to, with the
// daemon's own host_key / host_label when it reports them.
func (b *Backend) TeamStatus(ctx context.Context, hostID string) ([]backend.TeamStatus, error) {
	var res struct {
		Teams []backend.TeamStatus `json:"teams"`
	}
	err := b.withClient(ctx, hostID, func(c *client.Client) error {
		return c.Call(proto.OpTeamStatus, proto.TeamArgs{}, &res)
	})
	if err != nil {
		return nil, err
	}
	if res.Teams == nil {
		res.Teams = []backend.TeamStatus{}
	}
	return res.Teams, nil
}

// TeamMembers returns the accepted roster head of a team.
func (b *Backend) TeamMembers(ctx context.Context, hostID, team string) (*proto.TeamMembersResult, error) {
	var out proto.TeamMembersResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamMembers(team)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamPending lists the members and devices waiting for a roster (admin).
func (b *Backend) TeamPending(ctx context.Context, hostID, team string) (*proto.TeamPendingResult, error) {
	var out proto.TeamPendingResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamPending(team)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamInvite asks the hub for a member invite link (admin).
func (b *Backend) TeamInvite(ctx context.Context, hostID, team, role, ttl string) (*proto.TeamInviteResult, error) {
	var out proto.TeamInviteResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamInvite(proto.TeamInviteArgs{Team: team, Role: role, TTL: ttl})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamRosterPropose forwards an app-signed roster version.
func (b *Backend) TeamRosterPropose(ctx context.Context, hostID, team string, st proto.TeamRosterStatement, body string) (uint64, error) {
	var v uint64
	err := b.withClient(ctx, hostID, func(c *client.Client) error {
		r, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Team: team, Statement: st, Body: body})
		v = r.Version
		return err
	})
	return v, err
}

// TeamDeviceAdd registers an app device key (pending until a roster lists it).
func (b *Backend) TeamDeviceAdd(ctx context.Context, hostID, team, pub, name string, hw bool, level string) (*proto.TeamDeviceAddResult, error) {
	var out proto.TeamDeviceAddResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamDeviceAdd(proto.TeamDeviceAddArgs{Team: team, Pub: pub, Name: name, HW: hw, Level: level})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamPause stops a team's hub link.
func (b *Backend) TeamPause(ctx context.Context, hostID, team string) (*proto.TeamStatus, error) {
	var out proto.TeamStatus
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamPause(team)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamResume restarts a paused team's hub link.
func (b *Backend) TeamResume(ctx context.Context, hostID, team string) (*proto.TeamStatus, error) {
	var out proto.TeamStatus
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamResume(team)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamUnlink removes the host's link to a team.
func (b *Backend) TeamUnlink(ctx context.Context, hostID, team string, force bool) (*proto.TeamUnlinkResult, error) {
	var out proto.TeamUnlinkResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamUnlink(proto.TeamUnlinkArgs{Team: team, Force: force})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamJoinLink redeems a team invite link on the host's daemon. The link
// carries a one-time code: it is passed through and never logged.
func (b *Backend) TeamJoinLink(ctx context.Context, hostID, link, user, display string) (*proto.TeamJoinLinkResult, error) {
	var out proto.TeamJoinLinkResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: link, User: user, Display: display})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamBoard asks the hub board of a team through the host's daemon.
func (b *Backend) TeamBoard(ctx context.Context, hostID, team, scope, group, sinceDigest string) (*proto.TeamBoardResult, error) {
	var out proto.TeamBoardResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamBoard(proto.TeamBoardArgs{Team: team, SinceDigest: sinceDigest, Scope: scope, Group: group})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamJoin joins a session to team channels.
func (b *Backend) TeamJoin(ctx context.Context, hostID string, args proto.TeamJoinArgs) (*proto.TeamJoinResult, error) {
	var out proto.TeamJoinResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamJoin(args)
		return err
	})
	if err != nil {
		return nil, err
	}
	b.kickTeams(hostID)
	return &out, nil
}

// TeamLeave removes a session from channels (none = all).
func (b *Backend) TeamLeave(ctx context.Context, hostID, name, team string, channels []string) (*proto.TeamJoinResult, error) {
	var out proto.TeamJoinResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamLeave(proto.TeamLeaveArgs{Name: name, Team: team, Channels: channels})
		return err
	})
	if err != nil {
		return nil, err
	}
	b.kickTeams(hostID)
	return &out, nil
}

// TeamLeaveGroup takes a session out of its group only.
func (b *Backend) TeamLeaveGroup(ctx context.Context, hostID, name, team, group string) (*proto.TeamJoinResult, error) {
	var out proto.TeamJoinResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamLeave(proto.TeamLeaveArgs{Name: name, Team: team, Group: group})
		return err
	})
	if err != nil {
		return nil, err
	}
	b.kickTeams(hostID)
	return &out, nil
}

// TeamRoster returns what a session sees of its team.
func (b *Backend) TeamRoster(ctx context.Context, hostID, name string) (*proto.TeamRosterResult, error) {
	var out proto.TeamRosterResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamRoster(name)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// TeamOutbox lists the outbound messages held for review.
func (b *Backend) TeamOutbox(ctx context.Context, hostID, team string) (*proto.TeamOutboxResult, error) {
	var out proto.TeamOutboxResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamOutbox(team)
		return err
	})
	if err != nil {
		return nil, err
	}
	if out.Items == nil {
		out.Items = []proto.TeamOutboxItem{}
	}
	return &out, nil
}

// TeamOutboxReview approves or drops a held message.
func (b *Backend) TeamOutboxReview(ctx context.Context, hostID string, id int64, action string) (*proto.TeamOutboxReviewResult, error) {
	var out proto.TeamOutboxReviewResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamOutboxReview(id, action)
		return err
	})
	if err != nil {
		return nil, err
	}
	b.kickTeams(hostID)
	return &out, nil
}
