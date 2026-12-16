package daemon

// Assigning @user team messages to an agent (AGED-US-0080, plan
// docs/plans/agentd/team-agents-assign_plan.md C). A message sent to a person
// (team:<t>/@user) is stored in the human mailbox; team_message_assign
// re-addresses it to a running session (joining it to the team and channels
// when needed) so the delivery loop types the team notice and the session
// answers with reply (outbox, reply_to = the copy's gid). team_message_dismiss
// marks it read. Humans and owner relay devices only; a session is forbidden.

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/session"
	"github.com/digiogithub/agentd/internal/team"
)

// teamDirectSender parses the sender of an inbound team message (the origin
// address team:<t>/<user>/<session>).
func teamDirectSender(from string) (team.Address, bool) {
	a, err := team.ParseAddress(from)
	if err != nil || a.Kind != team.AddrSession {
		return team.Address{}, false
	}
	return a, true
}

func (s *Server) teamAssignDispatch(ctx context.Context, req proto.Request, who caller) (any, error) {
	if !who.human() {
		return nil, proto.Errorf(proto.CodeForbidden, "%s: only a human may assign team messages", req.Op)
	}
	switch req.Op {
	case proto.OpTeamMessageAssign:
		var a proto.TeamMessageAssignArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamMessageAssign(ctx, who, a)
	default:
		var a proto.TeamMessageDismissArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamMessageDismiss(ctx, who, a)
	}
}

// teamDirectMessage returns the unread team message id of who's mailbox, or
// the coded error: not_found (no such team message of this mailbox) and
// conflict (already read, answered or assigned).
func (s *Server) teamDirectMessage(ctx context.Context, op string, who caller, id int64) (mailbox.Message, error) {
	m, err := s.Store.Get(ctx, id)
	if err != nil {
		return mailbox.Message{}, mailboxErr(err, id, who.id)
	}
	if m.Origin != "" && m.Kind == "" && m.Recipient != who.id && !strings.HasPrefix(m.Recipient, "human:") {
		return mailbox.Message{}, proto.Errorf(proto.CodeConflict, "%s: #%d was already assigned to %s", op, id, m.Recipient)
	}
	if m.Origin == "" || m.Kind != "" || m.Recipient != who.id {
		return mailbox.Message{}, proto.Errorf(proto.CodeNotFound, "%s: #%d is not a team message of your mailbox", op, id)
	}
	if !m.Unread() {
		return mailbox.Message{}, proto.Errorf(proto.CodeConflict, "%s: #%d was already handled (%s)", op, id, m.State)
	}
	return m, nil
}

