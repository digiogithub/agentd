package daemon

// Team groups, member daemon side (design docs/design/team-channels.md §18,
// story AGED-US-0071):
//
//   - the group ledger: fetched whole after every (re)connection (hub op
//     group_ledger from after_lseq 0, paged), folded with the roster head
//     (team.FoldGroups), then followed incrementally on hub group events
//     (team.GroupState.Append; any surprise refolds from scratch). Every
//     accepted roster version refolds (teamAccept). Memory only: a restarted
//     daemon fetches it again; until then group checks answer not_ready.
//   - ops team_groups (the daemon's own fold), team_group_statement (an
//     app-signed statement checked with GroupState.Check before it is
//     forwarded) and team_group_ledger (the hub's raw entries).
//   - prune: when this daemon's user stops being a member of the group a
//     session joined (ledger or roster change), the session loses the group
//     and its channels (team-wide channels stay; none left = it leaves the
//     team) and gets a team notice.
//   - bus event team.group (one per hub group event and after our own
//     statement); push team_group_request lives in push.go's tap.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/session"
	"github.com/digiogithub/agentd/internal/team"
)

// teamLedgerPages bounds one full fetch (65536 entries / 1000 per page).
const teamLedgerPages = team.MaxLedgerEntries/team.MaxLedgerFetch + 2

// refoldLocked folds the roster head with the known ledger (l.mu held, or l
// not shared yet). No roster = no groups.
func (l *teamLink) refoldLocked() {
	if l.chain == nil {
		l.groups = nil
		return
	}
	body := l.chain.Head().Body
	l.groups = team.FoldGroups(&body, l.ledger)
}

// withGroups runs f with l's fold under l.mu (gs is nil before the first
// roster). f must not keep gs.
func (l *teamLink) withGroups(f func(gs *team.GroupState, loaded bool)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f(l.groups, l.ledgerLoaded)
}

// teamGroupsUnsupported reports a hub that has no group ops (older hub): its
// ledger is empty by definition.
func teamGroupsUnsupported(err error) bool {
	return proto.CodeOf(err) == proto.CodeInvalid && strings.Contains(err.Error(), "unknown op")
}

// teamLedgerFetch pages group_ledger from after.
func teamLedgerFetch(ctx context.Context, tun *relayclient.Tunnel, after uint64) ([]team.LedgerEntry, error) {
	var out []team.LedgerEntry
	for range teamLedgerPages {
		var res team.GroupLedgerResult
		if err := teamHubCall(ctx, tun, team.OpGroupLedger, team.GroupLedgerArgs{AfterLSeq: after}, &res); err != nil {
			return nil, err
		}
		for _, e := range res.Entries {
			if e.LSeq <= after {
				return nil, proto.Errorf(proto.CodeInternal, "team: hub group_ledger: lseq %d after %d", e.LSeq, after)
			}
			after = e.LSeq
			out = append(out, e)
		}
		if !res.More || len(res.Entries) == 0 {
			return out, nil
		}
	}
	return nil, proto.Errorf(proto.CodeInternal, "team: hub group_ledger: too many pages")
}

// teamLedgerFull fetches the whole ledger and refolds.
func (s *Server) teamLedgerFull(ctx context.Context, l *teamLink, tun *relayclient.Tunnel) error {
	l.ledgerMu.Lock()
	defer l.ledgerMu.Unlock()
	return s.teamLedgerFullLocked(ctx, l, tun)
}

func (s *Server) teamLedgerFullLocked(ctx context.Context, l *teamLink, tun *relayclient.Tunnel) error {
	entries, err := teamLedgerFetch(ctx, tun, 0)
	if err != nil {
		if !teamGroupsUnsupported(err) {
			return err
		}
		entries = nil
	}
	l.mu.Lock()
	l.ledger, l.ledgerLoaded = entries, true
	l.refoldLocked()
	problems := 0
	if l.groups != nil {
		problems = len(l.groups.Problems())
	}
	l.mu.Unlock()
	if problems > 0 {
		s.Log.Warn("team: group ledger chain problems (entries ignored)", "team", l.name, "problems", problems)
	}
	return nil
}

