package hub

// Shared resources (design §5 force_release, §6 resources, §8 lease ops,
// §8.1 lease.* events, §12, §13 board leases, §14 limits), story
// AGED-US-0062.
//
// A joined session with cap resources leases a resource of the roster head.
// Requests are served strictly in request order (FIFO across resources: a
// request never overtakes an older one on the same resource, so the oldest
// waiter of the team only ever waits for holders and queues alone cannot
// deadlock). A request compatible with the holders and not behind an older
// waiter is granted at once with the resource's next fencing token (a
// per-resource monotonic integer persisted in lease_tokens, never handed out
// twice); otherwise it queues and the hub asks the conflicting holders to make
// room (lease.requested to the holder's session). lease_acquire_all queues
// its requests as one group granted all at once or not at all. After every
// queueing the wait-for graph between sessions is searched for a cycle through
// the new waiter; every holder in a cycle gets lease.requested with reason
// deadlock. Holders answer with lease_respond (release | eta | refuse);
// refuse, no answer within 10 minutes or a missed eta notifies the resource
// stewards and both owners (lease.requested with reason refused | unanswered
// | eta_passed). A steward or admin may force-release a lease with an
// app-signed force_release statement (audited, holder told). A lease ends when
// released, not renewed by its expiry, its holder's daemon tunnel is down for
// more than 60 s, the session leaves (or loses cap resources), the member is
// removed or the resource leaves the roster.
//
// Leases live in memory (leaseState, own lock, never held while taking
// Server.mu; it may take chanState.mu) and every change is written through to
// hubstore in one transaction before it becomes visible; a failed write
// restores the previous memory state.

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// Lease sweep timings.
const (
	leaseSweepInterval = 5 * time.Second
	leasePurgeEvery    = time.Hour
)

type leaseState struct {
	mu     sync.Mutex
	live   map[string]*hubstore.Lease // queued and held, by id
	tokens map[string]uint64          // last fencing token per resource
	ord    uint64                     // last request order
	down   map[string]time.Time       // host key -> tunnels down since
}

func (ls *leaseState) init() {
	if ls.live == nil {
		ls.live = map[string]*hubstore.Lease{}
		ls.tokens = map[string]uint64{}
		ls.down = map[string]time.Time{}
	}
}

// loadLeases restores the live leases and the token counters (Open). Every
// host holding a lease counts as down since now: it has 60 s to reconnect.
func (s *Server) loadLeases(ctx context.Context) error {
	tokens, err := s.store.LeaseTokens(ctx)
	if err != nil {
		return err
	}
	act, err := s.store.ActiveLeases(ctx)
	if err != nil {
		return err
	}
	ord, err := s.store.MaxLeaseOrd(ctx)
	if err != nil {
		return err
	}
	s.ls.mu.Lock()
	defer s.ls.mu.Unlock()
	s.ls.init()
	s.ls.tokens, s.ls.ord = tokens, ord
	now := s.now()
	for i := range act {
		l := act[i]
		s.ls.live[l.ID] = &l
		if l.HostKey != "" {
			s.ls.down[l.HostKey] = now
		}
		if l.Token > s.ls.tokens[l.Resource] {
			s.ls.tokens[l.Resource] = l.Token
		}
	}
	return nil
}

// leaseHostUp / leaseHostDown track the tunnels of member hosts.
func (s *Server) leaseHostUp(key string) {
	s.ls.mu.Lock()
	s.ls.init()
	delete(s.ls.down, key)
	s.ls.mu.Unlock()
}

func (s *Server) leaseHostDown(key string) {
	s.ls.mu.Lock()
	s.ls.init()
	s.ls.down[key] = s.now()
	s.ls.mu.Unlock()
}

// leaseEv is an event to publish once a lease transaction committed.
type leaseEv struct {
	kind string
	to   string // user
	host string // "" = every host of the user
	data team.LeaseEvent
}

type leaseAudit struct {
	event  string
	fields map[string]any
}

// leaseTx is one lease transaction (ls.mu held).
type leaseTx struct {
	s      *Server
	ls     *leaseState
	now    time.Time
	head   *team.RosterBody
	dirty  map[string]*hubstore.Lease
	toks   map[string]uint64
	evs    []leaseEv
	audits []leaseAudit
	board  bool // the board's leases changed
}

func (tx *leaseTx) touch(l *hubstore.Lease) { tx.dirty[l.ID] = l }

func (tx *leaseTx) event(kind, to, host string, d team.LeaseEvent) {
	tx.evs = append(tx.evs, leaseEv{kind: kind, to: to, host: host, data: d})
}

func (tx *leaseTx) audit(event string, f map[string]any) {
	tx.audits = append(tx.audits, leaseAudit{event, f})
}

// leaseDo runs fn as one transaction: memory changes are written to the
// store (and published) only when fn succeeds; anything else restores the
// memory state. head may be nil (the current head is used).
func (s *Server) leaseDo(ctx context.Context, head *team.RosterBody, fn func(tx *leaseTx) error) error {
	if head == nil {
		head = s.head()
	}
	if head == nil {
		return proto.Errorf(proto.CodeNotReady, "the team has no roster yet")
	}
	s.ls.mu.Lock()
	s.ls.init()
	snap := make(map[string]hubstore.Lease, len(s.ls.live))
	for id, l := range s.ls.live {
		snap[id] = *l
	}
	tx := &leaseTx{s: s, ls: &s.ls, now: s.now(), head: head, dirty: map[string]*hubstore.Lease{}, toks: map[string]uint64{}}
	err := fn(tx)
	if err == nil && (len(tx.dirty) > 0 || len(tx.toks) > 0) {
		rows := make([]hubstore.Lease, 0, len(tx.dirty))
		for _, l := range tx.dirty {
			rows = append(rows, *l)
		}
		err = s.store.ApplyLeases(ctx, rows, tx.toks)
	}
	if err != nil {
		s.ls.live = make(map[string]*hubstore.Lease, len(snap))
		for id, l := range snap {
			cp := l
			s.ls.live[id] = &cp
		}
	}
	s.ls.mu.Unlock()
	if err != nil {
		return err
	}
	for _, a := range tx.audits {
		s.auditf(a.event, a.fields)
	}
	for _, e := range tx.evs {
		s.bus.publish(ringEntry{ev: team.Event{Kind: e.kind}, to: e.to, host: e.host}, e.data)
	}
	if tx.board {
		s.boardSchedule()
	}
	return nil
}

