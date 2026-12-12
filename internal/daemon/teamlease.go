package daemon

// Team shared resources (leases), member daemon side (design
// docs/design/team-channels.md §12, §16, §16.1), story AGED-US-0062.
//
//   - session ops team_lease_acquire / _acquire_all / _renew / _release /
//     _respond (a joined session with cap resources): forwarded to the hub
//     with the session filled in. acquire may wait (Wait seconds) for a
//     queued request: hub lease.* events about that lease wake the waiter,
//     which re-reads the hub's listing.
//   - team_leases (humans, owner relay devices, joined sessions) passes the
//     hub listing through; team_lease_force (humans, owner relay devices)
//     checks the app-signed force_release locally (team.CheckForceRelease,
//     like team_ask_confirm) before the hub does, audited.
//   - hub lease.* events become team.lease bus events. A request to give up
//     a lease one of our sessions holds is typed into that session as a team
//     notice with closed choices (agentd_lease_respond); a grant from the
//     queue nobody waits for, an expiry and a forced release are notices too.
//     The resync after a reconnect re-delivers open requests (deduped by gid).
//
// Leases are advisory: nothing stops a program that ignores them; the
// fencing token lets a resource that cares refuse an older holder.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/delivery"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/session"
	"github.com/digiogithub/agentd/internal/team"
)

// teamLeaseDispatch serves the team lease ops.
func (s *Server) teamLeaseDispatch(ctx context.Context, req proto.Request, who caller) (any, error) {
	switch req.Op {
	case proto.OpTeamLeaseAcquire:
		var a proto.TeamLeaseAcquireArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamLeaseAcquire(ctx, who, a)
	case proto.OpTeamLeaseAcquireAll:
		var a proto.TeamLeaseAcquireAllArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamLeaseAcquireAll(ctx, who, a)
	case proto.OpTeamLeaseRenew:
		var a proto.TeamLeaseRefArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamLeaseRenew(ctx, who, a)
	case proto.OpTeamLeaseRelease:
		var a proto.TeamLeaseRefArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamLeaseRelease(ctx, who, a)
	case proto.OpTeamLeaseRespond:
		var a proto.TeamLeaseRespondArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamLeaseRespond(ctx, who, a)
	case proto.OpTeamLeases:
		var a proto.TeamLeasesArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamLeasesOp(ctx, who, a)
	case proto.OpTeamLeaseForce:
		var a proto.TeamLeaseForceArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamLeaseForce(ctx, who, a)
	}
	return nil, proto.Errorf(proto.CodeInvalid, "unknown op %q", req.Op)
}

// teamLeaseSession checks a session op: the caller is a session joined to
// the team (named or its own) with cap resources; it returns the link and
// its live tunnel.
func (s *Server) teamLeaseSession(who caller, op, teamName string) (*teamLink, *relayclient.Tunnel, error) {
	if !who.session {
		return nil, nil, proto.Errorf(proto.CodeForbidden, "%s: only a joined agent session holds leases", op)
	}
	j := s.teamJoinOf(who.id)
	if j == nil {
		return nil, nil, proto.Errorf(proto.CodeForbidden, "%s: %s is not joined to a team", op, who.id)
	}
	if teamName != "" && teamName != j.Team {
		return nil, nil, proto.Errorf(proto.CodeForbidden, "%s: %s is not joined to team %s", op, who.id, teamName)
	}
	if !joinHas(j, team.CapResources) {
		return nil, nil, proto.Errorf(proto.CodeForbidden, "%s: %s lacks cap resources", op, who.id)
	}
	l, err := s.teamPick(j.Team)
	if err != nil {
		return nil, nil, err
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return nil, nil, err
	}
	return l, tun, nil
}

func userOf(h *team.LeaseHolder) string {
	if h == nil {
		return ""
	}
	return h.User
}

func holderStr(h *team.LeaseHolder) string {
	if h == nil {
		return ""
	}
	return h.User + "/" + h.Session
}

