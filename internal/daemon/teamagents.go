package daemon

// Op team_agents (story AGED-US-0078): the agents (joined sessions) of the
// team members the caller may see, from the hub's op agents (older hubs: the
// board rows, partial).

import (
	"context"
	"slices"
	"strings"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

func (s *Server) teamAgentsDispatch(ctx context.Context, req proto.Request, who caller) (any, error) {
	var a proto.TeamAgentsArgs
	if err := req.DecodeArgs(&a); err != nil {
		return nil, err
	}
	var mine *joinView
	teamName := a.Team
	if who.session {
		j := s.teamJoinOf(who.id)
		if j == nil {
			return nil, proto.Errorf(proto.CodeForbidden, "not joined to a team")
		}
		mine = &joinView{channels: j.Channels, direct: joinHas(j, team.CapDirect)}
		teamName = j.Team
	}
	l, err := s.teamPick(teamName)
	if err != nil {
		return nil, err
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return nil, err
	}
	res := proto.TeamAgentsResult{Team: l.name, Agents: []proto.TeamAgent{}}
	var hub team.AgentsResult
	err = teamHubCall(ctx, tun, team.OpAgents, team.AgentsArgs{}, &hub)
	switch {
	case err == nil:
		for _, x := range hub.Agents {
			res.Agents = append(res.Agents, proto.TeamAgent{User: x.User, Display: x.Display, Session: x.Session,
				Address: x.Address, Channels: nonNil(x.Channels), Caps: nonNil(x.Caps), Group: x.Group, Status: x.Status,
				Attention: x.Attention, UpdatedAt: x.UpdatedAt})
		}
	case proto.CodeOf(err) == proto.CodeInvalid && strings.Contains(err.Error(), "unknown op"):
		res.Partial = true
		var b team.BoardResult
		if err := teamHubCall(ctx, tun, team.OpBoard, team.BoardArgs{}, &b); err != nil {
			return nil, err
		}
		for _, m := range b.Members {
			for _, bs := range m.Sessions {
				res.Agents = append(res.Agents, proto.TeamAgent{User: m.User, Display: m.Display, Session: bs.Name,
					Address: team.SessionAddress(l.name, m.User, bs.Name).String(), Channels: nonNil(bs.Channels),
					Caps: []string{}, Group: bs.Group, Status: bs.Status, Attention: bs.Attention, UpdatedAt: bs.UpdatedAt})
			}
		}
	default:
		return nil, err
	}
	if mine != nil {
		_, m, err := s.teamRoster(l)
		if err != nil {
			return nil, err
		}
		for i := range res.Agents {
			x := &res.Agents[i]
			x.Self = x.User == m.User && x.Session == who.id
			x.CanDirect = !x.Self && (x.User == m.User ||
				mine.direct && slices.ContainsFunc(x.Channels, func(c string) bool { return slices.Contains(mine.channels, c) }))
		}
	}
	return res, nil
}

type joinView struct {
	channels []string
	direct   bool
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