// ---- queries (ls.mu held) ----

func holderOf(l *hubstore.Lease) *team.LeaseHolder {
	return &team.LeaseHolder{User: l.User, Session: l.Session}
}

func parseHolder(s string) *team.LeaseHolder {
	u, sess, ok := strings.Cut(s, "/")
	if !ok {
		return nil
	}
	return &team.LeaseHolder{User: u, Session: sess}
}

func (ls *leaseState) sorted(match func(*hubstore.Lease) bool) []*hubstore.Lease {
	var out []*hubstore.Lease
	for _, l := range ls.live {
		if match(l) {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Ord != out[j].Ord {
			return out[i].Ord < out[j].Ord
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (ls *leaseState) holders(resource string) []*hubstore.Lease {
	return ls.sorted(func(l *hubstore.Lease) bool { return l.Resource == resource && l.State == team.LeaseHeldState })
}

func (ls *leaseState) waiting(resource string) []*hubstore.Lease {
	return ls.sorted(func(l *hubstore.Lease) bool {
		return l.State == team.LeaseQueuedState && (resource == "" || l.Resource == resource)
	})
}

func modes(ls []*hubstore.Lease) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = l.Mode
	}
	return out
}

func (ls *leaseState) position(l *hubstore.Lease) int {
	n := 1
	for _, w := range ls.waiting(l.Resource) {
		if w.Ord < l.Ord {
			n++
		}
	}
	return n
}

func (ls *leaseState) ofSession(user, session string) []*hubstore.Lease {
	return ls.sorted(func(l *hubstore.Lease) bool { return l.User == user && l.Session == session })
}

func leaseISO(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return team.FormatTime(t)
}

// ---- transitions (ls.mu held) ----

// end closes a live lease in state (released, expired, forced, cancelled).
func (tx *leaseTx) end(l *hubstore.Lease, state, reason string) {
	wasHeld := l.State == team.LeaseHeldState
	l.State, l.EndedAt = state, tx.now
	delete(tx.ls.live, l.ID)
	tx.touch(l)
	tx.board = true
	kind := team.EventLeaseReleased
	switch state {
	case team.LeaseExpiredState:
		kind = team.EventLeaseExpired
	case team.LeaseForcedState:
		kind = team.EventLeaseForced
	}
	ev := team.LeaseEvent{Resource: l.Resource, Lease: l.ID, Session: l.Session, Holder: holderOf(l),
		Mode: l.Mode, State: state, Token: l.Token, Reason: reason}
	tx.event(kind, l.User, "", ev)
	if wasHeld && l.Escalation != "" {
		// An escalated lease ended: the stewards and the requester, who were
		// told of the escalation, hear that it moved on (push resolution).
		seen := map[string]bool{l.User: true}
		users := []string{}
		if by := parseHolder(l.AskedBy); by != nil {
			users = append(users, by.User)
		}
		if r, ok := tx.head.ResourceByID(l.Resource); ok {
			users = append(users, r.Stewards...)
		}
		for _, u := range users {
			if !seen[u] {
				seen[u] = true
				tx.event(kind, u, "", ev)
			}
		}
	}
	tx.audit("lease_"+state, map[string]any{"lease": l.ID, "resource": l.Resource, "user": l.User, "session": l.Session,
		"token": l.Token, "held": wasHeld, "reason": reason})
}

// endGroup cancels the other queued requests of l's acquire_all group.
func (tx *leaseTx) endGroup(l *hubstore.Lease, reason string) {
	if l.Group == "" {
		return
	}
	for _, o := range tx.ls.sorted(func(o *hubstore.Lease) bool {
		return o.Group == l.Group && o.ID != l.ID && o.State == team.LeaseQueuedState
	}) {
		tx.end(o, team.LeaseCancelledState, reason)
	}
}

// release ends a live lease: held → released, queued → cancelled (with its
// whole group).
func (tx *leaseTx) release(l *hubstore.Lease, reason string) string {
	if l.State == team.LeaseQueuedState {
		tx.end(l, team.LeaseCancelledState, reason)
		tx.endGroup(l, reason)
		return team.LeaseCancelledState
	}
	tx.end(l, team.LeaseReleasedState, reason)
	return team.LeaseReleasedState
}

func (tx *leaseTx) grant(l *hubstore.Lease) {
	tok := tx.ls.tokens[l.Resource] + 1
	tx.ls.tokens[l.Resource] = tok
	tx.toks[l.Resource] = tok
	l.State, l.Token, l.GrantedAt, l.ExpiresAt = team.LeaseHeldState, tok, tx.now, tx.now.Add(l.Duration)
	l.AskedAt, l.AskedBy, l.Answer, l.ETA, l.EscalatedAt, l.Escalation = time.Time{}, "", "", time.Time{}, time.Time{}, ""
	tx.touch(l)
	tx.board = true
	tx.audit("lease_granted", map[string]any{"lease": l.ID, "resource": l.Resource, "user": l.User, "session": l.Session,
		"mode": l.Mode, "token": tok, "expires": leaseISO(l.ExpiresAt)})
}

// grantPass grants every waiting request that may go, in request order. A
// request is grantable when no older request on its resource is still
// waiting and it is compatible with the holders; a group only when all its
// requests are. It returns the requests granted.
func (tx *leaseTx) grantPass() []*hubstore.Lease {
	blocked := map[string]bool{}
	done := map[string]bool{}
	var granted []*hubstore.Lease
	for _, w := range tx.ls.waiting("") {
		if done[w.ID] {
			continue
		}
		group := []*hubstore.Lease{w}
		if w.Group != "" {
			group = tx.ls.sorted(func(o *hubstore.Lease) bool { return o.Group == w.Group && o.State == team.LeaseQueuedState })
		}
		ok := true
		for _, g := range group {
			done[g.ID] = true
			r, listed := tx.head.ResourceByID(g.Resource)
			if !listed || blocked[g.Resource] || !team.LeaseCompatible(r.Mode, g.Mode, modes(tx.ls.holders(g.Resource))) {
				ok = false
			}
		}
		if !ok {
			for _, g := range group {
				blocked[g.Resource] = true
			}
			continue
		}
		for _, g := range group {
			tx.grant(g)
			granted = append(granted, g)
		}
	}
	return granted
}

// regrant runs grantPass and tells the requesters whose queued request was
// granted (an immediate grant is the acquire answer: no event).
func (tx *leaseTx) regrant(skip map[string]bool) []*hubstore.Lease {
	g := tx.grantPass()
	for _, l := range g {
		if skip[l.ID] {
			continue
		}
		tx.event(team.EventLeaseGranted, l.User, l.HostKey, team.LeaseEvent{Resource: l.Resource, Lease: l.ID, Session: l.Session,
			Holder: holderOf(l), Mode: l.Mode, State: team.LeaseHeldState, Token: l.Token, Expires: leaseISO(l.ExpiresAt)})
	}
	return g
}

// requestHolders asks the holders a waiter conflicts with to make room (once
// per held lease).
func (tx *leaseTx) requestHolders(w *hubstore.Lease) {
	r, ok := tx.head.ResourceByID(w.Resource)
	hs := tx.ls.holders(w.Resource)
	if !ok || team.LeaseCompatible(r.Mode, w.Mode, modes(hs)) {
		return // only waiting behind an older request: that one asked
	}
	for _, h := range hs {
		if !h.AskedAt.IsZero() {
			continue
		}
		h.AskedAt, h.AskedBy = tx.now, w.User+"/"+w.Session
		tx.touch(h)
		tx.event(team.EventLeaseRequested, h.User, h.HostKey, team.LeaseEvent{Resource: h.Resource, Lease: h.ID,
			Session: h.Session, Holder: holderOf(h), By: holderOf(w), Purpose: w.Purpose, Priority: team.LeasePriorityNormal,
			Mode: h.Mode, State: team.LeaseHeldState, Token: h.Token, Expires: leaseISO(h.ExpiresAt)})
		tx.audit("lease_requested", map[string]any{"lease": h.ID, "resource": h.Resource, "holder": h.User + "/" + h.Session,
			"by": w.User + "/" + w.Session})
	}
}

// waitEdges is the wait-for graph: session -> the held leases it waits for.
func (tx *leaseTx) waitEdges() map[string][]*hubstore.Lease {
	edges := map[string][]*hubstore.Lease{}
	for _, w := range tx.ls.waiting("") {
		r, ok := tx.head.ResourceByID(w.Resource)
		hs := tx.ls.holders(w.Resource)
		if !ok || team.LeaseCompatible(r.Mode, w.Mode, modes(hs)) {
			continue
		}
		k := w.User + "/" + w.Session
		for _, h := range hs {
			if h.User+"/"+h.Session != k {
				edges[k] = append(edges[k], h)
			}
		}
	}
	return edges
}

// findCycle returns the held leases on a wait-for cycle through start (nil
// when there is none).
func findCycle(edges map[string][]*hubstore.Lease, start string) []*hubstore.Lease {
	visited := map[string]bool{}
	var path []*hubstore.Lease
	var dfs func(node string) bool
	dfs = func(node string) bool {
		visited[node] = true
		for _, h := range edges[node] {
			next := h.User + "/" + h.Session
			path = append(path, h)
			if next == start {
				return true
			}
			if !visited[next] && dfs(next) {
				return true
			}
			path = path[:len(path)-1]
		}
		return false
	}
	if dfs(start) {
		return path
	}
	return nil
}

// detectDeadlock looks for a cycle through the session of w and sends every
// holder on it lease.requested with reason deadlock.
func (tx *leaseTx) detectDeadlock(w *hubstore.Lease) {
	edges := tx.waitEdges()
	cycle := findCycle(edges, w.User+"/"+w.Session)
	if cycle == nil {
		return
	}
	var sessions []string
	for i, h := range cycle {
		// The waiter on this edge is the previous holder's session (the
		// cycle's start for the first edge).
		by := parseHolder(w.User + "/" + w.Session)
		if i > 0 {
			by = holderOf(cycle[i-1])
		}
		var purpose string
		for _, q := range tx.ls.waiting(h.Resource) {
			if q.User == by.User && q.Session == by.Session {
				purpose = q.Purpose
				break
			}
		}
		sessions = append(sessions, h.User+"/"+h.Session)
		tx.event(team.EventLeaseRequested, h.User, h.HostKey, team.LeaseEvent{Resource: h.Resource, Lease: h.ID,
			Session: h.Session, Holder: holderOf(h), By: by, Purpose: purpose, Priority: team.LeasePriorityNormal,
			Reason: team.LeaseReasonDeadlock, Mode: h.Mode, State: team.LeaseHeldState, Token: h.Token, Expires: leaseISO(h.ExpiresAt)})
	}
	tx.s.log.Warn("hub: lease deadlock", "sessions", strings.Join(sessions, ","))
	tx.audit("lease_deadlock", map[string]any{"sessions": sessions})
}

// escalate tells the stewards and both owners that a holder did not make
// room (reason refused, unanswered or eta_passed).
func (tx *leaseTx) escalate(h *hubstore.Lease, reason string) {
	h.EscalatedAt, h.Escalation = tx.now, reason
	tx.touch(h)
	by := parseHolder(h.AskedBy)
	var purpose string
	users := []string{h.User}
	if by != nil {
		users = append(users, by.User)
		for _, q := range tx.ls.waiting(h.Resource) {
			if q.User == by.User && q.Session == by.Session {
				purpose = q.Purpose
			}
		}
	}
	if r, ok := tx.head.ResourceByID(h.Resource); ok {
		users = append(users, r.Stewards...)
	}
	seen := map[string]bool{}
	for _, u := range users {
		if seen[u] {
			continue
		}
		seen[u] = true
		tx.event(team.EventLeaseRequested, u, "", team.LeaseEvent{Resource: h.Resource, Lease: h.ID, Session: h.Session,
			Holder: holderOf(h), By: by, Purpose: purpose, Priority: team.LeasePriorityNormal, Reason: reason, Mode: h.Mode,
			State: team.LeaseHeldState, Token: h.Token, Expires: leaseISO(h.ExpiresAt), ETA: leaseISO(h.ETA)})
	}
	tx.audit("lease_escalated", map[string]any{"lease": h.ID, "resource": h.Resource, "holder": h.User + "/" + h.Session,
		"by": h.AskedBy, "reason": reason})
}

// queuedResult describes a waiting request.
func (tx *leaseTx) queuedResult(l *hubstore.Lease) team.LeaseAcquireResult {
	res := team.LeaseAcquireResult{Lease: l.ID, Resource: l.Resource, Mode: l.Mode, Queued: true, Position: tx.ls.position(l)}
	if hs := tx.ls.holders(l.Resource); len(hs) > 0 {
		res.Holder = holderOf(hs[0])
		res.ETA = leaseISO(hs[0].ETA)
	}
	return res
}

func grantResult(l *hubstore.Lease) team.LeaseAcquireResult {
	return team.LeaseAcquireResult{Lease: l.ID, Resource: l.Resource, Mode: l.Mode, Token: l.Token, Expires: leaseISO(l.ExpiresAt)}
}

// ---- ops ----

// leasesDispatch serves the lease ops; ok=false for any other op.
func (s *Server) leasesDispatch(ctx context.Context, c caller, req proto.Request) (any, bool, error) {
	var (
		out any
		err error
	)
	switch req.Op {
	case team.OpLeaseAcquire:
		var a team.LeaseAcquireArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.leaseAcquire(ctx, c, a)
		}
	case team.OpLeaseAcquireAll:
		var a team.LeaseAcquireAllArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.leaseAcquireAll(ctx, c, a)
		}
	case team.OpLeaseRenew:
		var a team.LeaseRef
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.leaseRenew(ctx, c, a)
		}
	case team.OpLeaseRelease:
		var a team.LeaseRef
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.leaseRelease(ctx, c, a)
		}
	case team.OpLeaseRespond:
		var a team.LeaseRespondArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.leaseRespond(ctx, c, a)
		}
	case team.OpLeases:
		var a team.LeasesArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.leasesList(ctx, c, a)
		}
	case team.OpLeaseForce:
		var a team.LeaseForceArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.leaseForce(ctx, c, a)
		}
	default:
		return nil, false, nil
	}
	return out, true, err
}