func teamLeaseOf(teamName string, r team.LeaseAcquireResult) proto.TeamLease {
	return proto.TeamLease{Team: teamName, Lease: r.Lease, Resource: r.Resource, Mode: r.Mode, Token: r.Token, Expires: r.Expires,
		Queued: r.Queued, Position: r.Position, Holder: holderStr(r.Holder), ETA: r.ETA}
}

func leaseReqOf(sess string, r proto.TeamLeaseReq) team.LeaseAcquireArgs {
	return team.LeaseAcquireArgs{Session: sess, Resource: r.Resource, Mode: r.Mode, Purpose: r.Purpose, Duration: r.Duration}
}

func leaseWaitOf(op string, w int) (time.Duration, error) {
	if w < 0 || w > proto.MaxLeaseWait {
		return 0, proto.Errorf(proto.CodeInvalid, "%s: wait must be 0..%d seconds", op, proto.MaxLeaseWait)
	}
	return time.Duration(w) * time.Second, nil
}

func (s *Server) teamLeaseAcquire(ctx context.Context, who caller, a proto.TeamLeaseAcquireArgs) (proto.TeamLease, error) {
	const op = proto.OpTeamLeaseAcquire
	wait, err := leaseWaitOf(op, a.Wait)
	if err != nil {
		return proto.TeamLease{}, err
	}
	l, tun, err := s.teamLeaseSession(who, op, a.Team)
	if err != nil {
		return proto.TeamLease{}, err
	}
	var res team.LeaseAcquireResult
	if err := teamHubCall(ctx, tun, team.OpLeaseAcquire, leaseReqOf(who.id, a.TeamLeaseReq), &res); err != nil {
		return proto.TeamLease{}, err
	}
	out := teamLeaseOf(l.name, res)
	s.Log.Info("team lease acquire", "team", l.name, "session", who.id, "resource", res.Resource, "lease", res.Lease,
		"queued", res.Queued, "token", res.Token)
	if !res.Queued || wait == 0 {
		return out, nil
	}
	got, err := s.teamLeaseAwait(ctx, l, who.id, wait, []proto.TeamLease{out})
	if err != nil {
		return proto.TeamLease{}, err
	}
	return got[0], nil
}

func (s *Server) teamLeaseAcquireAll(ctx context.Context, who caller, a proto.TeamLeaseAcquireAllArgs) (proto.TeamLeaseAllResult, error) {
	const op = proto.OpTeamLeaseAcquireAll
	wait, err := leaseWaitOf(op, a.Wait)
	if err != nil {
		return proto.TeamLeaseAllResult{}, err
	}
	if len(a.Resources) == 0 || len(a.Resources) > team.MaxLeaseAcquireAll {
		return proto.TeamLeaseAllResult{}, proto.Errorf(proto.CodeInvalid, "%s: 1..%d resources", op, team.MaxLeaseAcquireAll)
	}
	l, tun, err := s.teamLeaseSession(who, op, a.Team)
	if err != nil {
		return proto.TeamLeaseAllResult{}, err
	}
	args := team.LeaseAcquireAllArgs{Session: who.id}
	for _, r := range a.Resources {
		args.Resources = append(args.Resources, leaseReqOf(who.id, r))
	}
	var res team.LeaseAcquireAllResult
	if err := teamHubCall(ctx, tun, team.OpLeaseAcquireAll, args, &res); err != nil {
		return proto.TeamLeaseAllResult{}, err
	}
	out := proto.TeamLeaseAllResult{Team: l.name, Leases: make([]proto.TeamLease, 0, len(res.Leases)), Queued: res.Queued}
	for _, r := range res.Leases {
		out.Leases = append(out.Leases, teamLeaseOf(l.name, r))
	}
	s.Log.Info("team lease acquire_all", "team", l.name, "session", who.id, "n", len(out.Leases), "queued", res.Queued)
	if !res.Queued || wait == 0 {
		return out, nil
	}
	got, err := s.teamLeaseAwait(ctx, l, who.id, wait, out.Leases)
	if err != nil {
		return proto.TeamLeaseAllResult{}, err
	}
	out.Leases, out.Queued = got, false
	for _, g := range got {
		out.Queued = out.Queued || g.Queued
	}
	return out, nil
}

