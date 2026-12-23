package daemon

// Team ops for apps and the CLI (design docs/design/team-channels.md §16.1):
// humans only (a session caller is forbidden; relay devices pass relayGate
// first). Ops that need the hub are forwarded on a fresh stream of the team
// tunnel; signatures made by apps are carried through unchanged, after a local
// check that fails fast.

import (
	"context"
	"errors"
	"os"
	"sort"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

// teamDispatch serves a team op for who.
func (s *Server) teamDispatch(ctx context.Context, req proto.Request, who caller) (any, error) {
	if !who.human() {
		return nil, proto.Errorf(proto.CodeForbidden, "%s: only a human may use team ops", req.Op)
	}
	switch req.Op {
	case proto.OpTeamStatus:
		var a proto.TeamArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamStatusOp(a)
	case proto.OpTeamJoinLink:
		var a proto.TeamJoinLinkArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamJoinLink(ctx, a)
	case proto.OpTeamMembers:
		var a proto.TeamArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamMembers(a)
	case proto.OpTeamInvite:
		var a proto.TeamInviteArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamInvite(ctx, a)
	case proto.OpTeamPending:
		var a proto.TeamArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamPending(ctx, a)
	case proto.OpTeamRosterPropose:
		var a proto.TeamRosterProposeArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamRosterPropose(ctx, a)
	case proto.OpTeamDeviceAdd:
		var a proto.TeamDeviceAddArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamDeviceAdd(ctx, a)
	case proto.OpTeamPause, proto.OpTeamResume:
		var a proto.TeamArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamPause(a, req.Op == proto.OpTeamPause)
	case proto.OpTeamUnlink:
		var a proto.TeamUnlinkArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamUnlink(ctx, a) // teamunlink.go
	case proto.OpTeamProjects:
		var a proto.TeamProjectsArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamProjectsOp(a)
	case proto.OpTeamProjectSet:
		var a proto.TeamProjectSetArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamProjectSetOp(a)
	case proto.OpTeamProjectForget:
		var a proto.TeamProjectForgetArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamProjectForgetOp(a)
	case proto.OpTeamJoin:
		var a proto.TeamJoinArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamJoinOp(ctx, a)
	case proto.OpTeamLeave:
		var a proto.TeamLeaveArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamLeaveOp(ctx, a)
	case proto.OpTeamOutbox:
		var a proto.TeamArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamOutboxOp(ctx, a)
	case proto.OpTeamOutboxReview:
		var a proto.TeamOutboxReviewArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamOutboxReview(ctx, a)
	}
	return nil, proto.Errorf(proto.CodeInvalid, "unknown op %q", req.Op)
}

// teamPick returns the named team ("" = the only linked one).
func (s *Server) teamPick(name string) (*teamLink, error) {
	s.team.mu.Lock()
	defer s.team.mu.Unlock()
	if name != "" {
		if l := s.team.links[name]; l != nil {
			return l, nil
		}
		return nil, proto.Errorf(proto.CodeNotFound, "team: not linked to team %q", name)
	}
	switch len(s.team.links) {
	case 0:
		return nil, proto.Errorf(proto.CodeNotFound, "team: this daemon is not linked to any team (agentd team join LINK)")
	case 1:
		for _, l := range s.team.links {
			return l, nil
		}
	}
	return nil, proto.Errorf(proto.CodeInvalid, "team: linked to several teams; name one")
}

// liveTunnel returns l's live tunnel or not_ready.
func (l *teamLink) liveTunnel() (*relayclient.Tunnel, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.tunnel == nil {
		return nil, proto.Errorf(proto.CodeNotReady, "team %s: the hub link is %s", l.name, l.state)
	}
	return l.tunnel, nil
}

// teamRequireAdmin checks that our member has role admin in the head roster.
func (s *Server) teamRequireAdmin(l *teamLink, op string) error {
	m, ok := l.member(s.teamHostKey())
	if !ok || !m.IsAdmin() {
		return proto.Errorf(proto.CodeForbidden, "%s: this daemon's member is not an admin of team %s", op, l.name)
	}
	return nil
}

func (s *Server) teamStatusOf(l *teamLink) proto.TeamStatus {
	hk := s.teamHostKey()
	m, listed := l.member(hk)
	l.mu.Lock()
	defer l.mu.Unlock()
	st := proto.TeamStatus{Team: l.name, User: l.link.User, State: l.state, HubRoute: l.link.Route,
		RelayURL: l.link.RelayURL, LastError: l.lastErr,
		HostKey: hk, HostLabel: s.Cfg.Relay.HostLabel(), NextHostKey: s.teamNextHostKey()}
	if !l.since.IsZero() {
		st.Since = l.since.UTC().Format(time.RFC3339)
	}
	if l.chain != nil {
		h := l.chain.Head()
		st.RosterVersion = h.Statement.Version
		st.Members = len(h.Body.Members)
	}
	if listed {
		st.Role = m.Role
	}
	return st
}

func (s *Server) teamStatusOp(a proto.TeamArgs) (proto.TeamStatusResult, error) {
	res := proto.TeamStatusResult{Teams: []proto.TeamStatus{}}
	if a.Team != "" {
		l, err := s.teamPick(a.Team)
		if err != nil {
			return res, err
		}
		res.Teams = append(res.Teams, s.teamStatusOf(l))
		return res, nil
	}
	s.team.mu.Lock()
	links := make([]*teamLink, 0, len(s.team.links))
	for _, l := range s.team.links {
		links = append(links, l)
	}
	s.team.mu.Unlock()
	sort.Slice(links, func(i, j int) bool { return links[i].name < links[j].name })
	for _, l := range links {
		res.Teams = append(res.Teams, s.teamStatusOf(l))
	}
	return res, nil
}

// teamJoinLink redeems a team invite: Noise IKpsk2 pairing with the hub, one
// PairJoin, one PairReply; on pending it writes link.json and starts the link.
func (s *Server) teamJoinLink(ctx context.Context, a proto.TeamJoinLinkArgs) (proto.TeamJoinLinkResult, error) {
	inv, err := team.ParseInvite(a.Link)
	if err != nil {
		return proto.TeamJoinLinkResult{}, proto.WithCode(proto.CodeInvalid, err)
	}
	user := a.User
	if user == "" {
		user = teamUser()
	}
	if !team.ValidUser(user) {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeInvalid, "team: user %q must match [a-z0-9._-]{1,32}", user)
	}
	if len(a.Display) > 128 {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeInvalid, "team: display name longer than 128 bytes")
	}
	s.team.mu.Lock()
	_, linked := s.team.links[inv.Team]
	stopped := s.team.stopped
	s.team.mu.Unlock()
	root, err := s.teamRoot()
	if err != nil {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeInternal, "team: %v", err)
	}
	if p, err := config.LinkFileIn(root, inv.Team); err == nil && !linked {
		_, serr := os.Stat(p)
		linked = serr == nil
	}
	if linked {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeExists, "team: already linked to team %s", inv.Team)
	}
	if stopped {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeNotReady, "team: the daemon is shutting down")
	}
	dh, err := s.teamStaticKey()
	if err != nil {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeInternal, "team: host key: %v", err)
	}

	pctx, cancel := context.WithTimeout(ctx, teamPairTimeout)
	defer cancel()
	ws, err := relaywire.DialTunnel(pctx, inv.RelayURL, inv.Route)
	if err != nil {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeNotReady, "team: cannot reach the hub through the relay: %v", relaywire.TunnelError(err))
	}
	defer func() { _ = ws.Close() }()
	hello := relaywire.Hello{Mode: relaywire.ModePair, Invite: inv.ID, Name: user, Platform: teamPlatform}
	sec, _, err := relaywire.ClientHandshake(pctx, ws, inv.Route, inv.HubKey, dh, hello, inv.Code, nil)
	if err != nil {
		if mapped := relaywire.TunnelError(err); mapped != err {
			return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeNotReady, "team: %v", mapped)
		}
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeForbidden, "team: invite refused (unknown, used or expired)")
	}
	label := s.Cfg.Relay.HostLabel()
	if err := sec.SendJSON(pctx, team.PairJoin{T: "join", User: user, Display: a.Display, HostLabel: label}); err != nil {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeNotReady, "team: pairing: %v", err)
	}
	var rep team.PairReply
	if err := sec.RecvJSON(pctx, &rep); err != nil {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeNotReady, "team: pairing: no answer: %v", relaywire.TunnelError(err))
	}
	switch rep.T {
	case "pending":
	case "denied":
		why := rep.Error
		if why == "" {
			why = "no reason given"
		}
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeForbidden, "team: the hub denied the join: %s", why)
	default:
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeInternal, "team: unexpected pairing answer %q", rep.T)
	}
	if rep.Team != "" && rep.Team != inv.Team {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeInternal, "team: the hub answered for team %q, not %q", rep.Team, inv.Team)
	}
	lk := config.TeamLink{RelayURL: inv.RelayURL, Route: inv.Route, HubKey: team.EncodeB64(inv.HubKey), Genesis: inv.Genesis,
		User: user, Team: inv.Team, JoinedAt: time.Now().UTC().Truncate(time.Second)}
	if err := config.SaveTeamLinkIn(root, inv.Team, lk); err != nil {
		return proto.TeamJoinLinkResult{}, proto.Errorf(proto.CodeInternal, "team: save link: %v", err)
	}
	// A stale roster.json of an earlier link of the same name must not seed
	// the chain.
	if p, err := config.RosterFileIn(root, inv.Team); err == nil {
		_ = os.Remove(p)
	}
	_ = s.teamClearPaused(inv.Team)
	l := &teamLink{name: inv.Team, link: lk, state: proto.TeamPending, since: time.Now()}
	s.team.mu.Lock()
	if s.team.links == nil {
		s.team.links = map[string]*teamLink{}
	}
	s.team.links[inv.Team] = l
	s.team.mu.Unlock()
	s.Log.Info("team: joined (pending)", "team", inv.Team, "user", user)
	s.publish(proto.EvTeamStatus, "", proto.TeamEventData{Team: inv.Team, State: proto.TeamPending})
	s.teamMaybeStart(l)
	return proto.TeamJoinLinkResult{Team: inv.Team, User: user, State: proto.TeamPending}, nil
}

