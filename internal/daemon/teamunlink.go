package daemon

// Op team_unlink: this daemon stops being linked to a team. It is local: the
// roster (signed by admins) still lists the member until an admin removes it,
// so the answer says so. Order: hub-side goodbyes while the tunnel is still up
// (best effort, bounded), then the local state. link.json goes first, so a
// crash half way leaves the team unlinked, never half linked.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/delivery"
	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/team"
)

// teamUnlinkHubTimeout bounds every hub call of one unlink together: a hub
// that does not answer never keeps a host in its team.
const teamUnlinkHubTimeout = 10 * time.Second

// teamUnlinkMu serializes unlinks (each is a sequence over several locks).
var teamUnlinkMu sync.Mutex

func errTeamUnlinked(name string) error {
	return proto.Errorf(proto.CodeNotFound, "team: not linked to team %q any more", name)
}

// teamOnlyAdminHost reports whether our host is the only host of an admin in
// the head roster: without it nobody could invite or sign rosters through a
// daemon any more.
func (s *Server) teamOnlyAdminHost(l *teamLink) bool {
	ours := s.teamHostKey()
	m, ok := l.member(ours)
	if !ok || !m.IsAdmin() {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.chain == nil {
		return false
	}
	for _, o := range l.chain.Head().Body.Members {
		if !o.IsAdmin() || o.Expired(time.Now()) {
			continue
		}
		for _, h := range o.Hosts {
			if h.Key != ours {
				return false
			}
		}
	}
	return true
}

func (s *Server) teamUnlink(ctx context.Context, a proto.TeamUnlinkArgs) (proto.TeamUnlinkResult, error) {
	if a.Team == "" {
		return proto.TeamUnlinkResult{}, proto.Errorf(proto.CodeInvalid, "team_unlink: name the team")
	}
	teamUnlinkMu.Lock()
	defer teamUnlinkMu.Unlock()
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamUnlinkResult{}, err
	}
	if !a.Force && s.teamOnlyAdminHost(l) {
		return proto.TeamUnlinkResult{}, proto.Errorf(proto.CodeConflict, "team_unlink: this host is the only admin host of team %s: "+
			"nobody could invite or approve members any more (force unlinks anyway)", l.name)
	}
	root, err := s.teamRoot()
	if err != nil {
		return proto.TeamUnlinkResult{}, proto.Errorf(proto.CodeInternal, "team: %v", err)
	}
	_, listed := l.member(s.teamHostKey())
	res := proto.TeamUnlinkResult{Team: l.name, Sessions: []string{}, InRoster: listed}

	// Not cancelled with the client: once started it finishes.
	ctx = context.WithoutCancel(ctx)

	// Persist first. After this the team stays unlinked whatever happens.
	l.mu.Lock()
	l.gone = true
	l.mu.Unlock()
	if p, perr := config.LinkFileIn(root, l.name); perr != nil {
		err = perr
	} else if err = os.Remove(p); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil {
		l.mu.Lock()
		l.gone = false
		l.mu.Unlock()
		return proto.TeamUnlinkResult{}, proto.Errorf(proto.CodeInternal, "team_unlink: %v", err)
	}

	// Out of the registry: no new op, join or message picks it. Its joins go
	// with it.
	s.team.mu.Lock()
	delete(s.team.links, l.name)
	s.team.mu.Unlock()
	joins := s.teamJoinsOf(l.name)
	s.team.mu.Lock()
	for _, j := range joins {
		delete(s.team.joins, j.Session)
	}
	s.teamSaveJoinsLocked()
	s.team.mu.Unlock()

	s.teamProjectsDropTeam(l.name)
	asks, aerr := s.Store.OpenTeamAsks(ctx, l.name)
	if aerr != nil {
		s.Log.Warn("team: open asks not listed", "team", l.name, "err", aerr)
	}
	if tun, terr := l.liveTunnel(); terr == nil {
		teamUnlinkGoodbye(ctx, tun, joins, asks)
	}
	l.stop()
	s.teamLeaseWake(l, "")

	dropped, derr := s.Store.FailTeam(ctx, l.name, "team unlinked")
	if derr != nil {
		s.Log.Warn("team: outbox not dropped", "team", l.name, "err", derr)
	}
	res.DroppedMessages = len(dropped)
	for _, id := range dropped {
		s.publish(proto.EvTeamOutbox, "", proto.TeamOutboxEventData{ID: id, Team: l.name, TeamState: mailbox.TeamFailed, Reason: "unlinked"})
	}
	for _, q := range asks {
		if s.teamAskUnlinked(ctx, l, q) {
			res.CancelledAsks++
		}
	}

	if p, err := config.RosterFileIn(root, l.name); err == nil {
		s.teamRemoveFile(p)
	}
	if p, err := s.teamPausedPath(l.name); err == nil {
		s.teamRemoveFile(p)
	}
	if d, err := config.TeamDirIn(root, l.name); err == nil {
		_ = os.Remove(d) // only when empty
	}

	for _, j := range joins {
		res.Sessions = append(res.Sessions, j.Session)
		s.teamUnlinkNotice(ctx, l, j.Session)
	}
	s.teamAudit("unlink", map[string]any{"team": l.name, "sessions": res.Sessions, "dropped": res.DroppedMessages,
		"asks": res.CancelledAsks, "force": a.Force})
	s.Log.Info("team: unlinked", "team", l.name, "sessions", len(res.Sessions), "dropped", res.DroppedMessages,
		"asks", res.CancelledAsks)
	s.publish(proto.EvTeamStatus, "", proto.TeamEventData{Team: l.name, State: proto.TeamUnlinked})
	return res, nil
}