// teamLedgerSync fetches the entries after the last known one and applies
// them (a full fetch when the ledger was never loaded). An entry the
// incremental check refuses makes a refold from scratch: the fold of the
// whole ledger is the reference.
func (s *Server) teamLedgerSync(ctx context.Context, l *teamLink, tun *relayclient.Tunnel) error {
	l.ledgerMu.Lock()
	defer l.ledgerMu.Unlock()
	l.mu.Lock()
	loaded := l.ledgerLoaded
	var after uint64
	if n := len(l.ledger); n > 0 {
		after = l.ledger[n-1].LSeq
	}
	l.mu.Unlock()
	if !loaded {
		return s.teamLedgerFullLocked(ctx, l, tun)
	}
	entries, err := teamLedgerFetch(ctx, tun, after)
	if err != nil {
		if teamGroupsUnsupported(err) {
			return nil
		}
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	refold := false
	for _, e := range entries {
		l.ledger = append(l.ledger, e)
		if l.groups == nil || refold {
			continue
		}
		if _, err := l.groups.Append(e, time.Time{}); err != nil {
			refold = true
		}
	}
	if refold {
		l.refoldLocked()
	}
	return nil
}

// teamGroupEvent handles a hub group event: sync the ledger (entries), then
// publish team.group and prune.
func (s *Server) teamGroupEvent(ctx context.Context, l *teamLink, tun *relayclient.Tunnel, data json.RawMessage) {
	var ev team.GroupEvent
	if err := json.Unmarshal(data, &ev); err != nil || ev.Type == "" {
		s.Log.Warn("team: bad group event", "team", l.name)
		return
	}
	// A roster change may purge or truncate chains on the hub (remaining
	// lseqs unchanged): rebuild from a full fetch. Entries are incremental.
	var err error
	if ev.Type == team.GroupEventRoster {
		err = s.teamLedgerFull(ctx, l, tun)
	} else {
		err = s.teamLedgerSync(ctx, l, tun)
	}
	if err != nil && ctx.Err() == nil {
		s.Log.Info("team: group ledger not synced", "team", l.name, "err", err)
	}
	s.publish(proto.EvTeamGroup, "", proto.TeamGroupEventData{Team: l.name, LSeq: ev.LSeq, Type: ev.Type, Group: ev.Group,
		User: ev.User, Member: ev.Member, State: ev.State})
	s.teamGroupsPrune(ctx, l)
}

// ---- ops ----

// teamGroupDispatch serves team_groups, team_group_statement and
// team_group_ledger (humans only; relay devices passed relayGate).
func (s *Server) teamGroupDispatch(ctx context.Context, req proto.Request, who caller) (any, error) {
	if !who.human() {
		return nil, proto.Errorf(proto.CodeForbidden, "%s: only a human may use team ops", req.Op)
	}
	switch req.Op {
	case proto.OpTeamGroups:
		var a proto.TeamGroupsArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamGroupsOp(a)
	case proto.OpTeamGroupStatement:
		var a proto.TeamGroupStatementArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamGroupStatementOp(ctx, a)
	case proto.OpTeamGroupLedger:
		var a proto.TeamGroupLedgerArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamGroupLedgerOp(ctx, a)
	}
	return nil, proto.Errorf(proto.CodeInvalid, "unknown op %q", req.Op)
}

func errLedgerNotLoaded(teamName string) error {
	return proto.Errorf(proto.CodeNotReady, "team %s: the group ledger is not loaded yet (the hub link must connect once)", teamName)
}

func groupsToProto(teamName string, gs *team.GroupState, r team.GroupsResult) proto.TeamGroupsResult {
	out := proto.TeamGroupsResult{Team: teamName, RosterVersion: r.RosterVersion, LSeq: r.LSeq, GroupsCreate: r.GroupsCreate,
		CanCreate: r.CanCreate, Groups: make([]proto.TeamGroup, 0, len(r.Groups)),
		Self: proto.TeamGroupSelf{User: r.Self.User, Groups: r.Self.Groups, Pending: r.Self.Pending, NextSeq: r.Self.NextSeq,
			NextPrev: r.Self.NextPrev}}
	for _, g := range r.Groups {
		pg := proto.TeamGroup{Name: g.Name, Display: g.Display, Join: g.Join, Source: g.Source, Owners: g.Owners,
			Members: g.Members, Pending: make([]proto.TeamGroupRequest, 0, len(g.Pending)), Channels: g.Channels}
		for _, p := range g.Pending {
			pg.Pending = append(pg.Pending, proto.TeamGroupRequest{User: p.User, Request: p.Request, At: p.At, LSeq: p.LSeq})
		}
		if pg.Owners == nil {
			pg.Owners = []string{}
		}
		if pg.Members == nil {
			pg.Members = []string{}
		}
		if pg.Channels == nil {
			pg.Channels = []string{}
		}
		if pg.Pinned = gs.Pinned(g.Name); pg.Pinned == nil {
			pg.Pinned = []string{}
		}
		out.Groups = append(out.Groups, pg)
	}
	return out
}

func (s *Server) teamGroupsOp(a proto.TeamGroupsArgs) (proto.TeamGroupsResult, error) {
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamGroupsResult{}, err
	}
	_, m, err := s.teamRoster(l)
	if err != nil {
		return proto.TeamGroupsResult{}, err
	}
	var res proto.TeamGroupsResult
	err = errLedgerNotLoaded(l.name)
	l.withGroups(func(gs *team.GroupState, loaded bool) {
		if gs != nil && loaded {
			res, err = groupsToProto(l.name, gs, gs.Result(m.User)), nil
		}
	})
	return res, err
}