func teamStmtToProto(s team.SignedRoster) proto.TeamRosterStatement {
	return proto.TeamRosterStatement{Team: s.Team, Version: s.Version, Prev: s.Prev, Body: s.Body, IssuedAt: s.IssuedAt,
		KID: s.KID, Sig: s.Sig}
}

func teamStmtFromProto(p proto.TeamRosterStatement) team.SignedRoster {
	return team.SignedRoster{
		RosterStatement: team.RosterStatement{Team: p.Team, Version: p.Version, Prev: p.Prev, Body: p.Body, IssuedAt: p.IssuedAt},
		Signature:       team.Signature{KID: p.KID, Sig: p.Sig},
	}
}

func (s *Server) teamMembers(a proto.TeamArgs) (proto.TeamMembersResult, error) {
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamMembersResult{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.chain == nil {
		return proto.TeamMembersResult{}, proto.Errorf(proto.CodeNotReady, "team %s: no roster yet", l.name)
	}
	h := l.chain.Head()
	return proto.TeamMembersResult{Team: l.name, Version: h.Statement.Version, Statement: teamStmtToProto(h.Statement),
		Body: team.EncodeB64(h.Raw)}, nil
}

func (s *Server) teamInvite(ctx context.Context, a proto.TeamInviteArgs) (proto.TeamInviteResult, error) {
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamInviteResult{}, err
	}
	switch a.Role {
	case "":
		a.Role = team.RoleMember
	case team.RoleAdmin, team.RoleMember, team.RoleObserver, team.RoleGuest:
	default:
		return proto.TeamInviteResult{}, proto.Errorf(proto.CodeInvalid, "team_invite: role %q (admin, member, observer, guest)", a.Role)
	}
	if a.TTL != "" {
		if d, err := team.ParseDuration(a.TTL); err != nil || d <= 0 {
			return proto.TeamInviteResult{}, proto.Errorf(proto.CodeInvalid, "team_invite: ttl %q", a.TTL)
		}
	}
	if err := s.teamRequireAdmin(l, proto.OpTeamInvite); err != nil {
		return proto.TeamInviteResult{}, err
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamInviteResult{}, err
	}
	var res team.InviteResult
	if err := teamHubCall(ctx, tun, team.OpInvite, team.InviteArgs{Role: a.Role, TTL: a.TTL}, &res); err != nil {
		return proto.TeamInviteResult{}, err
	}
	if inv, err := team.ParseInvite(res.Link); err != nil || inv.Team != l.name {
		return proto.TeamInviteResult{}, proto.Errorf(proto.CodeInternal, "team_invite: the hub returned an invalid link")
	}
	return proto.TeamInviteResult{Link: res.Link, Expires: res.Expires}, nil
}