// leaseReq is a validated request.
type leaseReq struct {
	resource, mode, purpose string
	dur                     time.Duration
}

// leaseCheck validates the caller, the session and the requests.
func (s *Server) leaseCheck(c caller, op, session string, reqs []team.LeaseAcquireArgs) (*team.RosterBody, string, []leaseReq, error) {
	b, m, err := s.member(c)
	if err != nil {
		return nil, "", nil, err
	}
	if !m.CanAct() {
		return nil, "", nil, proto.Errorf(proto.CodeForbidden, "%s: an %s cannot hold leases", op, m.Role)
	}
	s.ch.mu.Lock()
	s.ch.init()
	j := s.ch.get(c.user, session)
	joined, hasCap, host := j != nil, j != nil && j.has(team.CapResources), ""
	if j != nil {
		host = j.hostKey
	}
	s.ch.mu.Unlock()
	if !joined {
		return nil, "", nil, proto.Errorf(proto.CodeForbidden, "%s: session %q of %s is not joined to a channel", op, session, c.user)
	}
	if !hasCap {
		return nil, "", nil, proto.Errorf(proto.CodeForbidden, "%s: session %s lacks cap resources", op, session)
	}
	out := make([]leaseReq, 0, len(reqs))
	seen := map[string]bool{}
	for _, a := range reqs {
		r, ok := b.ResourceByID(a.Resource)
		if !ok {
			return nil, "", nil, proto.Errorf(proto.CodeNotFound, "%s: no resource %q in the roster", op, a.Resource)
		}
		if seen[a.Resource] {
			return nil, "", nil, proto.Errorf(proto.CodeInvalid, "%s: resource %s named twice", op, a.Resource)
		}
		seen[a.Resource] = true
		mode, err := team.EffectiveLeaseMode(r, a.Mode)
		if err != nil {
			return nil, "", nil, proto.Errorf(proto.CodeInvalid, "%s: %v", op, err)
		}
		dur, err := team.LeaseDuration(r, a.Duration)
		if err != nil {
			return nil, "", nil, proto.Errorf(proto.CodeInvalid, "%s: %v", op, err)
		}
		if err := team.CheckLeasePurpose(a.Purpose); err != nil {
			return nil, "", nil, proto.Errorf(proto.CodeInvalid, "%s: %v", op, err)
		}
		out = append(out, leaseReq{resource: a.Resource, mode: mode, purpose: a.Purpose, dur: dur})
	}
	return b, host, out, nil
}