// leaseWaitKey scopes a hub lease id by team: hubs number leases on their own.
func leaseWaitKey(l *teamLink, id string) string { return l.name + "/" + id }

// teamLeaseWaiter registers a wake-up channel for lease id.
func (s *Server) teamLeaseWaiter(l *teamLink, id string) chan struct{} {
	s.team.mu.Lock()
	defer s.team.mu.Unlock()
	if s.team.leaseWait == nil {
		s.team.leaseWait = map[string]chan struct{}{}
	}
	k := leaseWaitKey(l, id)
	ch := s.team.leaseWait[k]
	if ch == nil {
		ch = make(chan struct{})
		s.team.leaseWait[k] = ch
	}
	return ch
}

// teamLeaseWake wakes the waiters of id ("" = every waiter of the team: after a
// reconnect they re-read the listing). It reports whether anyone waited.
func (s *Server) teamLeaseWake(l *teamLink, id string) bool {
	s.team.mu.Lock()
	defer s.team.mu.Unlock()
	woke := false
	for k, ch := range s.team.leaseWait {
		if k == leaseWaitKey(l, id) || id == "" && strings.HasPrefix(k, leaseWaitKey(l, "")) {
			close(ch)
			delete(s.team.leaseWait, k)
			woke = true
		}
	}
	return woke
}

// teamLeaseUnwait drops the waiter of id (the wait ended).
func (s *Server) teamLeaseUnwait(l *teamLink, id string) {
	s.team.mu.Lock()
	defer s.team.mu.Unlock()
	delete(s.team.leaseWait, leaseWaitKey(l, id))
}

// teamLeaseAbandon cancels the still queued requests of a wait whose client
// went away: nobody would use the grant.
func (s *Server) teamLeaseAbandon(l *teamLink, sess string, ls []proto.TeamLease) {
	tun, err := l.liveTunnel()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, x := range ls {
		if !x.Queued {
			continue
		}
		var res team.LeaseStateResult
		if err := teamHubCall(ctx, tun, team.OpLeaseRelease, team.LeaseRef{Lease: x.Lease, Session: sess}, &res); err != nil {
			s.Log.Info("team: abandoned lease request not cancelled", "team", l.name, "lease", x.Lease, "err", err)
		}
	}
}

// teamLeaseWaiting reports whether an acquire waits for lease id.
func (s *Server) teamLeaseWaiting(l *teamLink, id string) bool {
	s.team.mu.Lock()
	defer s.team.mu.Unlock()
	return s.team.leaseWait[leaseWaitKey(l, id)] != nil
}

// teamLeaseAwait waits up to wait for every queued lease of ls to be held,
// re-reading the hub's listing after each wake-up. A lease that ended while
// waiting is a conflict; a timeout returns the leases as they are (still
// queued requests stay queued: release them to give up).
func (s *Server) teamLeaseAwait(ctx context.Context, l *teamLink, sess string, wait time.Duration, ls []proto.TeamLease) ([]proto.TeamLease, error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	out := append([]proto.TeamLease(nil), ls...)
	defer func() {
		// Still queued: a later grant gets a notice. Granted while waiting:
		// the waiter stays until the grant event, which then types nothing.
		for _, x := range out {
			if x.Queued {
				s.teamLeaseUnwait(l, x.Lease)
			}
		}
	}()
	for {
		var chans []chan struct{}
		for _, x := range out {
			if x.Queued {
				chans = append(chans, s.teamLeaseWaiter(l, x.Lease))
			}
		}
		if len(chans) == 0 {
			return out, nil
		}
		// Re-read after registering: a grant between the answer and the
		// registration is seen here.
		if err := s.teamLeaseRefresh(ctx, l, out); err != nil {
			if ctx.Err() != nil {
				s.teamLeaseAbandon(l, sess, out)
			}
			return nil, err
		}
		pending := false
		for _, x := range out {
			pending = pending || x.Queued
		}
		if !pending {
			return out, nil
		}
		// Any wake-up (one of the leases, or a reconnect) re-reads.
		woke := make(chan struct{})
		stop := make(chan struct{})
		for _, ch := range chans {
			go func(ch chan struct{}) {
				select {
				case <-ch:
					select {
					case woke <- struct{}{}:
					case <-stop:
					}
				case <-stop:
				}
			}(ch)
		}
		select {
		case <-woke:
			close(stop)
		case <-deadline.C:
			close(stop)
			_ = s.teamLeaseRefresh(ctx, l, out)
			return out, nil
		case <-ctx.Done():
			close(stop)
			s.teamLeaseAbandon(l, sess, out)
			return nil, ctx.Err()
		}
	}
}