func (s *Server) teamPending(ctx context.Context, a proto.TeamArgs) (proto.TeamPendingResult, error) {
	res := proto.TeamPendingResult{Members: []proto.TeamPendingMember{}, Devices: []proto.TeamPendingDevice{}}
	l, err := s.teamPick(a.Team)
	if err != nil {
		return res, err
	}
	if err := s.teamRequireAdmin(l, proto.OpTeamPending); err != nil {
		return res, err
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return res, err
	}
	var hp team.PendingResult
	if err := teamHubCall(ctx, tun, team.OpPending, struct{}{}, &hp); err != nil {
		return res, err
	}
	seen := map[string]bool{}
	addDev := func(user, at string, d team.PendingDevice) {
		if seen[d.KID] {
			return
		}
		seen[d.KID] = true
		if d.User != "" {
			user = d.User
		}
		if d.Since != "" {
			at = d.Since
		}
		res.Devices = append(res.Devices, proto.TeamPendingDevice{User: user, KID: d.KID, Pub: d.Pub, Name: d.Name,
			HW: d.HW, Level: d.Level, RequestedAt: at})
	}
	// Devices lists every pending device; a member's own list is a fallback
	// for hubs that only nest them.
	for _, d := range hp.Devices {
		addDev("", "", d)
	}
	for _, m := range hp.Members {
		res.Members = append(res.Members, proto.TeamPendingMember{User: m.User, Display: m.Display, Role: m.Role,
			HostKey: m.HostKey, HostLabel: m.HostLabel, RequestedAt: m.Since})
		for _, d := range m.Devices {
			addDev(m.User, m.Since, d)
		}
	}
	return res, nil
}