// teamGroupCode maps a local group check error onto a coded error.
func teamGroupCode(op string, err error) error {
	code := team.GroupErrorCode(err)
	if code == "" {
		code = proto.CodeInvalid
	}
	return proto.Errorf(code, "%s: %v", op, err)
}

func (s *Server) teamGroupStatementOp(ctx context.Context, a proto.TeamGroupStatementArgs) (proto.TeamGroupStatementResult, error) {
	const op = proto.OpTeamGroupStatement
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamGroupStatementResult{}, err
	}
	var st team.SignedGroupStatement
	if len(a.Statement) == 0 {
		return proto.TeamGroupStatementResult{}, proto.Errorf(proto.CodeInvalid, "%s: statement required", op)
	}
	if err := json.Unmarshal(a.Statement, &st); err != nil {
		return proto.TeamGroupStatementResult{}, proto.Errorf(proto.CodeInvalid, "%s: bad statement: %v", op, err)
	}
	_, m, err := s.teamRoster(l)
	if err != nil {
		return proto.TeamGroupStatementResult{}, err
	}
	refused := func(err error) error {
		s.teamAudit("group_statement_refused", map[string]any{"team": l.name, "type": st.Kind, "group": st.Group,
			"user": st.User, "kid": st.KID, "code": proto.CodeOf(err)})
		return err
	}
	if st.User != m.User {
		return proto.TeamGroupStatementResult{}, refused(proto.Errorf(proto.CodeForbidden,
			"%s: the statement must be signed for %s (this daemon's team user), not %q", op, m.User, st.User))
	}
	if st.Team != l.name {
		return proto.TeamGroupStatementResult{}, refused(proto.Errorf(proto.CodeInvalid, "%s: statement for team %q, not %s", op, st.Team, l.name))
	}
	// The daemon's own fold refuses what the hub would refuse: chain head,
	// a device of the signer, signature, freshness, an effect.
	err = errLedgerNotLoaded(l.name)
	l.withGroups(func(gs *team.GroupState, loaded bool) {
		if gs == nil || !loaded {
			return
		}
		if _, cerr := gs.Check(st, time.Now()); cerr != nil {
			err = teamGroupCode(op, cerr)
			return
		}
		err = nil
	})
	if err != nil {
		return proto.TeamGroupStatementResult{}, refused(err)
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamGroupStatementResult{}, err
	}
	var hr team.GroupStatementResult
	if err := teamHubCall(ctx, tun, team.OpGroupStatement, team.GroupStatementArgs{Statement: st}, &hr); err != nil {
		return proto.TeamGroupStatementResult{}, refused(err)
	}
	if hr.Type == "" {
		hr.Type, hr.Group, hr.User, hr.Member = st.Kind, st.Group, st.User, st.Member
	}
	s.teamAudit("group_statement", map[string]any{"team": l.name, "lseq": hr.LSeq, "type": hr.Type, "group": hr.Group,
		"user": hr.User, "member": hr.Member, "kid": st.KID, "state": hr.State})
	s.Log.Info("team: group statement accepted", "team", l.name, "type", hr.Type, "group", hr.Group, "state", hr.State, "lseq", hr.LSeq)
	if err := s.teamLedgerSync(ctx, l, tun); err != nil {
		s.Log.Info("team: group ledger not synced", "team", l.name, "err", err)
	}
	s.publish(proto.EvTeamGroup, "", proto.TeamGroupEventData{Team: l.name, LSeq: hr.LSeq, Type: hr.Type, Group: hr.Group,
		User: hr.User, Member: hr.Member, State: hr.State})
	s.teamGroupsPrune(ctx, l)
	return proto.TeamGroupStatementResult{Team: l.name, LSeq: hr.LSeq, Type: hr.Type, Group: hr.Group, User: hr.User,
		Member: hr.Member, State: hr.State}, nil
}