func (s *Server) teamMessageAssign(ctx context.Context, who caller, a proto.TeamMessageAssignArgs) (proto.TeamMessageAssignResult, error) {
	const op = proto.OpTeamMessageAssign
	if a.ID <= 0 || a.Name == "" {
		return proto.TeamMessageAssignResult{}, proto.Errorf(proto.CodeInvalid, "%s: id and name are required", op)
	}
	m, err := s.teamDirectMessage(ctx, op, who, a.ID)
	if err != nil {
		return proto.TeamMessageAssignResult{}, err
	}
	e, err := s.lookup(a.Name)
	if err != nil {
		return proto.TeamMessageAssignResult{}, err
	}
	if e.sess.State() != session.StateRunning {
		return proto.TeamMessageAssignResult{}, proto.Errorf(proto.CodeExited, "%s: session %q has exited", op, a.Name)
	}
	teamName := mailbox.TeamOf(m.Origin)
	l, err := s.teamPick(teamName)
	if err != nil {
		return proto.TeamMessageAssignResult{}, err
	}
	from, _ := teamDirectSender(m.Origin)
	res := proto.TeamMessageAssignResult{ID: m.ID, Session: a.Name}
	j := s.teamJoinOf(a.Name)
	switch {
	case j != nil && j.Team != l.name:
		return res, proto.Errorf(proto.CodeConflict, "%s: %s is already joined to team %s (one team per session)", op, a.Name, j.Team)
	case j == nil:
		spec := proto.TeamJoinSpec{Team: l.name, Channels: a.Channels, Caps: append(slices.Clone(team.DefaultCaps), team.CapDirect)}
		if len(spec.Channels) == 0 {
			dir := s.teamProjectDir(a.Name)
			if p, ok := s.teamProjectsRead().Projects[dir]; ok && dir != "" && p.Team == l.name {
				spec = projectSpec(p)
				if !slices.Contains(spec.Caps, team.CapDirect) {
					spec.Caps = append(spec.Caps, team.CapDirect)
				}
			}
		}
		if len(spec.Channels) == 0 {
			return res, proto.Errorf(proto.CodeInvalid, "%s: channels required (%s is not joined to team %s and the project has no remembered channels)", op, a.Name, l.name)
		}
		if _, err := s.teamJoinOp(ctx, proto.TeamJoinArgs{Name: a.Name, TeamJoinSpec: spec}); err != nil {
			return res, err
		}
		res.Joined = true
	case !joinHas(j, team.CapDirect):
		spec := proto.TeamJoinSpec{Team: l.name, Caps: append(slices.Clone(j.Caps), team.CapDirect)}
		if _, err := s.teamJoinOp(ctx, proto.TeamJoinArgs{Name: a.Name, TeamJoinSpec: spec}); err != nil {
			return res, err
		}
		res.Joined = true
	}
	if _, err := s.Store.Reassign(ctx, m.ID, who.id, a.Name); err != nil {
		if errors.Is(err, mailbox.ErrNotAssignable) {
			return res, proto.Errorf(proto.CodeConflict, "%s: #%d was already handled", op, m.ID)
		}
		return res, mailboxErr(err, m.ID, who.id)
	}
	if nj := s.teamJoinOf(a.Name); nj != nil {
		res.Channels = nj.Channels
	}
	if res.Channels == nil {
		res.Channels = []string{}
	}
	s.pushd.resolve(teamDirectPushKey(l.name, from.User), m.ID, proto.PushTeamDirect)
	s.publishMail(proto.EvMailQueued, m.ID, m.Sender, a.Name)
	s.kick(a.Name)
	s.teamAudit("team_message_assign", map[string]any{"team": l.name, "id": m.ID, "from": m.Origin, "session": a.Name,
		"joined": res.Joined, "channels": res.Channels, "via": who.via})
	s.Log.Info("team: message assigned", "team", l.name, "id", m.ID, "session", a.Name, "joined", res.Joined)
	return res, nil
}

func (s *Server) teamMessageDismiss(ctx context.Context, who caller, a proto.TeamMessageDismissArgs) (proto.TeamMessageDismissResult, error) {
	const op = proto.OpTeamMessageDismiss
	m, err := s.teamDirectMessage(ctx, op, who, a.ID)
	if err != nil {
		return proto.TeamMessageDismissResult{}, err
	}
	if _, err := s.Store.MarkRead(ctx, who.id, m.ID); err != nil {
		return proto.TeamMessageDismissResult{}, mailboxErr(err, m.ID, who.id)
	}
	teamName := mailbox.TeamOf(m.Origin)
	if from, ok := teamDirectSender(m.Origin); ok {
		s.pushd.resolve(teamDirectPushKey(teamName, from.User), m.ID, proto.PushTeamDirect)
	}
	s.publishMail(proto.EvMailRead, m.ID, m.Sender, m.Recipient)
	s.teamAudit("team_message_dismiss", map[string]any{"team": teamName, "id": m.ID, "from": m.Origin, "via": who.via})
	return proto.TeamMessageDismissResult{ID: m.ID}, nil
}

// boardTeamMessages lists the unread team messages of mailbox rcpt for the
// board (oldest first, capped).
func (s *Server) boardTeamMessages(ctx context.Context, rcpt string) ([]proto.BoardTeamMessage, error) {
	ms, err := s.Store.TeamMessagesFor(ctx, rcpt, proto.MaxBoardTeamMessages)
	if err != nil {
		return nil, err
	}
	out := make([]proto.BoardTeamMessage, 0, len(ms))
	for _, m := range ms {
		from, ok := teamDirectSender(m.Origin)
		if !ok {
			continue
		}
		out = append(out, proto.BoardTeamMessage{ID: m.ID, Team: from.Team, From: m.Origin, FromUser: from.User,
			FromSession: from.Session, Subject: m.Subject, Body: m.Body, CreatedAt: m.CreatedAt})
	}
	return out, nil
}