// teamCheckPropose verifies a proposed roster against a copy of the chain (or
// as the genesis), without changing the link.
func (s *Server) teamCheckPropose(l *teamLink, st team.SignedRoster, body []byte) error {
	ours := s.teamHostKey()
	l.mu.Lock()
	genesis := l.link.Genesis
	var head *team.Roster
	if l.chain != nil {
		head, genesis = l.chain.Head(), l.chain.Genesis()
	}
	l.mu.Unlock()
	if head == nil {
		_, _, err := teamGenesis(genesis, st, body, ours)
		return err
	}
	cp, err := team.RestoreChain(genesis, head.Statement, head.Raw)
	if err != nil {
		return err
	}
	return cp.Accept(st, body)
}

func (s *Server) teamRosterPropose(ctx context.Context, a proto.TeamRosterProposeArgs) (proto.TeamRosterProposeResult, error) {
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamRosterProposeResult{}, err
	}
	// Once a roster exists only an admin member proposes (the app signs with
	// an admin device; the hub and every daemon verify that too). Before the
	// genesis the proposer is the bootstrap member, not in any roster yet.
	if l.version() > 0 {
		if err := s.teamRequireAdmin(l, proto.OpTeamRosterPropose); err != nil {
			return proto.TeamRosterProposeResult{}, err
		}
	}
	body, err := team.DecodeB64(a.Body)
	if err != nil {
		return proto.TeamRosterProposeResult{}, proto.Errorf(proto.CodeInvalid, "team_roster_propose: body is not base64url (no padding)")
	}
	st := teamStmtFromProto(a.Statement)
	if err := s.teamCheckPropose(l, st, body); err != nil {
		code := proto.CodeInvalid
		if errors.Is(err, team.ErrRosterOlder) || errors.Is(err, team.ErrRosterEqual) || errors.Is(err, team.ErrRosterFork) ||
			errors.Is(err, team.ErrRosterGap) {
			code = proto.CodeConflict
		} else if errors.Is(err, team.ErrNotAdmin) {
			code = proto.CodeForbidden
		}
		return proto.TeamRosterProposeResult{}, proto.Errorf(code, "team_roster_propose: %v", err)
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamRosterProposeResult{}, err
	}
	u := team.RosterUpdate{Statement: st, Body: team.EncodeB64(body)}
	var res team.RosterProposeResult
	if err := teamHubCall(ctx, tun, team.OpRosterPropose, team.RosterProposeArgs{Roster: u}, &res); err != nil {
		return proto.TeamRosterProposeResult{}, err
	}
	// The hub pushes it as a roster event too; accepting it now makes the
	// answer consistent with team_status right away.
	if _, err := s.teamAccept(l, u); err == nil {
		s.teamSetState(l, s.teamLinkState(l), "")
	}
	if res.Version == 0 {
		res.Version = st.Version
	}
	return proto.TeamRosterProposeResult{Version: res.Version}, nil
}