func (s *Server) teamGroupLedgerOp(ctx context.Context, a proto.TeamGroupLedgerArgs) (proto.TeamGroupLedgerResult, error) {
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamGroupLedgerResult{}, err
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamGroupLedgerResult{}, err
	}
	// Entries are passed through unchanged (apps verify them themselves).
	var hr struct {
		Entries []json.RawMessage `json:"entries"`
		Head    uint64            `json:"head"`
		More    bool              `json:"more,omitempty"`
	}
	if err := teamHubCall(ctx, tun, team.OpGroupLedger, team.GroupLedgerArgs{AfterLSeq: a.AfterLSeq}, &hr); err != nil {
		return proto.TeamGroupLedgerResult{}, err
	}
	if hr.Entries == nil {
		hr.Entries = []json.RawMessage{}
	}
	return proto.TeamGroupLedgerResult{Team: l.name, Entries: hr.Entries, Head: hr.Head, More: hr.More}, nil
}

// ---- sessions ----

// teamGroupOfChannel is the group a joined channel belongs to in gs ("" =
// team-wide or unknown).
func teamGroupOfChannel(gs *team.GroupState, ch string) string {
	if gs == nil {
		return ""
	}
	return gs.ChannelGroup(ch)
}

// dropGroupChannels removes group's channels from chans: the implicit
// channel (named like the group), and every channel gs places in that group.
func dropGroupChannels(gs *team.GroupState, chans []string, group string) []string {
	return slices.DeleteFunc(slices.Clone(chans), func(c string) bool {
		return c == group || teamGroupOfChannel(gs, c) == group
	})
}

// teamJoinChannels applies a join request's group and channels to j (design
// §18.7): an omitted group keeps the session's current one, another group
// replaces it and drops the old group's channels; every requested channel
// must be team-wide or one of the group's, readable by user. A refusal while
// the ledger is not loaded is not_ready (the fold may miss ledger groups).
func (s *Server) teamJoinChannels(l *teamLink, user string, j *config.TeamJoin, spec proto.TeamJoinSpec) error {
	group := j.Group
	if spec.Group != "" {
		group = spec.Group
	}
	chans := make([]string, 0, len(spec.Channels))
	for _, ch := range spec.Channels {
		chans = append(chans, strings.TrimPrefix(ch, "#"))
	}
	err := proto.Errorf(proto.CodeNotReady, "team %s: no roster yet", l.name)
	l.withGroups(func(gs *team.GroupState, loaded bool) {
		if gs == nil {
			return
		}
		if cerr := gs.CheckSessionJoin(user, group, chans); cerr != nil {
			if !loaded {
				err = errLedgerNotLoaded(l.name)
				return
			}
			err = teamGroupCode("team_join", cerr)
			return
		}
		err = nil
		if j.Group != "" && group != j.Group {
			j.Channels = dropGroupChannels(gs, j.Channels, j.Group)
		}
	})
	if err != nil {
		return err
	}
	for _, ch := range chans {
		if !slices.Contains(j.Channels, ch) {
			j.Channels = append(j.Channels, ch)
		}
	}
	if len(j.Channels) == 0 {
		return proto.Errorf(proto.CodeInvalid, "team_join: name at least one channel of group %s or of the team", group)
	}
	sort.Strings(j.Channels)
	j.Group = group
	return nil
}