// teamUnlinkNotice tells a session its team is gone.
func (s *Server) teamUnlinkNotice(ctx context.Context, l *teamLink, sess string) {
	body := fmt.Sprintf("[agentd team %s left] Your owner unlinked this host from team %s: you are no longer joined to it, its "+
		"channels and resources are gone and messages to it are refused. Unsent messages and open questions to the team were "+
		"cancelled.", l.name, l.name)
	gid := fmt.Sprintf("unlink/%s/%d", sess, time.Now().UnixNano())
	m, inserted, err := s.Store.InsertTeamNotice(ctx, l.name, sess, humanAddr(os.Getuid()), gid, "Team "+l.name+" left", body)
	if err != nil || !inserted {
		s.Log.Warn("team: unlink notice not queued", "team", l.name, "session", sess, "err", err)
		return
	}
	s.publishMail(proto.EvMailQueued, m.ID, m.Sender, m.Recipient)
	s.kick(sess)
}

func (s *Server) teamRemoveFile(p string) {
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.Log.Warn("team: state file not removed", "file", filepath.Base(p), "err", err)
	}
}

// teamUnlinkGoodbye tells the hub the sessions left and the open asks are
// cancelled. Best effort: the hub also expires the leases of a host without a
// tunnel and the asks past their TTL.
func teamUnlinkGoodbye(ctx context.Context, tun *relayclient.Tunnel, joins []*config.TeamJoin, asks []mailbox.Message) {
	cctx, cancel := context.WithTimeout(ctx, teamUnlinkHubTimeout)
	defer cancel()
	for _, q := range asks {
		if cctx.Err() != nil {
			return
		}
		_ = teamHubCall(cctx, tun, team.OpAskCancel, team.AskCancelArgs{Ask: q.GID}, nil)
	}
	for _, j := range joins {
		if cctx.Err() != nil {
			return
		}
		_ = teamHubCall(cctx, tun, team.OpLeave, team.LeaveArgs{Session: j.Session}, nil)
	}
}

// teamAskUnlinked closes the local record of an open ask as cancelled and
// hands its task back to the agent. It reports false when the answer had
// already been delivered.
func (s *Server) teamAskUnlinked(ctx context.Context, l *teamLink, q mailbox.Message) bool {
	teamAskMu.Lock()
	defer teamAskMu.Unlock()
	if cur, err := s.Store.Get(ctx, q.ID); err != nil {
		return false
	} else if cur.State == mailbox.StateReplied {
		// The hub's ask.cancelled event was faster than us, or an answer was.
		_, err := s.Store.ByGID(ctx, l.name, q.GID+"/"+team.AskCancelled)
		return err == nil
	}
	m, inserted, err := s.Store.InsertTeamAnswer(ctx, q, humanAddr(os.Getuid()), q.GID+"/"+team.AskCancelled,
		delivery.TeamAskClosed(q.ID, team.AskCancelled))
	if err != nil || !inserted {
		return false
	}
	s.teamAskRestoreTask(q.Sender, q.Task)
	s.publishMail(proto.EvMailQueued, m.ID, m.Sender, m.Recipient)
	s.kick(q.Sender)
	return true
}
