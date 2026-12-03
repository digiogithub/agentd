package daemon

// Team board, daemon side (design docs/design/team-channels.md §13; story
// AGED-US-0060): publishes the joined sessions that have cap board to the hub
// (debounced 1 s, full list each time, never preview, cwd, title or screen
// text), serves op team_board and turns the hub's board.changed into the bus
// event team.board.

import (
	"bytes"
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/team"
)

// boardCh is the wake-up channel of l's board goroutine.
func (l *teamLink) boardCh() chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.boardKick == nil {
		l.boardKick = make(chan struct{}, 1)
	}
	return l.boardKick
}

// teamBoardKick asks the team's board goroutine to publish again (a join,
// a leave or an ended session changed what is published).
func (s *Server) teamBoardKick(teamName string) {
	s.team.mu.Lock()
	l := s.team.links[teamName]
	s.team.mu.Unlock()
	if l == nil {
		return
	}
	select {
	case l.boardCh() <- struct{}{}:
	default:
	}
}

// teamBoardKinds are the bus kinds that can change a published row.
var teamBoardKinds = []string{"task", "status", "attention", "session"}

// teamBoardRun publishes l's board while the connection lasts (ends with ctx):
// once at start, then after every relevant event of a joined session.
func (s *Server) teamBoardRun(ctx context.Context, l *teamLink, tun *relayclient.Tunnel) {
	sub, _ := s.bus.subscribe(eventFilter{kinds: teamBoardKinds}, 0, "")
	if sub == nil {
		return
	}
	defer s.bus.unsubscribe(sub)
	kick := l.boardCh()
	var timer *time.Timer
	var fire <-chan time.Time
	arm := func() {
		if fire == nil {
			timer = time.NewTimer(teamBoardDebounce)
			fire = timer.C
		}
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	var last []byte
	arm() // the first publish after (re)connecting
	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.quit:
			return
		case ev := <-sub.ch:
			if ev.Session == "" || s.teamBoardSession(l.name, ev.Session) {
				arm()
			}
		case <-kick:
			arm()
		case <-fire:
			fire = nil
			s.teamBoardPublish(ctx, l, tun, &last)
		}
	}
}

// teamBoardSession reports whether name is a session of team joined with cap board.
func (s *Server) teamBoardSession(teamName, name string) bool {
	j := s.teamJoinOf(name)
	return j != nil && j.Team == teamName && joinHas(j, team.CapBoard)
}

// teamBoardRows builds the rows to publish: one per joined session with cap
// board that still exists. No preview, cwd, title or screen text.
func (s *Server) teamBoardRows(teamName string) []team.BoardSession {
	rows := []team.BoardSession{}
	for _, j := range s.teamJoinsOf(teamName) {
		if !joinHas(j, team.CapBoard) {
			continue
		}
		e, err := s.lookup(j.Session)
		if err != nil {
			continue
		}
		bs := team.BoardSession{Name: j.Session, Tasks: []proto.Task{}}
		if e.view != nil {
			bs.Status, bs.Attention, _, _, bs.Turn = e.view.summary()
		}
		e.mu.Lock()
		bs.Tasks = append(bs.Tasks, e.tasks.tasks...)
		e.mu.Unlock()
		bs.Counts, _ = summarize(bs.Tasks)
		rows = append(rows, bs)
	}
	sort.Slice(rows, func(a, b int) bool { return rows[a].Name < rows[b].Name })
	return rows
}

func (s *Server) teamBoardPublish(ctx context.Context, l *teamLink, tun *relayclient.Tunnel, last *[]byte) {
	args := team.PublishArgs{Sessions: s.teamBoardRows(l.name)}
	b, _ := json.Marshal(args)
	if bytes.Equal(b, *last) {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, teamCallTimeout)
	defer cancel()
	if err := teamHubCall(cctx, tun, team.OpPublish, args, nil); err != nil {
		if ctx.Err() == nil {
			s.Log.Info("team: board not published", "team", l.name, "err", err)
		}
		return
	}
	*last = b
}

// teamBoardEvent publishes team.board for a hub board.changed event.
func (s *Server) teamBoardEvent(l *teamLink, data json.RawMessage) {
	var d team.BoardChangedEvent
	if json.Unmarshal(data, &d) != nil {
		return
	}
	s.publish(proto.EvTeamBoard, "", proto.TeamBoardEventData{Team: l.name, Digest: d.Digest})
}

// teamBoardDispatch serves op team_board.
func (s *Server) teamBoardDispatch(ctx context.Context, req proto.Request, who caller) (any, error) {
	if !who.human() {
		return nil, proto.Errorf(proto.CodeForbidden, "%s: only a human may use team ops", req.Op)
	}
	var a proto.TeamBoardArgs
	if err := req.DecodeArgs(&a); err != nil {
		return nil, err
	}
	l, err := s.teamPick(a.Team)
	if err != nil {
		return nil, err
	}
	// Scope rules (design §18.8): the value and the admin rule are checked
	// here; group membership is the hub's check (its fold is current).
	switch a.Scope {
	case "", proto.TeamBoardScopeGroups:
	case proto.TeamBoardScopeTeam:
		if err := s.teamRequireAdmin(l, proto.OpTeamBoard); err != nil {
			return nil, proto.Errorf(proto.CodeForbidden, "team_board: only admins see the whole team board (scope team)")
		}
	default:
		return nil, proto.Errorf(proto.CodeInvalid, "team_board: scope %q (groups, team)", a.Scope)
	}
	if a.Group != "" && !team.ValidName(a.Group) {
		return nil, proto.Errorf(proto.CodeInvalid, "team_board: bad group name %q", a.Group)
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return nil, err
	}
	var res proto.TeamBoardResult
	if err := teamHubCall(ctx, tun, team.OpBoard, team.BoardArgs{SinceDigest: a.SinceDigest, Scope: a.Scope, Group: a.Group}, &res); err != nil {
		return nil, err
	}
	res.Team = l.name
	if res.Scope == "" {
		res.Scope = a.Scope
		if res.Scope == "" {
			res.Scope = proto.TeamBoardScopeGroups
		}
	}
	if res.Group == "" {
		res.Group = a.Group
	}
	if res.Groups == nil {
		res.Groups = []string{}
	}
	if res.Members == nil {
		res.Members = []proto.TeamBoardMember{}
	}
	if res.Asks == nil {
		res.Asks = []proto.TeamBoardAsk{}
	}
	if res.Leases == nil {
		res.Leases = []proto.TeamBoardLease{}
	}
	return res, nil
}

const teamBoardDebounce = time.Second