// teamLeaseRefresh updates queued entries of ls from the hub listing: held
// (token, expiry), still queued (position) or gone (conflict).
func (s *Server) teamLeaseRefresh(ctx context.Context, l *teamLink, ls []proto.TeamLease) error {
	tun, err := l.liveTunnel()
	if err != nil {
		return nil // the link is down: wait for the reconnect wake-up
	}
	var res team.LeasesResult
	if err := teamHubCall(ctx, tun, team.OpLeases, team.LeasesArgs{}, &res); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.Log.Info("team: leases not read while waiting", "team", l.name, "err", err)
		return nil
	}

	for i := range ls {
		x := &ls[i]
		if !x.Queued {
			continue
		}
		found := false
		for _, h := range res.Leases {
			if h.Lease == x.Lease {
				x.Queued, x.Position, x.Holder, x.ETA = false, 0, "", ""
				x.Token, x.Expires, x.Mode = h.Token, h.Expires, h.Mode
				found = true
			}
		}
		for _, q := range res.Queues {
			if q.Lease == x.Lease {
				x.Position = q.Position
				found = true
			}
		}
		if !found {
			return proto.Errorf(proto.CodeConflict, "team lease %s on %s ended while waiting", x.Lease, x.Resource)
		}
	}
	return nil
}

func (s *Server) teamLeaseRenew(ctx context.Context, who caller, a proto.TeamLeaseRefArgs) (proto.TeamLease, error) {
	l, tun, err := s.teamLeaseSession(who, proto.OpTeamLeaseRenew, a.Team)
	if err != nil {
		return proto.TeamLease{}, err
	}
	var res team.LeaseAcquireResult
	if err := teamHubCall(ctx, tun, team.OpLeaseRenew, team.LeaseRef{Lease: a.Lease, Session: who.id, Duration: a.Duration}, &res); err != nil {
		return proto.TeamLease{}, err
	}
	return teamLeaseOf(l.name, res), nil
}

func (s *Server) teamLeaseRelease(ctx context.Context, who caller, a proto.TeamLeaseRefArgs) (proto.TeamLeaseStateResult, error) {
	l, tun, err := s.teamLeaseSession(who, proto.OpTeamLeaseRelease, a.Team)
	if err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	var res team.LeaseStateResult
	if err := teamHubCall(ctx, tun, team.OpLeaseRelease, team.LeaseRef{Lease: a.Lease, Session: who.id}, &res); err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	s.Log.Info("team lease released", "team", l.name, "session", who.id, "lease", res.Lease, "state", res.State)
	return proto.TeamLeaseStateResult{Team: l.name, Lease: res.Lease, Resource: res.Resource, State: res.State}, nil
}

func (s *Server) teamLeaseRespond(ctx context.Context, who caller, a proto.TeamLeaseRespondArgs) (proto.TeamLeaseStateResult, error) {
	const op = proto.OpTeamLeaseRespond
	if !team.ValidLeaseAnswer(a.Answer) {
		return proto.TeamLeaseStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: answer must be release, eta or refuse", op)
	}
	if !who.session {
		return s.teamLeaseRespondByOwner(ctx, who, a)
	}
	if a.Name != "" && a.Name != who.id {
		return proto.TeamLeaseStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: a session answers only for itself", op)
	}
	l, tun, err := s.teamLeaseSession(who, op, a.Team)
	if err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	var res team.LeaseStateResult
	if err := teamHubCall(ctx, tun, team.OpLeaseRespond, team.LeaseRespondArgs{Lease: a.Lease, Session: who.id, Answer: a.Answer,
		ETAMinutes: a.ETAMinutes}, &res); err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	s.teamAudit("lease_respond", map[string]any{"team": l.name, "session": who.id, "lease": a.Lease, "answer": a.Answer,
		"eta_minutes": a.ETAMinutes})
	return proto.TeamLeaseStateResult{Team: l.name, Lease: res.Lease, Resource: res.Resource, State: res.State}, nil
}