// enqueue adds new requests (one group when more than one) and returns them.
func (tx *leaseTx) enqueue(c caller, session, host string, reqs []leaseReq) ([]*hubstore.Lease, error) {
	cur := tx.ls.ofSession(c.user, session)
	if len(cur)+len(reqs) > team.MaxLeasesPerSession {
		return nil, proto.Errorf(proto.CodeBusy, "at most %d leases (held or queued) per session", team.MaxLeasesPerSession)
	}
	for _, r := range reqs {
		if slices.ContainsFunc(cur, func(l *hubstore.Lease) bool { return l.Resource == r.resource }) {
			return nil, proto.Errorf(proto.CodeConflict, "session %s already holds or waits for %s", session, r.resource)
		}
	}
	group := ""
	if len(reqs) > 1 {
		group = "g" + randomHex(8)
	}
	out := make([]*hubstore.Lease, 0, len(reqs))
	for _, r := range reqs {
		tx.ls.ord++
		l := &hubstore.Lease{ID: "l" + randomHex(8), Resource: r.resource, User: c.user, Session: session, HostKey: host,
			Mode: r.mode, Purpose: r.purpose, Duration: r.dur, Group: group, State: team.LeaseQueuedState, Ord: tx.ls.ord,
			RequestedAt: tx.now}
		tx.ls.live[l.ID] = l
		tx.touch(l)
		out = append(out, l)
	}
	return out, nil
}