// teamLeaveGroup is team_leave {group}: the session leaves its current
// group only (that group's channels and any channels named go, team-wide
// channels stay; none left = it leaves the team). The hub join is re-sent
// with group empty (design §18.7).
func (s *Server) teamLeaveGroup(ctx context.Context, j *config.TeamJoin, a proto.TeamLeaveArgs) (proto.TeamJoinResult, error) {
	if a.Group != j.Group {
		return proto.TeamJoinResult{}, proto.Errorf(proto.CodeConflict, "team_leave: %s is not joined to group %s", a.Name, a.Group)
	}
	l, err := s.teamPick(j.Team)
	if err != nil {
		return proto.TeamJoinResult{}, err
	}
	var rest []string
	l.withGroups(func(gs *team.GroupState, _ bool) { rest = dropGroupChannels(gs, j.Channels, j.Group) })
	for _, c := range a.Channels {
		rest = slices.DeleteFunc(rest, func(x string) bool { return x == strings.TrimPrefix(c, "#") })
	}
	var drop []string
	for _, c := range j.Channels {
		if !slices.Contains(rest, c) {
			drop = append(drop, c)
		}
	}
	s.team.mu.Lock()
	cur := s.team.joins[a.Name]
	if cur == nil || cur.Group != a.Group {
		s.team.mu.Unlock()
		return proto.TeamJoinResult{}, proto.Errorf(proto.CodeConflict, "team_leave: %s is not joined to group %s", a.Name, a.Group)
	}
	if len(rest) == 0 {
		delete(s.team.joins, a.Name)
	} else {
		cur.Group, cur.Channels = "", slices.Clone(rest)
	}
	s.teamSaveJoinsLocked()
	s.team.mu.Unlock()
	j.Group, j.Channels = "", rest
	if len(rest) == 0 {
		s.teamForwardLeave(ctx, j.Team, a.Name, nil)
		j.Channels = []string{}
	} else if tun, err := l.liveTunnel(); err == nil {
		if err := teamHubCall(ctx, tun, team.OpJoin, teamHubJoin(j), nil); err != nil {
			s.Log.Info("team: group leave not forwarded", "team", j.Team, "session", a.Name, "err", err)
		}
	}
	s.teamBoardKick(j.Team)
	s.Log.Info("team: session left its group", "team", j.Team, "session", a.Name, "group", a.Group, "channels", drop)
	s.teamAudit("leave", map[string]any{"team": j.Team, "session": a.Name, "group": a.Group, "channels": drop})
	return joinResult(j), nil
}