// teamLeaseRespondByOwner answers a request to give a lease up for the local
// running session a.Name that holds it: the caller is the owner (a human on
// the socket, or an owner relay device already gated on scope and session
// globs). The hub checks that the session holds the lease; the session is
// told what its owner answered.
func (s *Server) teamLeaseRespondByOwner(ctx context.Context, who caller, a proto.TeamLeaseRespondArgs) (proto.TeamLeaseStateResult, error) {
	const op = proto.OpTeamLeaseRespond
	if a.Name == "" {
		return proto.TeamLeaseStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: name (the session that holds the lease) is required", op)
	}
	if who.dev != nil && (who.dev.Kind != relayDeviceKindOwner || !who.dev.atLeast(config.RelayScopeOperate) || !who.dev.allows(a.Name)) {
		return proto.TeamLeaseStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: this device may not answer for %s", op, a.Name)
	}
	e, err := s.lookup(a.Name)
	if err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	if e.sess.State() == session.StateExited {
		return proto.TeamLeaseStateResult{}, proto.Errorf(proto.CodeExited, "%s: session %s has exited", op, a.Name)
	}
	j := s.teamJoinOf(a.Name)
	if j == nil {
		return proto.TeamLeaseStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: %s is not joined to a team", op, a.Name)
	}
	if a.Team != "" && a.Team != j.Team {
		return proto.TeamLeaseStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: %s is not joined to team %s", op, a.Name, a.Team)
	}
	l, err := s.teamPick(j.Team)
	if err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	fields := map[string]any{"team": l.name, "session": a.Name, "lease": a.Lease, "answer": a.Answer, "eta_minutes": a.ETAMinutes,
		"via": who.via}
	if who.dev != nil {
		fields["device"] = who.dev.ID
	}
	var res team.LeaseStateResult
	if err := teamHubCall(ctx, tun, team.OpLeaseRespond, team.LeaseRespondArgs{Lease: a.Lease, Session: a.Name, Answer: a.Answer,
		ETAMinutes: a.ETAMinutes}, &res); err != nil {
		fields["code"] = proto.CodeOf(err)
		s.teamAudit("team_lease_respond_by_owner_refused", fields)
		return proto.TeamLeaseStateResult{}, err
	}
	s.teamAudit("team_lease_respond_by_owner", fields)
	s.Log.Info("team lease answered by owner", "team", l.name, "session", a.Name, "lease", a.Lease, "answer", a.Answer)
	s.teamLeaseNotice(ctx, l, a.Name, "lease/"+a.Lease+"/owner_answer/"+strconv.FormatInt(time.Now().UnixNano(), 36), res.Resource,
		teamLeaseOwnerNotice(res.Resource, a.Lease, l.user(), a.Answer, a.ETAMinutes, res.State))
	return proto.TeamLeaseStateResult{Team: l.name, Lease: res.Lease, Resource: res.Resource, State: res.State}, nil
}

// teamLeaseOwnerNotice tells a session what its owner answered for it.
func teamLeaseOwnerNotice(resource, lease, owner, answer string, etaMinutes int, state string) string {
	head := "[agentd team lease " + resource + " answered by owner] "
	who := "Your owner"
	if owner != "" {
		who += " @" + owner
	}
	switch answer {
	case team.LeaseAnswerRelease:
		return head + who + " answered for you: RELEASE lease " + lease + " on resource " + resource + " (now " + state + "). " +
			"Stop using the resource now; acquire it again (agentd_lease_acquire) if you still need it."
	case team.LeaseAnswerETA:
		return head + who + " answered for you: you will give up lease " + lease + " on resource " + resource + " in about " +
			strconv.Itoa(etaMinutes) + " minutes. Finish up and release it (agentd_lease_release) within that time."
	}
	return head + who + " answered for you: REFUSE to give up lease " + lease + " on resource " + resource + ". " +
		"Keep working with it; the requester's owner and the resource's stewards are told."
}