func (s *Server) teamDeviceAdd(ctx context.Context, a proto.TeamDeviceAddArgs) (proto.TeamDeviceAddResult, error) {
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamDeviceAddResult{}, err
	}
	spki, err := team.DecodeB64(a.Pub)
	if err != nil {
		return proto.TeamDeviceAddResult{}, proto.Errorf(proto.CodeInvalid, "team_device_add: pub is not base64url")
	}
	if _, err := team.ParsePublicKey(spki); err != nil {
		return proto.TeamDeviceAddResult{}, proto.Errorf(proto.CodeInvalid, "team_device_add: %v", err)
	}
	switch a.Level {
	case "", team.LevelStrongBox, team.LevelTEE, team.LevelSE, team.LevelSoftware:
	default:
		return proto.TeamDeviceAddResult{}, proto.Errorf(proto.CodeInvalid, "team_device_add: level %q", a.Level)
	}
	if len(a.Name) > 128 {
		return proto.TeamDeviceAddResult{}, proto.Errorf(proto.CodeInvalid, "team_device_add: name longer than 128 bytes")
	}
	kid := team.KeyID(spki)
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamDeviceAddResult{}, err
	}
	var res team.DeviceAddResult
	if err := teamHubCall(ctx, tun, team.OpDeviceAdd, team.DeviceAddArgs{Pub: a.Pub, Name: a.Name, HW: a.HW, Level: a.Level}, &res); err != nil {
		return proto.TeamDeviceAddResult{}, err
	}
	if res.KID != "" && res.KID != kid {
		return proto.TeamDeviceAddResult{}, proto.Errorf(proto.CodeInternal, "team_device_add: the hub answered another key id")
	}
	state := "pending"
	l.mu.Lock()
	if l.chain != nil {
		if _, _, ok := l.chain.Head().Body.DeviceByKID(kid); ok {
			state = "active"
		}
	}
	l.mu.Unlock()
	if res.State == "active" {
		state = "active"
	}
	return proto.TeamDeviceAddResult{KID: kid, State: state}, nil
}

func (s *Server) teamClearPaused(name string) error {
	p, err := s.teamPausedPath(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// teamPause stops (pause) or restarts (resume) a team's link. The pause is
// persisted as $STATE/team/<name>/paused, so it survives a restart.
func (s *Server) teamPause(a proto.TeamArgs, pause bool) (proto.TeamStatus, error) {
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamStatus{}, err
	}
	if pause {
		p, err := s.teamPausedPath(l.name)
		if err != nil {
			return proto.TeamStatus{}, proto.Errorf(proto.CodeInternal, "team: %v", err)
		}
		if err := writeFile0600(p, nil); err != nil {
			return proto.TeamStatus{}, proto.Errorf(proto.CodeInternal, "team: pause: %v", err)
		}
		l.stop()
		s.teamSetState(l, proto.TeamPaused, "")
		s.Log.Info("team: paused", "team", l.name)
		return s.teamStatusOf(l), nil
	}
	if tc, ok := s.Cfg.Team[l.name]; ok && !tc.IsEnabled() {
		return proto.TeamStatus{}, proto.Errorf(proto.CodeConflict, "team: "+teamDisabledNote, l.name)
	}
	if err := s.teamClearPaused(l.name); err != nil {
		return proto.TeamStatus{}, proto.Errorf(proto.CodeInternal, "team: resume: %v", err)
	}
	s.Log.Info("team: resumed", "team", l.name)
	l.mu.Lock()
	running := l.cancel != nil
	l.mu.Unlock()
	if !running {
		s.teamSetState(l, proto.TeamConnecting, "")
		s.teamMaybeStart(l)
	}
	return s.teamStatusOf(l), nil
}
