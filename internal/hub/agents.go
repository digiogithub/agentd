package hub

// Team agents directory (story AGED-US-0078; design docs/design/team-channels.md
// §8): op agents lists every joined session (any caps) the caller may see, with
// the board's visibility rule. Never preview, cwd, title or screen text.

import (
	"context"
	"sort"
	"time"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// agents answers op agents for the caller. Admins see every session (board
// scope team); others the default board scope: their own sessions, sessions of
// groups they belong to and ungrouped sessions joined to a channel they may read.
func (s *Server) agents(_ context.Context, c caller, _ team.AgentsArgs) (team.AgentsResult, error) {
	head := s.head()
	if head == nil {
		return team.AgentsResult{}, proto.Errorf(proto.CodeNotReady, "agents: the team has no roster yet")
	}
	me, ok := head.MemberByUser(c.user)
	if !ok {
		return team.AgentsResult{}, proto.Errorf(proto.CodeForbidden, "agents: not a member of this team")
	}
	q := team.BoardQuery{}
	if me.IsAdmin() {
		q.Scope = team.BoardScopeTeam
	}
	type snap struct {
		user, session, group string
		channels, caps       []string
	}
	var all []snap
	s.ch.mu.Lock()
	s.ch.init()
	for u, m := range s.ch.joins {
		for name, j := range m {
			all = append(all, snap{u, name, j.group, append([]string{}, j.channels...), append([]string{}, j.caps...)})
		}
	}
	s.ch.mu.Unlock()
	s.bd.mu.Lock()
	rows := map[string]hubstore.BoardRow{}
	for u, m := range s.bd.rows {
		for name, r := range m {
			rows[u+"\x00"+name] = r
		}
	}
	s.bd.mu.Unlock()
	res := team.AgentsResult{Agents: []team.AgentInfo{}}
	s.withGroups(func(gs *team.GroupState) {
		if gs == nil {
			return
		}
		for _, sn := range all {
			if !gs.BoardVisible(c.user, q, sn.user, sn.group, sn.channels) {
				continue
			}
			if _, member := head.MemberByUser(sn.user); !member {
				continue
			}
			caps := sn.caps
			if caps == nil {
				caps = []string{}
			}
			a := team.AgentInfo{User: sn.user, Session: sn.session, Address: team.SessionAddress(s.team, sn.user, sn.session).String(),
				Channels: sn.channels, Caps: caps, Group: sn.group}
			if m, ok := head.MemberByUser(sn.user); ok {
				a.Display = m.Display
			}
			if r, ok := rows[sn.user+"\x00"+sn.session]; ok {
				a.Status, a.Attention = r.Status, r.Attention
				a.UpdatedAt = r.UpdatedAt.UTC().Format(time.RFC3339)
			}
			res.Agents = append(res.Agents, a)
		}
	})
	sort.Slice(res.Agents, func(i, j int) bool {
		a, b := res.Agents[i], res.Agents[j]
		if a.User != b.User {
			return a.User < b.User
		}
		return a.Session < b.Session
	})
	return res, nil
}