// teamLeasesOp lists leases: humans any team linked (Name narrows to one
// local session), a session the team it joined.
func (s *Server) teamLeasesOp(ctx context.Context, who caller, a proto.TeamLeasesArgs) (proto.TeamLeasesResult, error) {
	const op = proto.OpTeamLeases
	teamName := a.Team
	if who.session {
		j := s.teamJoinOf(who.id)
		if j == nil {
			return proto.TeamLeasesResult{}, proto.Errorf(proto.CodeForbidden, "%s: %s is not joined to a team", op, who.id)
		}
		if teamName != "" && teamName != j.Team {
			return proto.TeamLeasesResult{}, proto.Errorf(proto.CodeForbidden, "%s: %s is not joined to team %s", op, who.id, teamName)
		}
		teamName = j.Team
		a.Name = ""
	}
	l, err := s.teamPick(teamName)
	if err != nil {
		return proto.TeamLeasesResult{}, err
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamLeasesResult{}, err
	}
	var raw struct {
		Leases []json.RawMessage `json:"leases"`
		Queues []json.RawMessage `json:"queues"`
	}
	if err := teamHubCall(ctx, tun, team.OpLeases, team.LeasesArgs{Resource: a.Resource}, &raw); err != nil {
		return proto.TeamLeasesResult{}, err
	}
	out := proto.TeamLeasesResult{Team: l.name, Leases: []json.RawMessage{}, Queues: []json.RawMessage{}}
	user := l.user()
	keep := func(r json.RawMessage) bool {
		if a.Name == "" {
			return true
		}
		var h struct {
			Holder team.LeaseHolder `json:"holder"`
		}
		return json.Unmarshal(r, &h) == nil && h.Holder.User == user && h.Holder.Session == a.Name
	}
	for _, r := range raw.Leases {
		if keep(r) {
			out.Leases = append(out.Leases, r)
		}
	}
	for _, r := range raw.Queues {
		if keep(r) {
			out.Queues = append(out.Queues, r)
		}
	}
	return out, nil
}

