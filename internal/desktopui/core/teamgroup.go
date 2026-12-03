package core

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/desktopui/devicekey"
	"github.com/digiogithub/agentd/internal/desktopui/teamadmin"
	"github.com/digiogithub/agentd/internal/desktopui/teamgroup"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// Team groups (design docs/design/team-channels.md §18). The desktop builds
// and signs the group statements with its device key (internal/desktopui/
// teamgroup); the daemon checks them again against its own fold and forwards
// them to the hub. Statements and signatures are never logged here.

// TeamGroups returns the daemon's fold of the team's groups.
func (b *Backend) TeamGroups(ctx context.Context, hostID, teamName string) (*proto.TeamGroupsResult, error) {
	var out proto.TeamGroupsResult
	err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamGroups(teamName)
		return err
	})
	if err != nil {
		return nil, err
	}
	normGroups(&out)
	return &out, nil
}

func normGroups(r *proto.TeamGroupsResult) {
	if r.Groups == nil {
		r.Groups = []proto.TeamGroup{}
	}
	for i := range r.Groups {
		g := &r.Groups[i]
		for _, l := range []*[]string{&g.Owners, &g.Members, &g.Channels, &g.Pinned} {
			if *l == nil {
				*l = []string{}
			}
		}
		if g.Pending == nil {
			g.Pending = []proto.TeamGroupRequest{}
		}
	}
	if r.Self.Groups == nil {
		r.Self.Groups = []string{}
	}
	if r.Self.Pending == nil {
		r.Self.Pending = []string{}
	}
}

// groupLedger fetches the hub's whole group ledger through the daemon.
func (b *Backend) groupLedger(ctx context.Context, hostID, teamName string) ([]team.LedgerEntry, error) {
	var out []team.LedgerEntry
	var after uint64
	for {
		var res proto.TeamGroupLedgerResult
		err := b.withClient(ctx, hostID, func(c *client.Client) (err error) {
			res, err = c.TeamGroupLedger(teamName, after)
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, raw := range res.Entries {
			var e team.LedgerEntry
			if err := json.Unmarshal(raw, &e); err != nil {
				return nil, err
			}
			out = append(out, e)
			after = e.LSeq
		}
		if !res.More || len(res.Entries) == 0 {
			return out, nil
		}
	}
}

// groupEnv loads the device key, the head roster and the ledger a statement
// is built against.
func (b *Backend) groupEnv(ctx context.Context, hostID, teamName string) (teamgroup.Env, error) {
	if b.opts.DeviceKey == nil {
		return teamgroup.Env{}, ErrNoDeviceKey
	}
	var priv *ecdsa.PrivateKey
	priv, _, err := b.opts.DeviceKey.Load()
	if errors.Is(err, devicekey.ErrNoKey) {
		return teamgroup.Env{}, ErrNoDeviceKey
	} else if err != nil {
		return teamgroup.Env{}, err
	}
	res, err := b.TeamMembers(ctx, hostID, teamName)
	if err != nil {
		return teamgroup.Env{}, err
	}
	head, err := teamadmin.ParseHead(res)
	if err != nil {
		return teamgroup.Env{}, err
	}
	entries, err := b.groupLedger(ctx, hostID, teamName)
	if err != nil {
		return teamgroup.Env{}, err
	}
	return teamgroup.Env{Priv: priv, Head: head, Entries: entries}, nil
}

// signedGroup builds a statement with fn and sends it. A statement the local
// check refuses is a proto.CodeConflict / CodeForbidden / CodeInvalid error
// (as the daemon would answer) and nothing is sent.
func (b *Backend) signedGroup(ctx context.Context, hostID, teamName string,
	fn func(env teamgroup.Env, now time.Time) (*teamgroup.Result, error)) (*proto.TeamGroupStatementResult, error) {
	env, err := b.groupEnv(ctx, hostID, teamName)
	if err != nil {
		return nil, err
	}
	r, err := fn(env, time.Now())
	if err != nil {
		if errors.Is(err, teamgroup.ErrKeyNotInRoster) {
			return nil, err
		}
		return nil, proto.Errorf(team.GroupErrorCode(err), "%v", err)
	}
	var out proto.TeamGroupStatementResult
	err = b.withClient(ctx, hostID, func(c *client.Client) (err error) {
		out, err = c.TeamGroupStatement(env.Head.Body.Team, r.Statement)
		return err
	})
	if err != nil {
		return nil, err
	}
	b.kickTeams(hostID)
	return &out, nil
}

// TeamGroupCreate signs and sends a group_create.
func (b *Backend) TeamGroupCreate(ctx context.Context, hostID, teamName, group, display, join string) (*proto.TeamGroupStatementResult, error) {
	return b.signedGroup(ctx, hostID, teamName, func(e teamgroup.Env, now time.Time) (*teamgroup.Result, error) {
		return e.Create(group, display, join, now)
	})
}

// TeamGroupJoin signs and sends a group_join.
func (b *Backend) TeamGroupJoin(ctx context.Context, hostID, teamName, group string) (*proto.TeamGroupStatementResult, error) {
	return b.signedGroup(ctx, hostID, teamName, func(e teamgroup.Env, now time.Time) (*teamgroup.Result, error) {
		return e.Join(group, now)
	})
}

// TeamGroupLeave signs and sends a group_leave (also a withdrawal).
func (b *Backend) TeamGroupLeave(ctx context.Context, hostID, teamName, group string) (*proto.TeamGroupStatementResult, error) {
	return b.signedGroup(ctx, hostID, teamName, func(e teamgroup.Env, now time.Time) (*teamgroup.Result, error) {
		return e.Leave(group, now)
	})
}

// TeamGroupApprove signs and sends a group_approve over the open request of
// user, as the freshly folded ledger has it (a request already decided is a
// conflict).
func (b *Backend) TeamGroupApprove(ctx context.Context, hostID, teamName, group, user string, approve bool) (*proto.TeamGroupStatementResult, error) {
	return b.signedGroup(ctx, hostID, teamName, func(e teamgroup.Env, now time.Time) (*teamgroup.Result, error) {
		g, ok := e.State().Group(group)
		if !ok {
			return nil, team.ErrGroupNotFound
		}
		i := slices.IndexFunc(g.Pending, func(r team.GroupRequest) bool { return r.User == user })
		if i < 0 {
			return nil, team.ErrGroupConflict
		}
		return e.Approve(group, g.Pending[i], approve, now)
	})
}