// afterQueue sends lease.queued, asks the holders and checks for deadlocks.
func (tx *leaseTx) afterQueue(ls []*hubstore.Lease) {
	tx.board = true
	for _, l := range ls {
		q := tx.queuedResult(l)
		tx.event(team.EventLeaseQueued, l.User, l.HostKey, team.LeaseEvent{Resource: l.Resource, Lease: l.ID, Session: l.Session,
			Holder: q.Holder, Mode: l.Mode, State: team.LeaseQueuedState, Position: q.Position, ETA: q.ETA})
		tx.requestHolders(l)
	}
	if len(ls) > 0 {
		tx.detectDeadlock(ls[0])
	}
}

func (s *Server) leaseAcquire(ctx context.Context, c caller, a team.LeaseAcquireArgs) (team.LeaseAcquireResult, error) {
	const op = team.OpLeaseAcquire
	b, host, reqs, err := s.leaseCheck(c, op, a.Session, []team.LeaseAcquireArgs{a})
	if err != nil {
		return team.LeaseAcquireResult{}, err
	}
	var res team.LeaseAcquireResult
	err = s.leaseDo(ctx, b, func(tx *leaseTx) error {
		ls, err := tx.enqueue(c, a.Session, host, reqs)
		if err != nil {
			return proto.Errorf(proto.CodeOf(err), "%s: %v", op, err)
		}
		l := ls[0]
		tx.regrant(map[string]bool{l.ID: true})
		if l.State == team.LeaseHeldState {
			res = grantResult(l)
		} else {
			res = tx.queuedResult(l)
			tx.afterQueue(ls)
		}
		tx.audit("lease_acquire", map[string]any{"user": c.user, "host": c.host, "session": a.Session, "resource": l.Resource,
			"lease": l.ID, "mode": l.Mode, "state": l.State, "token": l.Token})
		return nil
	})
	return res, err
}

func (s *Server) leaseAcquireAll(ctx context.Context, c caller, a team.LeaseAcquireAllArgs) (team.LeaseAcquireAllResult, error) {
	const op = team.OpLeaseAcquireAll
	if len(a.Resources) == 0 || len(a.Resources) > team.MaxLeaseAcquireAll {
		return team.LeaseAcquireAllResult{}, proto.Errorf(proto.CodeInvalid, "%s: 1..%d resources", op, team.MaxLeaseAcquireAll)
	}
	b, host, reqs, err := s.leaseCheck(c, op, a.Session, a.Resources)
	if err != nil {
		return team.LeaseAcquireAllResult{}, err
	}
	var res team.LeaseAcquireAllResult
	err = s.leaseDo(ctx, b, func(tx *leaseTx) error {
		ls, err := tx.enqueue(c, a.Session, host, reqs)
		if err != nil {
			return proto.Errorf(proto.CodeOf(err), "%s: %v", op, err)
		}
		skip := map[string]bool{}
		for _, l := range ls {
			skip[l.ID] = true
		}
		tx.regrant(skip)
		ids := make([]string, len(ls))
		for i, l := range ls {
			ids[i] = l.ID
			if l.State == team.LeaseHeldState {
				res.Leases = append(res.Leases, grantResult(l))
			} else {
				res.Queued = true
				res.Leases = append(res.Leases, tx.queuedResult(l))
			}
		}
		if res.Queued {
			tx.afterQueue(ls)
		}
		tx.audit("lease_acquire_all", map[string]any{"user": c.user, "host": c.host, "session": a.Session, "leases": ids,
			"queued": res.Queued})
		return nil
	})
	return res, err
}