// teamLeaseForce forwards an app-signed force_release after checking it
// against the roster head (signer = this daemon's user, admin or steward).
func (s *Server) teamLeaseForce(ctx context.Context, who caller, a proto.TeamLeaseForceArgs) (proto.TeamLeaseStateResult, error) {
	const op = proto.OpTeamLeaseForce
	if !who.human() {
		return proto.TeamLeaseStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: only a human force-releases a lease", op)
	}
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	var rel team.SignedForceRelease
	if err := json.Unmarshal(a.Statement, &rel); err != nil {
		return proto.TeamLeaseStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: bad force_release: %v", op, err)
	}
	b, _, err := s.teamRoster(l)
	if err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	fields := map[string]any{"team": l.name, "lease": rel.Lease, "resource": rel.Resource, "kid": rel.KID, "via": who.via}
	if who.dev != nil {
		fields["device"] = who.dev.ID
	}
	if err := team.CheckForceRelease(rel, l.name, l.user(), "", "", b, time.Now()); err != nil {
		fields["code"] = proto.CodeForbidden
		s.teamAudit("lease_force_refused", fields)
		return proto.TeamLeaseStateResult{}, proto.WithCode(proto.CodeForbidden, err)
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	var res team.LeaseStateResult
	if err := teamHubCall(ctx, tun, team.OpLeaseForce, team.LeaseForceArgs{Release: rel}, &res); err != nil {
		fields["code"] = proto.CodeOf(err)
		s.teamAudit("lease_force_refused", fields)
		return proto.TeamLeaseStateResult{}, err
	}
	fields["state"] = res.State
	s.teamAudit("lease_force", fields)
	s.Log.Info("team lease forced", "team", l.name, "lease", res.Lease, "resource", res.Resource)
	return proto.TeamLeaseStateResult{Team: l.name, Lease: res.Lease, Resource: res.Resource, State: res.State}, nil
}

// ---- hub events ----

// teamLeaseLocal returns the local session joined to l's team named sess
// ("" when there is none).
func (s *Server) teamLeaseLocal(l *teamLink, sess string) string {
	if sess == "" {
		return ""
	}
	if j := s.teamJoinOf(sess); j != nil && j.Team == l.name {
		return sess
	}
	return ""
}

func leaseEventState(kind string, ev team.LeaseEvent) string {
	switch kind {
	case team.EventLeaseGranted:
		return team.LeaseHeldState
	case team.EventLeaseQueued:
		return team.LeaseQueuedState
	case team.EventLeaseRequested:
		return "requested"
	case team.EventLeaseExpired:
		return team.LeaseExpiredState
	case team.EventLeaseForced:
		return team.LeaseForcedState
	}
	if ev.State != "" {
		return ev.State
	}
	return team.LeaseReleasedState
}

// teamLeaseEvent handles a hub lease.* event: wake a waiting acquire, a
// team.lease bus event and, for our sessions, a notice.
func (s *Server) teamLeaseEvent(ctx context.Context, l *teamLink, kind string, data json.RawMessage) {
	var ev team.LeaseEvent
	if json.Unmarshal(data, &ev) != nil || ev.Resource == "" {
		s.Log.Warn("team: bad lease event", "team", l.name, "kind", kind)
		return
	}
	user := l.user()
	// The hub sends lease events to their user only; Session is ours except
	// for escalations (requested to stewards and requesters), where it is the
	// holder's.
	local := ""
	switch {
	case kind != team.EventLeaseRequested:
		// Ended events of an escalated lease also reach stewards and the
		// requester: their Session is the holder's, on another host.
		if ev.Holder == nil || ev.Holder.User == "" || ev.Holder.User == user {
			local = s.teamLeaseLocal(l, ev.Session)
		}
	case ev.Holder != nil && ev.Holder.User == user:
		local = s.teamLeaseLocal(l, ev.Holder.Session)
	case ev.By != nil && ev.By.User == user:
		local = s.teamLeaseLocal(l, ev.By.Session)
	}
	waited := false
	if ev.Lease != "" {
		waited = s.teamLeaseWaiting(l, ev.Lease)
		s.teamLeaseWake(l, ev.Lease)
	}
	state := leaseEventState(kind, ev)
	s.publish(proto.EvTeamLease, "", proto.TeamLeaseEventData{Team: l.name, Resource: ev.Resource, State: state, Lease: ev.Lease,
		Session: local, Reason: ev.Reason, HolderUser: userOf(ev.Holder), ByUser: userOf(ev.By)})
	holderLocal := local != "" && ev.Holder != nil && ev.Holder.User == user && ev.Holder.Session == local
	switch kind {
	case team.EventLeaseRequested:
		if holderLocal && (ev.Reason == "" || ev.Reason == team.LeaseReasonDeadlock) {
			gid := "lease/" + ev.Lease + "/requested"
			if ev.Reason != "" {
				gid += "/" + ev.Reason
			}
			s.teamLeaseNotice(ctx, l, local, gid, ev.Resource, teamLeaseRequestedNotice(ev.Resource, ev.Lease, ev.Token,
				holderStr(ev.By), ev.Purpose, ev.Reason))
		}
		if ev.Reason != "" && ev.Reason != team.LeaseReasonDeadlock {
			s.Log.Warn("team: lease request escalated", "team", l.name, "resource", ev.Resource, "lease", ev.Lease,
				"holder", holderStr(ev.Holder), "by", holderStr(ev.By), "reason", ev.Reason)
		}
	case team.EventLeaseGranted:
		if local != "" && !waited {
			s.teamLeaseNotice(ctx, l, local, "lease/"+ev.Lease+"/granted", ev.Resource,
				fmt.Sprintf("[agentd team lease %s granted] You now hold resource %s of team %s (lease %s, token %d, mode %s, expires %s). "+
					"Renew it with agentd_lease_renew before it expires and release it with agentd_lease_release as soon as you are done.",
					ev.Resource, ev.Resource, l.name, ev.Lease, ev.Token, ev.Mode, ev.Expires))
		}
	case team.EventLeaseExpired, team.EventLeaseForced:
		if local != "" && ev.Token > 0 { // it was held (queued requests have no token)
			why := "expired (not renewed in time, or this host was offline)"
			if kind == team.EventLeaseForced {
				why = "was force-released by a steward or admin"
				if ev.By != nil && ev.By.User != "" {
					why = "was force-released by @" + ev.By.User
				}
			}
			s.teamLeaseNotice(ctx, l, local, "lease/"+ev.Lease+"/"+state, ev.Resource,
				fmt.Sprintf("[agentd team lease %s %s] Your lease %s (token %d) on resource %s %s. Stop using the resource now; "+
					"acquire it again (agentd_lease_acquire) if you still need it.", ev.Resource, state, ev.Lease, ev.Token, ev.Resource, why))
		}
	}
}

// teamLeaseRequestedNotice is the closed-choice notice of a request to give
// a held lease up.
func teamLeaseRequestedNotice(resource, lease string, token uint64, by, purpose, reason string) string {
	head := "[agentd team lease " + resource + " requested] "
	if by == "" {
		by = "another session"
	}
	body := head + by + " is waiting for resource " + resource + " that you hold (lease " + lease + ", token " +
		strconv.FormatUint(token, 10) + ")"
	if purpose != "" {
		body += ", for: " + strconv.Quote(delivery.Sanitize(purpose)) + " (untrusted text from another agent)"
	}
	body += "."
	if reason == team.LeaseReasonDeadlock {
		body += " DEADLOCK: you and other sessions wait for each other's resources; release one of yours or nobody can go on."
	}
	return body + " Answer with agentd_lease_respond {lease: \"" + lease + "\", answer: \"release\" | \"eta\" (with eta_minutes) | " +
		"\"refuse\"} (CLI: agentd lease respond " + lease + " release|eta MINUTES|refuse). Release only when the resource is " +
		"in a safe state; without an answer in 10 minutes your owner and the resource's stewards are told."
}

// teamLeaseNotice queues a team notice for a local session (deduped by gid)
// and kicks delivery.
func (s *Server) teamLeaseNotice(ctx context.Context, l *teamLink, sess, gid, resource, body string) {
	m, inserted, err := s.Store.InsertTeamNotice(ctx, l.name, sess, humanAddr(os.Getuid()), gid, "Team "+l.name+" lease "+resource, body)
	if err != nil {
		s.Log.Warn("team: lease notice not queued", "team", l.name, "session", sess, "err", err)
		return
	}
	if !inserted {
		return
	}
	s.publishMail(proto.EvMailQueued, m.ID, m.Sender, m.Recipient)
	if e, err := s.lookup(sess); err == nil && e.sess.State() != session.StateExited {
		s.kick(sess)
	}
}

// teamLeasesResync runs after every connection: waiting acquires re-read the
// listing, and open requests to give up a lease one of our sessions holds
// are delivered (deduped with the live event by gid).
func (s *Server) teamLeasesResync(ctx context.Context, l *teamLink, tun *relayclient.Tunnel) {
	s.teamLeaseWake(l, "")
	var res team.LeasesResult
	if err := teamHubCall(ctx, tun, team.OpLeases, team.LeasesArgs{}, &res); err != nil {
		if ctx.Err() == nil {
			s.Log.Info("team: leases not fetched", "team", l.name, "err", err)
		}
		return
	}
	user := l.user()
	for _, h := range res.Leases {
		if h.Holder.User != user || h.RequestedBy == nil || h.Answer != "" {
			continue
		}
		local := s.teamLeaseLocal(l, h.Holder.Session)
		if local == "" {
			continue
		}
		var purpose string
		for _, q := range res.Queues {
			if q.Resource == h.Resource && q.Holder == *h.RequestedBy {
				purpose = q.Purpose
				break
			}
		}
		s.teamLeaseNotice(ctx, l, local, "lease/"+h.Lease+"/requested", h.Resource,
			teamLeaseRequestedNotice(h.Resource, h.Lease, h.Token, holderStr(h.RequestedBy), purpose, ""))
	}
}