// teamGroupsPrune leaves the group of every session whose group this
// daemon's user no longer belongs to (design §18.7). Only with a loaded
// ledger: an unloaded fold would drop ledger groups by mistake.
func (s *Server) teamGroupsPrune(ctx context.Context, l *teamLink) {
	m, ok := l.member(s.teamHostKey())
	if !ok {
		return
	}
	type pruned struct {
		join         string
		group        string
		drop, rest   []string
		left, record bool
	}
	var todo []pruned
	for _, j := range s.teamJoinsOf(l.name) {
		if j.Group == "" {
			continue
		}
		var p *pruned
		l.withGroups(func(gs *team.GroupState, loaded bool) {
			if gs == nil || !loaded || gs.IsMember(m.User, j.Group) {
				return
			}
			rest := dropGroupChannels(gs, j.Channels, j.Group)
			var drop []string
			for _, c := range j.Channels {
				if !slices.Contains(rest, c) {
					drop = append(drop, c)
				}
			}
			p = &pruned{join: j.Session, group: j.Group, drop: drop, rest: rest}
		})
		if p == nil {
			continue
		}
		// Apply only if the record still names that group.
		s.team.mu.Lock()
		cur := s.team.joins[p.join]
		if cur != nil && cur.Team == l.name && cur.Group == p.group {
			p.record = true
			if len(p.rest) == 0 {
				delete(s.team.joins, p.join)
				p.left = true
			} else {
				cur.Group, cur.Channels = "", slices.Clone(p.rest)
			}
			s.teamSaveJoinsLocked()
		}
		s.team.mu.Unlock()
		if p.record {
			todo = append(todo, *p)
		}
	}
	if len(todo) == 0 {
		return
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), teamCallTimeout)
	defer cancel()
	for _, p := range todo {
		s.Log.Info("team: session left its group (owner no longer a member)", "team", l.name, "session", p.join,
			"group", p.group, "channels", p.drop, "left_team", p.left)
		s.teamAudit("group_pruned", map[string]any{"team": l.name, "session": p.join, "group": p.group, "channels": p.drop,
			"left_team": p.left})
		// The hub prunes its own record too; telling it keeps both equal.
		if p.left {
			s.teamForwardLeave(cctx, l.name, p.join, nil)
		} else if j := s.teamJoinOf(p.join); j != nil {
			if tun, err := l.liveTunnel(); err == nil {
				if err := teamHubCall(cctx, tun, team.OpJoin, team.JoinArgs{Session: j.Session, Channels: j.Channels,
					Caps: j.Caps, Delivery: j.Delivery}, nil); err != nil {
					s.Log.Info("team: pruned join not forwarded", "team", l.name, "session", p.join, "err", err)
				}
			}
		}
		s.teamBoardKick(l.name)
		s.teamGroupNotice(cctx, l, m.User, p.join, p.group, p.drop, p.rest)
	}
}

// teamGroupNotice tells a session it lost its group.
func (s *Server) teamGroupNotice(ctx context.Context, l *teamLink, user, sess, group string, drop, rest []string) {
	hash := func(cs []string) string {
		out := make([]string, len(cs))
		for i, c := range cs {
			out[i] = "#" + c
		}
		if len(out) == 0 {
			return "none"
		}
		return strings.Join(out, ", ")
	}
	body := fmt.Sprintf("[agentd team group %s left] Your owner @%s is no longer a member of group %s in team %s: "+
		"you were removed from the group and its channels (%s).", group, user, group, l.name, hash(drop))
	if len(rest) == 0 {
		body += " You are no longer joined to the team."
	} else {
		body += " You stay in the team-wide channels " + hash(rest) + "."
	}
	gid := fmt.Sprintf("group/%s/left/%s/%d", group, sess, time.Now().UnixNano())
	msg, inserted, err := s.Store.InsertTeamNotice(ctx, l.name, sess, humanAddr(os.Getuid()), gid, "Team "+l.name+" group "+group, body)
	if err != nil {
		s.Log.Warn("team: group notice not queued", "team", l.name, "session", sess, "err", err)
		return
	}
	if !inserted {
		return
	}
	s.publishMail(proto.EvMailQueued, msg.ID, msg.Sender, msg.Recipient)
	if e, err := s.lookup(sess); err == nil && e.sess.State() != session.StateExited {
		s.kick(sess)
	}
}

// teamGroupBriefing is the group part of a join briefing ("" = no group).
func (s *Server) teamGroupBriefing(l *teamLink, group string) string {
	if group == "" {
		return ""
	}
	var display string
	var chans []string
	l.withGroups(func(gs *team.GroupState, _ bool) {
		if gs == nil {
			return
		}
		if g, ok := gs.Group(group); ok {
			display = g.Display
		}
		chans = gs.GroupChannels(group)
	})
	for i, c := range chans {
		chans[i] = "#" + c
	}
	name := group
	if display != "" {
		name += " (" + display + ")"
	}
	return fmt.Sprintf("Group: %s. Group channels: %s (only members of the group read them; your board row is shown to the group).\n",
		name, strings.Join(chans, ", "))
}