// ownLease finds a live lease of the caller (and of session when given).
func (s *Server) ownLease(ctx context.Context, tx *leaseTx, c caller, op, id, session string) (*hubstore.Lease, error) {
	if !team.ValidLeaseID(id) {
		return nil, proto.Errorf(proto.CodeInvalid, "%s: bad lease id %q", op, id)
	}
	l := tx.ls.live[id]
	if l == nil {
		if old, err := s.store.GetLease(ctx, id); err == nil && old.User == c.user {
			return &old, nil // ended: the caller decides
		}
		return nil, proto.Errorf(proto.CodeNotFound, "%s: no lease %s", op, id)
	}
	if l.User != c.user || (session != "" && l.Session != session) {
		return nil, proto.Errorf(proto.CodeForbidden, "%s: lease %s is not held by the caller", op, id)
	}
	return l, nil
}

func (s *Server) leaseRenew(ctx context.Context, c caller, a team.LeaseRef) (team.LeaseAcquireResult, error) {
	const op = team.OpLeaseRenew
	if _, _, err := s.member(c); err != nil {
		return team.LeaseAcquireResult{}, err
	}
	var res team.LeaseAcquireResult
	err := s.leaseDo(ctx, nil, func(tx *leaseTx) error {
		l, err := s.ownLease(ctx, tx, c, op, a.Lease, a.Session)
		if err != nil {
			return err
		}
		if l.State != team.LeaseHeldState {
			return proto.Errorf(proto.CodeConflict, "%s: lease %s is %s", op, l.ID, l.State)
		}
		r, ok := tx.head.ResourceByID(l.Resource)
		if !ok {
			return proto.Errorf(proto.CodeConflict, "%s: resource %s left the roster", op, l.Resource)
		}
		dur := l.Duration
		if a.Duration != "" {
			if dur, err = team.LeaseDuration(r, a.Duration); err != nil {
				return proto.Errorf(proto.CodeInvalid, "%s: %v", op, err)
			}
		} else if max, err := team.LeaseDuration(r, ""); err == nil && dur > max {
			dur = max // max_lease shrank since the grant
		}
		l.ExpiresAt = tx.now.Add(dur)
		tx.touch(l)
		res = grantResult(l)
		return nil
	})
	return res, err
}

func (s *Server) leaseRelease(ctx context.Context, c caller, a team.LeaseRef) (team.LeaseStateResult, error) {
	const op = team.OpLeaseRelease
	if _, _, err := s.member(c); err != nil {
		return team.LeaseStateResult{}, err
	}
	var res team.LeaseStateResult
	err := s.leaseDo(ctx, nil, func(tx *leaseTx) error {
		l, err := s.ownLease(ctx, tx, c, op, a.Lease, a.Session)
		if err != nil {
			return err
		}
		res = team.LeaseStateResult{Lease: l.ID, Resource: l.Resource, State: l.State}
		if tx.ls.live[l.ID] == nil {
			return nil // already ended: its final state, no error (pinned by implementation)
		}
		res.State = tx.release(l, "holder")
		tx.regrant(nil)
		return nil
	})
	return res, err
}

func (s *Server) leaseRespond(ctx context.Context, c caller, a team.LeaseRespondArgs) (team.LeaseStateResult, error) {
	const op = team.OpLeaseRespond
	if _, _, err := s.member(c); err != nil {
		return team.LeaseStateResult{}, err
	}
	if !team.ValidLeaseAnswer(a.Answer) {
		return team.LeaseStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: answer must be release, eta or refuse", op)
	}
	if a.Answer == team.LeaseAnswerETA && (a.ETAMinutes < 1 || a.ETAMinutes > team.MaxLeaseETAMinutes) {
		return team.LeaseStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: eta_minutes must be 1..%d", op, team.MaxLeaseETAMinutes)
	}
	var res team.LeaseStateResult
	err := s.leaseDo(ctx, nil, func(tx *leaseTx) error {
		l, err := s.ownLease(ctx, tx, c, op, a.Lease, a.Session)
		if err != nil {
			return err
		}
		if l.State != team.LeaseHeldState || tx.ls.live[l.ID] == nil {
			return proto.Errorf(proto.CodeConflict, "%s: lease %s is %s", op, l.ID, l.State)
		}
		res = team.LeaseStateResult{Lease: l.ID, Resource: l.Resource, State: l.State}
		tx.audit("lease_respond", map[string]any{"lease": l.ID, "resource": l.Resource, "user": c.user, "session": l.Session,
			"answer": a.Answer, "eta_minutes": a.ETAMinutes})
		switch a.Answer {
		case team.LeaseAnswerRelease:
			l.Answer = a.Answer
			res.State = tx.release(l, "answer")
			tx.regrant(nil)
		case team.LeaseAnswerETA:
			l.Answer, l.ETA, l.EscalatedAt, l.Escalation = a.Answer, tx.now.Add(time.Duration(a.ETAMinutes)*time.Minute), time.Time{}, ""
			tx.touch(l)
			for _, w := range tx.ls.waiting(l.Resource) {
				q := tx.queuedResult(w)
				tx.event(team.EventLeaseQueued, w.User, w.HostKey, team.LeaseEvent{Resource: w.Resource, Lease: w.ID,
					Session: w.Session, Holder: q.Holder, Mode: w.Mode, State: team.LeaseQueuedState, Position: q.Position, ETA: q.ETA})
			}
		case team.LeaseAnswerRefuse:
			l.Answer = a.Answer
			tx.escalate(l, team.LeaseReasonRefused)
		}
		return nil
	})
	return res, err
}

func (s *Server) leasesList(ctx context.Context, c caller, a team.LeasesArgs) (team.LeasesResult, error) {
	if _, _, err := s.member(c); err != nil {
		return team.LeasesResult{}, err
	}
	s.ls.mu.Lock()
	defer s.ls.mu.Unlock()
	s.ls.init()
	res := team.LeasesResult{Leases: []team.LeaseInfo{}, Queues: []team.LeaseQueue{}}
	all := s.ls.sorted(func(l *hubstore.Lease) bool { return a.Resource == "" || l.Resource == a.Resource })
	for _, l := range all {
		if l.State == team.LeaseHeldState {
			res.Leases = append(res.Leases, team.LeaseInfo{Lease: l.ID, Resource: l.Resource, Mode: l.Mode, Holder: *holderOf(l),
				Token: l.Token, Purpose: l.Purpose, Expires: leaseISO(l.ExpiresAt), RequestedBy: parseHolder(l.AskedBy),
				Answer: l.Answer, ETA: leaseISO(l.ETA), RequestedAt: leaseISO(l.AskedAt), Escalated: l.Escalation,
				EscalatedAt: leaseISO(l.EscalatedAt)})
			continue
		}
		res.Queues = append(res.Queues, team.LeaseQueue{Lease: l.ID, Resource: l.Resource, Position: s.ls.position(l), Mode: l.Mode,
			Holder: *holderOf(l), Purpose: l.Purpose, Since: leaseISO(l.RequestedAt)})
	}
	sort.SliceStable(res.Leases, func(i, j int) bool { return res.Leases[i].Resource < res.Leases[j].Resource })
	sort.SliceStable(res.Queues, func(i, j int) bool {
		if res.Queues[i].Resource != res.Queues[j].Resource {
			return res.Queues[i].Resource < res.Queues[j].Resource
		}
		return res.Queues[i].Position < res.Queues[j].Position
	})
	return res, nil
}

func (s *Server) leaseForce(ctx context.Context, c caller, a team.LeaseForceArgs) (team.LeaseStateResult, error) {
	const op = team.OpLeaseForce
	if _, _, err := s.member(c); err != nil {
		return team.LeaseStateResult{}, err
	}
	st := a.Release
	var res team.LeaseStateResult
	err := s.leaseDo(ctx, nil, func(tx *leaseTx) error {
		if !team.ValidLeaseID(st.Lease) {
			return proto.Errorf(proto.CodeInvalid, "%s: bad lease id %q", op, st.Lease)
		}
		l := tx.ls.live[st.Lease]
		if l == nil {
			if old, err := s.store.GetLease(ctx, st.Lease); err == nil {
				return proto.Errorf(proto.CodeConflict, "%s: lease %s is already %s", op, old.ID, old.State)
			}
			return proto.Errorf(proto.CodeNotFound, "%s: no lease %s", op, st.Lease)
		}
		if l.State != team.LeaseHeldState {
			return proto.Errorf(proto.CodeConflict, "%s: lease %s is %s, not held", op, l.ID, l.State)
		}
		if err := team.CheckForceRelease(st, s.team, c.user, l.ID, l.Resource, tx.head, tx.now); err != nil {
			return &forceRefused{err: err}
		}
		tx.end(l, team.LeaseForcedState, "by "+c.user)
		tx.audit("lease_forced", map[string]any{"by": c.user, "host": c.host, "kid": st.KID, "lease": l.ID, "resource": l.Resource,
			"holder": l.User + "/" + l.Session, "token": l.Token, "at": st.At})
		if c.user != l.User {
			tx.event(team.EventLeaseForced, c.user, "", team.LeaseEvent{Resource: l.Resource, Lease: l.ID, Session: l.Session,
				Holder: holderOf(l), Mode: l.Mode, State: team.LeaseForcedState, Token: l.Token, Reason: "by " + c.user})
		}
		tx.regrant(nil)
		res = team.LeaseStateResult{Lease: l.ID, Resource: l.Resource, State: team.LeaseForcedState}
		return nil
	})
	var fr *forceRefused
	if errors.As(err, &fr) {
		s.log.Info("hub: force_release refused", "by", c.user, "lease", st.Lease, "err", fr.err)
		s.auditf("lease_force_refused", map[string]any{"by": c.user, "host": c.host, "kid": st.KID, "lease": st.Lease,
			"resource": st.Resource})
		return team.LeaseStateResult{}, proto.WithCode(proto.CodeForbidden, fr.err)
	}
	return res, err
}

type forceRefused struct{ err error }

func (e *forceRefused) Error() string { return e.err.Error() }

// ---- lifecycle ----

// leasesSessionGone ends every lease of a session that left the team (full
// leave, a pruned join, or a join without cap resources).
func (s *Server) leasesSessionGone(ctx context.Context, user, session, reason string) {
	err := s.leaseDo(ctx, nil, func(tx *leaseTx) error {
		ls := tx.ls.ofSession(user, session)
		if len(ls) == 0 {
			return nil
		}
		for _, l := range ls {
			if tx.ls.live[l.ID] != nil {
				tx.release(l, reason)
			}
		}
		tx.regrant(nil)
		return nil
	})
	if err != nil && proto.CodeOf(err) != proto.CodeNotReady {
		s.log.Error("hub: release the leases of a session that left", "user", user, "session", session, "err", err)
	}
}

// leasesJoined follows a (re)join: copies go to the new host; a join without
// cap resources ends the session's leases.
func (s *Server) leasesJoined(ctx context.Context, user, session, host string, hasCap bool) {
	if !hasCap {
		s.leasesSessionGone(ctx, user, session, "cap resources removed")
		return
	}
	err := s.leaseDo(ctx, nil, func(tx *leaseTx) error {
		for _, l := range tx.ls.ofSession(user, session) {
			if l.HostKey != host {
				l.HostKey = host
				tx.touch(l)
			}
		}
		return nil
	})
	if err != nil && proto.CodeOf(err) != proto.CodeNotReady {
		s.log.Error("hub: lease host update", "err", err)
	}
}

// leasesRoster applies a new roster: leases of removed or observer members
// and of resources no longer listed end.
func (s *Server) leasesRoster(ctx context.Context, b *team.RosterBody) {
	err := s.leaseDo(ctx, b, func(tx *leaseTx) error {
		for _, l := range tx.ls.sorted(func(*hubstore.Lease) bool { return true }) {
			if tx.ls.live[l.ID] == nil {
				continue
			}
			reason := ""
			if m, ok := b.MemberByUser(l.User); !ok {
				reason = "member removed"
			} else if !m.CanAct() {
				reason = "member cannot hold leases"
			} else if _, ok := b.ResourceByID(l.Resource); !ok {
				reason = "resource removed"
			}
			if reason != "" {
				tx.release(l, reason)
			}
		}
		tx.regrant(nil)
		return nil
	})
	if err != nil {
		s.log.Error("hub: apply a roster to the leases", "err", err)
	}
}

// ExpireLeases ends held leases that were not renewed by their expiry or
// whose holder's tunnel is down for more than 60 s, drops queued requests of
// hosts down that long, and escalates unanswered requests (the sweep runs it
// every 5 s).
func (s *Server) ExpireLeases(ctx context.Context) error {
	if s.head() == nil {
		return nil
	}
	return s.leaseDo(ctx, nil, func(tx *leaseTx) error {
		down := func(l *hubstore.Lease) bool {
			t, ok := tx.ls.down[l.HostKey]
			return ok && tx.now.Sub(t) > team.LeaseTunnelGrace
		}
		for _, l := range tx.ls.sorted(func(*hubstore.Lease) bool { return true }) {
			if tx.ls.live[l.ID] == nil {
				continue
			}
			switch {
			case l.State == team.LeaseHeldState && !tx.now.Before(l.ExpiresAt):
				tx.end(l, team.LeaseExpiredState, "not renewed")
			case l.State == team.LeaseHeldState && down(l):
				tx.end(l, team.LeaseExpiredState, "holder offline")
			case l.State == team.LeaseQueuedState && down(l):
				tx.end(l, team.LeaseCancelledState, "requester offline")
				tx.endGroup(l, "requester offline")
			}
		}
		tx.regrant(nil)
		for _, h := range tx.ls.sorted(func(l *hubstore.Lease) bool { return l.State == team.LeaseHeldState && !l.AskedAt.IsZero() }) {
			r, ok := tx.head.ResourceByID(h.Resource)
			held := modes(tx.ls.holders(h.Resource))
			waiting := false
			for _, w := range tx.ls.waiting(h.Resource) {
				if ok && !team.LeaseCompatible(r.Mode, w.Mode, held) {
					waiting = true
					break
				}
			}
			if !waiting { // nobody waits any more: the request is moot
				h.AskedAt, h.AskedBy, h.Answer, h.ETA, h.EscalatedAt, h.Escalation = time.Time{}, "", "", time.Time{}, time.Time{}, ""
				tx.touch(h)
				continue
			}
			if !h.EscalatedAt.IsZero() {
				continue
			}
			switch {
			case h.Answer == "" && tx.now.Sub(h.AskedAt) >= team.LeaseRespondTimeout:
				tx.escalate(h, team.LeaseReasonUnanswered)
			case h.Answer == team.LeaseAnswerETA && tx.now.After(h.ETA):
				tx.escalate(h, team.LeaseReasonETAPassed)
			}
		}
		return nil
	})
}

// PurgeLeases deletes ended leases older than the policy retention (the
// fencing counters stay).
func (s *Server) PurgeLeases(ctx context.Context) error {
	ret := team.DefaultRetention
	if b := s.head(); b != nil {
		ret = b.Policy.EffectiveRetention()
	}
	n, err := s.store.PurgeLeases(ctx, s.now().Add(-ret))
	if n > 0 {
		s.log.Info("hub: retention purge", "leases", n)
	}
	return err
}

func (s *Server) leaseLoop(ctx context.Context) {
	if !s.track() {
		return
	}
	defer s.wg.Done()
	t := time.NewTicker(leaseSweepInterval)
	defer t.Stop()
	lastPurge := time.Time{}
	for {
		if err := s.ExpireLeases(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.log.Error("hub: lease sweep", "err", err)
		}
		if time.Since(lastPurge) >= leasePurgeEvery {
			lastPurge = time.Now()
			if err := s.PurgeLeases(ctx); err != nil && !errors.Is(err, context.Canceled) {
				s.log.Error("hub: lease retention purge", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---- board ----

// boardLeases lists the roster's resources for the board: one row per held
// lease (the queue on the resource's first row), one row without holder for
// a free resource; key holds what the digest covers (holders and queues, not
// expiries: a renewal does not change the board).
func (s *Server) boardLeases(head *team.RosterBody) ([]team.BoardLease, string) {
	s.ls.mu.Lock()
	defer s.ls.mu.Unlock()
	s.ls.init()
	out := []team.BoardLease{}
	var key strings.Builder
	for i := range head.Resources {
		id := head.Resources[i].ID
		var queue []team.LeaseHolder
		for _, w := range s.ls.waiting(id) {
			queue = append(queue, *holderOf(w))
		}
		hs := s.ls.holders(id)
		key.WriteString("r" + id + "\x00")
		for _, q := range queue {
			key.WriteString("q" + q.User + "/" + q.Session + "\x00")
		}
		if len(hs) == 0 {
			out = append(out, team.BoardLease{Resource: id, Queue: queue})
			continue
		}
		for j, h := range hs {
			row := team.BoardLease{Resource: id, Holder: holderOf(h), Expires: leaseISO(h.ExpiresAt)}
			if j == 0 {
				row.Queue = queue
			}
			out = append(out, row)
			key.WriteString("h" + h.ID + "\x00")
		}
	}
	return out, key.String()
}
