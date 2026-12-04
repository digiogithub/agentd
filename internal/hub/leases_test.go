package hub

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

type leaseFixture struct {
	h                     *testHub
	clock                 *testClock
	anaK, betoK, doraK    *ecdsa.PrivateKey
	anaM, betoM, doraM    *member
	ana, beto, dora       *relaywire.Mux
	anaSub, betoSub, dSub *subscription
	prev                  string
	version               uint64
	resources             []team.Resource
	withDora              bool
}

func defaultResources() []team.Resource {
	rs := []team.Resource{
		{ID: "db", Mode: team.ModeExclusive, MaxLease: "1h", Stewards: []string{"beto"}},
		{ID: "disk", Mode: team.ModeExclusive, MaxLease: "1h"},
		{ID: "cache", Mode: "shared:2", MaxLease: "1h"},
		{ID: "doc", Mode: team.ModeRW, MaxLease: "1h"},
	}
	for i := 1; i <= 9; i++ {
		rs = append(rs, team.Resource{ID: fmt.Sprintf("r%d", i), Mode: team.ModeExclusive, MaxLease: "1h"})
	}
	return rs
}

// body: ana (admin), beto (member, steward of db), dora (member).
func (f *leaseFixture) body() team.RosterBody {
	members := []team.Member{
		{User: "ana", Role: team.RoleAdmin, Hosts: []team.Host{{Key: f.anaM.key()}}, Devices: []team.Device{device(nil, f.anaK, "desk", true)}},
		{User: "beto", Role: team.RoleMember, Hosts: []team.Host{{Key: f.betoM.key()}}, Devices: []team.Device{device(nil, f.betoK, "pixel", false)}},
	}
	if f.withDora {
		members = append(members, team.Member{User: "dora", Role: team.RoleMember, Hosts: []team.Host{{Key: f.doraM.key()}},
			Devices: []team.Device{device(nil, f.doraK, "phone", false)}})
	}
	return team.RosterBody{Team: "acme", Version: f.version, Members: members,
		Channels: []team.Channel{{Name: "backend"}}, Resources: f.resources}
}

func (f *leaseFixture) propose(t *testing.T) {
	t.Helper()
	f.version++
	a := propose(t, f.anaK, f.body(), f.prev)
	if err := call(f.ana, team.OpRosterPropose, a, nil); err != nil {
		t.Fatalf("propose v%d: %v", f.version, err)
	}
	f.prev = stHash(t, a)
}

func newLeaseFixture(t *testing.T) *leaseFixture {
	t.Helper()
	clock := &testClock{t: time.Now().UTC().Truncate(time.Second)}
	h, ana, mux, k := bootstrapped(t, Config{HeartbeatInterval: time.Hour, Now: clock.now})
	f := &leaseFixture{h: h, clock: clock, anaK: k, betoK: deviceKey(t, "beto"), doraK: deviceKey(t, "dora"),
		anaM: ana, betoM: newMember(t, "beto"), doraM: newMember(t, "dora"), ana: mux, prev: h.Genesis(), version: 1,
		resources: defaultResources(), withDora: true}
	f.propose(t)
	f.beto = mustConnect(t, f.betoM, h)
	f.dora = mustConnect(t, f.doraM, h)
	f.anaSub = subscribe(t, f.ana, team.SubscribeArgs{})
	f.betoSub = subscribe(t, f.beto, team.SubscribeArgs{})
	f.dSub = subscribe(t, f.dora, team.SubscribeArgs{})
	caps := []string{team.CapPost, team.CapResources}
	join(t, f.ana, "a1", []string{"backend"}, caps)
	join(t, f.ana, "a2", []string{"backend"}, caps)
	join(t, f.ana, "nocap", []string{"backend"}, []string{team.CapPost})
	join(t, f.beto, "b1", []string{"backend"}, caps)
	join(t, f.dora, "d1", []string{"backend"}, caps)
	return f
}

func acquire(t *testing.T, mux *relaywire.Mux, session, resource, mode, dur string) team.LeaseAcquireResult {
	t.Helper()
	var r team.LeaseAcquireResult
	if err := call(mux, team.OpLeaseAcquire, team.LeaseAcquireArgs{Session: session, Resource: resource, Mode: mode,
		Purpose: "work on " + resource, Duration: dur}, &r); err != nil {
		t.Fatalf("acquire %s %s: %v", session, resource, err)
	}
	return r
}

func release(t *testing.T, mux *relaywire.Mux, id string) team.LeaseStateResult {
	t.Helper()
	var r team.LeaseStateResult
	if err := call(mux, team.OpLeaseRelease, team.LeaseRef{Lease: id}, &r); err != nil {
		t.Fatalf("release %s: %v", id, err)
	}
	return r
}

func leasesOf(t *testing.T, mux *relaywire.Mux, resource string) team.LeasesResult {
	t.Helper()
	var r team.LeasesResult
	if err := call(mux, team.OpLeases, team.LeasesArgs{Resource: resource}, &r); err != nil {
		t.Fatalf("leases: %v", err)
	}
	return r
}

// wantLease returns the next event of kind (other kinds are skipped); its
// lease (when given) and reason must match.
func wantLease(t *testing.T, s *subscription, kind, lease, reason string) team.LeaseEvent {
	t.Helper()
	for {
		ev := s.next(t)
		if ev.Kind != kind {
			continue
		}
		var d team.LeaseEvent
		if err := json.Unmarshal(ev.Data, &d); err != nil {
			t.Fatal(err)
		}
		if (lease != "" && d.Lease != lease) || d.Reason != reason {
			t.Fatalf("want %s lease %s reason %q, got %+v", kind, lease, reason, d)
		}
		return d
	}
}

func forceStmt(t *testing.T, k *ecdsa.PrivateKey, by, resource, lease string, at time.Time) team.SignedForceRelease {
	t.Helper()
	st := team.ForceReleaseStatement{Team: "acme", Resource: resource, Lease: lease, By: by, At: team.FormatTime(at)}
	sig, err := team.SignStatement(k, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.SignedForceRelease{ForceReleaseStatement: st, Signature: sig}
}

func TestLeaseModesQueueAndFencing(t *testing.T) {
	f := newLeaseFixture(t)
	// Refusals.
	wantCode(t, call(f.ana, team.OpLeaseAcquire, team.LeaseAcquireArgs{Session: "nocap", Resource: "db"}, nil), proto.CodeForbidden)
	wantCode(t, call(f.ana, team.OpLeaseAcquire, team.LeaseAcquireArgs{Session: "ghost", Resource: "db"}, nil), proto.CodeForbidden)
	wantCode(t, call(f.ana, team.OpLeaseAcquire, team.LeaseAcquireArgs{Session: "a1", Resource: "nope"}, nil), proto.CodeNotFound)
	wantCode(t, call(f.ana, team.OpLeaseAcquire, team.LeaseAcquireArgs{Session: "a1", Resource: "db", Duration: "2h"}, nil), proto.CodeInvalid)
	wantCode(t, call(f.ana, team.OpLeaseAcquire, team.LeaseAcquireArgs{Session: "a1", Resource: "doc", Mode: "shared"}, nil), proto.CodeInvalid)

	// Exclusive: FIFO, fencing tokens grow.
	g := acquire(t, f.ana, "a1", "db", "", "")
	if g.Queued || g.Token != 1 || g.Lease == "" || g.Mode != team.LeaseModeExclusive {
		t.Fatalf("grant %+v", g)
	}
	if exp, _ := team.ParseTime(g.Expires); exp.Sub(f.clock.now()) != time.Hour {
		t.Fatalf("default duration = max_lease, got %s", g.Expires)
	}
	wantCode(t, call(f.ana, team.OpLeaseAcquire, team.LeaseAcquireArgs{Session: "a1", Resource: "db"}, nil), proto.CodeConflict)
	q := acquire(t, f.beto, "b1", "db", "", "10m")
	if !q.Queued || q.Position != 1 || q.Holder == nil || q.Holder.Session != "a1" || q.Lease == "" {
		t.Fatalf("queued %+v", q)
	}
	wantLease(t, f.betoSub, team.EventLeaseQueued, q.Lease, "")
	req := wantLease(t, f.anaSub, team.EventLeaseRequested, g.Lease, "")
	if req.By == nil || req.By.Session != "b1" || req.Purpose != "work on db" || req.Session != "a1" || req.Priority != "normal" {
		t.Fatalf("requested %+v", req)
	}
	q2 := acquire(t, f.dora, "d1", "db", "", "")
	if q2.Position != 2 {
		t.Fatalf("second waiter %+v", q2)
	}
	if r := release(t, f.ana, g.Lease); r.State != team.LeaseReleasedState {
		t.Fatalf("release %+v", r)
	}
	gr := wantLease(t, f.betoSub, team.EventLeaseGranted, q.Lease, "")
	if gr.Token != 2 || gr.Session != "b1" {
		t.Fatalf("granted %+v", gr)
	}
	if r := release(t, f.ana, g.Lease); r.State != team.LeaseReleasedState {
		t.Fatalf("second release answers the final state: %+v", r)
	}
	ls := leasesOf(t, f.dora, "db")
	if len(ls.Leases) != 1 || ls.Leases[0].Token != 2 || ls.Leases[0].Holder.User != "beto" || len(ls.Queues) != 1 ||
		ls.Queues[0].Position != 1 || ls.Queues[0].Holder.Session != "d1" {
		t.Fatalf("leases %+v", ls)
	}

	// shared:2.
	acquire(t, f.ana, "a1", "cache", "", "")
	acquire(t, f.beto, "b1", "cache", "", "")
	if c := acquire(t, f.dora, "d1", "cache", "", ""); !c.Queued {
		t.Fatalf("third holder of shared:2 granted %+v", c)
	}

	// rw: readers share, a writer waits, a later reader does not overtake it.
	r1 := acquire(t, f.ana, "a1", "doc", team.LeaseRead, "")
	r2 := acquire(t, f.beto, "b1", "doc", team.LeaseRead, "")
	if r1.Queued || r2.Queued || r2.Token != r1.Token+1 {
		t.Fatalf("readers %+v %+v", r1, r2)
	}
	w := acquire(t, f.dora, "d1", "doc", "", "") // empty = write
	if !w.Queued || w.Mode != team.LeaseWrite {
		t.Fatalf("writer %+v", w)
	}
	if r3 := acquire(t, f.ana, "a2", "doc", team.LeaseRead, ""); !r3.Queued || r3.Position != 2 {
		t.Fatalf("a reader overtook the writer: %+v", r3)
	}
	release(t, f.ana, r1.Lease)
	release(t, f.beto, r2.Lease)
	if d := leasesOf(t, f.ana, "doc"); len(d.Leases) != 1 || d.Leases[0].Lease != w.Lease || d.Leases[0].Token != r2.Token+1 {
		t.Fatalf("writer not granted next: %+v", d)
	}
}

func TestLeaseFencingSurvivesRestart(t *testing.T) {
	f := newLeaseFixture(t)
	a := acquire(t, f.ana, "a1", "disk", "", "")
	release(t, f.ana, a.Lease)
	b := acquire(t, f.ana, "a1", "disk", "", "")
	if b.Token != 2 {
		t.Fatalf("token %d", b.Token)
	}
	if err := f.h.Close(); err != nil {
		t.Fatal(err)
	}
	f.h.open(t, Config{HeartbeatInterval: time.Hour, Now: f.clock.now})
	ana := mustConnect(t, f.anaM, f.h)
	if ls := leasesOf(t, ana, "disk"); len(ls.Leases) != 1 || ls.Leases[0].Lease != b.Lease || ls.Leases[0].Token != 2 {
		t.Fatalf("held lease lost across a restart: %+v", ls)
	}
	release(t, ana, b.Lease)
	if c := acquire(t, ana, "a1", "disk", "", ""); c.Token != 3 {
		t.Fatalf("token after restart %d (never reused)", c.Token)
	}
}

func TestLeaseAcquireAllAndCap(t *testing.T) {
	f := newLeaseFixture(t)
	held := acquire(t, f.ana, "a1", "disk", "", "")
	var all team.LeaseAcquireAllResult
	if err := call(f.beto, team.OpLeaseAcquireAll, team.LeaseAcquireAllArgs{Session: "b1", Resources: []team.LeaseAcquireArgs{
		{Resource: "db"}, {Resource: "disk"}}}, &all); err != nil {
		t.Fatal(err)
	}
	if !all.Queued || len(all.Leases) != 2 || all.Leases[0].Token != 0 || all.Leases[1].Token != 0 {
		t.Fatalf("acquire_all must be all or none: %+v", all)
	}
	// db stays free but reserved for the group: a later request waits.
	if d := acquire(t, f.dora, "d1", "db", "", ""); !d.Queued || d.Position != 2 {
		t.Fatalf("overtook the group: %+v", d)
	}
	release(t, f.ana, held.Lease)
	g1, g2 := wantLease(t, f.betoSub, team.EventLeaseGranted, "", ""), wantLease(t, f.betoSub, team.EventLeaseGranted, "", "")
	if g1.Resource != "db" || g1.Token != 1 || g1.Session != "b1" || g2.Resource != "disk" || g2.Token != 2 {
		t.Fatalf("group grants %+v %+v", g1, g2)
	}
	// Releasing a queued group request cancels the whole group.
	var grp team.LeaseAcquireAllResult
	if err := call(f.ana, team.OpLeaseAcquireAll, team.LeaseAcquireAllArgs{Session: "a2", Resources: []team.LeaseAcquireArgs{
		{Resource: "db"}, {Resource: "r9"}}}, &grp); err != nil || !grp.Queued {
		t.Fatalf("group %+v %v", grp, err)
	}
	if r := release(t, f.ana, grp.Leases[0].Lease); r.State != team.LeaseCancelledState {
		t.Fatalf("cancel %+v", r)
	}
	if ls := leasesOf(t, f.ana, "r9"); len(ls.Queues) != 0 || len(ls.Leases) != 0 {
		t.Fatalf("group member left behind: %+v", ls)
	}
	wantCode(t, call(f.ana, team.OpLeaseAcquireAll, team.LeaseAcquireAllArgs{Session: "a2", Resources: []team.LeaseAcquireArgs{
		{Resource: "r1"}, {Resource: "r1"}}}, nil), proto.CodeInvalid)
}

func TestLeaseCapPerSession(t *testing.T) {
	f := newLeaseFixture(t)
	for i := 1; i <= team.MaxLeasesPerSession; i++ {
		acquire(t, f.ana, "a1", fmt.Sprintf("r%d", i), "", "")
	}
	wantCode(t, call(f.ana, team.OpLeaseAcquire, team.LeaseAcquireArgs{Session: "a1", Resource: "r9"}, nil), proto.CodeBusy)
	wantCode(t, call(f.ana, team.OpLeaseAcquireAll, team.LeaseAcquireAllArgs{Session: "a1",
		Resources: []team.LeaseAcquireArgs{{Resource: "r9"}}}, nil), proto.CodeBusy)
	if r := acquire(t, f.ana, "a2", "r9", "", ""); r.Queued {
		t.Fatalf("another session %+v", r)
	}
}

func TestLeaseExpiryAndTunnelDown(t *testing.T) {
	f := newLeaseFixture(t)
	ctx := context.Background()
	a := acquire(t, f.ana, "a1", "db", "", "1m")
	q := acquire(t, f.beto, "b1", "db", "", "")
	var rn team.LeaseAcquireResult
	f.clock.add(50 * time.Second)
	if err := call(f.ana, team.OpLeaseRenew, team.LeaseRef{Lease: a.Lease, Duration: "2m"}, &rn); err != nil || rn.Token != a.Token {
		t.Fatalf("renew %+v %v", rn, err)
	}
	wantCode(t, call(f.ana, team.OpLeaseRenew, team.LeaseRef{Lease: a.Lease, Duration: "3h"}, nil), proto.CodeInvalid)
	wantCode(t, call(f.beto, team.OpLeaseRenew, team.LeaseRef{Lease: a.Lease}, nil), proto.CodeForbidden)
	wantCode(t, call(f.ana, team.OpLeaseRenew, team.LeaseRef{Lease: a.Lease, Session: "a2"}, nil), proto.CodeForbidden)
	f.clock.add(90 * time.Second)
	if err := f.h.ExpireLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if ls := leasesOf(t, f.ana, "db"); len(ls.Leases) != 1 || ls.Leases[0].Lease != a.Lease {
		t.Fatalf("renewed lease expired early: %+v", ls)
	}
	f.clock.add(31 * time.Second)
	if err := f.h.ExpireLeases(ctx); err != nil {
		t.Fatal(err)
	}
	wantLease(t, f.anaSub, team.EventLeaseExpired, a.Lease, "not renewed")
	if gr := wantLease(t, f.betoSub, team.EventLeaseGranted, q.Lease, ""); gr.Token != 2 {
		t.Fatalf("granted %+v", gr)
	}
	wantCode(t, call(f.ana, team.OpLeaseRenew, team.LeaseRef{Lease: a.Lease}, nil), proto.CodeConflict)

	// beto's daemon goes away: after 60 s without a tunnel the lease expires.
	_ = f.beto.Close()
	waitFor(t, "beto's tunnel down", func() bool {
		f.h.ls.mu.Lock()
		defer f.h.ls.mu.Unlock()
		_, ok := f.h.ls.down[f.betoM.key()]
		return ok
	})
	f.clock.add(team.LeaseTunnelGrace)
	if err := f.h.ExpireLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if ls := leasesOf(t, f.ana, "db"); len(ls.Leases) != 1 {
		t.Fatalf("expired within the grace: %+v", ls)
	}
	f.clock.add(time.Second)
	if err := f.h.ExpireLeases(ctx); err != nil {
		t.Fatal(err)
	}
	if ls := leasesOf(t, f.ana, "db"); len(ls.Leases) != 0 {
		t.Fatalf("lease of an offline holder kept: %+v", ls)
	}
}

func TestLeaseDeadlock(t *testing.T) {
	f := newLeaseFixture(t)
	a := acquire(t, f.ana, "a1", "db", "", "")
	b := acquire(t, f.beto, "b1", "disk", "", "")
	acquire(t, f.ana, "a1", "disk", "", "")
	wantLease(t, f.betoSub, team.EventLeaseRequested, b.Lease, "")
	acquire(t, f.beto, "b1", "db", "", "")
	wantLease(t, f.anaSub, team.EventLeaseRequested, a.Lease, "")
	// The cycle a1 -> disk(b1) -> db(a1): both holders hear "deadlock".
	da := wantLease(t, f.anaSub, team.EventLeaseRequested, a.Lease, team.LeaseReasonDeadlock)
	db := wantLease(t, f.betoSub, team.EventLeaseRequested, b.Lease, team.LeaseReasonDeadlock)
	if da.By == nil || da.By.Session != "b1" || db.By == nil || db.By.Session != "a1" {
		t.Fatalf("deadlock events %+v %+v", da, db)
	}
}

func TestLeaseNegotiation(t *testing.T) {
	f := newLeaseFixture(t)
	ctx := context.Background()
	a := acquire(t, f.dora, "d1", "db", "", "")
	acquire(t, f.ana, "a1", "db", "", "")
	wantLease(t, f.dSub, team.EventLeaseRequested, a.Lease, "")
	// No answer in 10 minutes: the steward (beto), the holder (dora) and the
	// requester (ana) hear about it.
	f.clock.add(team.LeaseRespondTimeout)
	if err := f.h.ExpireLeases(ctx); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*subscription{f.dSub, f.anaSub, f.betoSub} {
		wantLease(t, s, team.EventLeaseRequested, a.Lease, team.LeaseReasonUnanswered)
	}
	if ls := leasesOf(t, f.ana, "db"); ls.Leases[0].RequestedBy == nil || ls.Leases[0].RequestedBy.Session != "a1" {
		t.Fatalf("requested_by %+v", ls.Leases[0])
	} else if l := ls.Leases[0]; l.RequestedAt == "" || l.Escalated != team.LeaseReasonUnanswered || l.EscalatedAt == "" {
		t.Fatalf("escalation fields %+v", l)
	}
	// eta: waiters learn it; once it passes, escalate again.
	wantCode(t, call(f.dora, team.OpLeaseRespond, team.LeaseRespondArgs{Lease: a.Lease, Answer: "later"}, nil), proto.CodeInvalid)
	wantCode(t, call(f.dora, team.OpLeaseRespond, team.LeaseRespondArgs{Lease: a.Lease, Answer: "eta"}, nil), proto.CodeInvalid)
	wantCode(t, call(f.ana, team.OpLeaseRespond, team.LeaseRespondArgs{Lease: a.Lease, Answer: "release"}, nil), proto.CodeForbidden)
	var st team.LeaseStateResult
	if err := call(f.dora, team.OpLeaseRespond, team.LeaseRespondArgs{Lease: a.Lease, Answer: "eta", ETAMinutes: 5}, &st); err != nil ||
		st.State != team.LeaseHeldState {
		t.Fatalf("eta %+v %v", st, err)
	}
	if ev := wantLease(t, f.anaSub, team.EventLeaseQueued, "", ""); ev.ETA == "" {
		t.Fatalf("waiter not told the eta: %+v", ev)
	}
	if l := leasesOf(t, f.ana, "db").Leases[0]; l.RequestedAt == "" || l.Escalated != "" || l.EscalatedAt != "" {
		t.Fatalf("eta answer must clear the escalation: %+v", l)
	}
	f.clock.add(6 * time.Minute)
	if err := f.h.ExpireLeases(ctx); err != nil {
		t.Fatal(err)
	}
	wantLease(t, f.betoSub, team.EventLeaseRequested, a.Lease, team.LeaseReasonETAPassed)
	if l := leasesOf(t, f.ana, "db").Leases[0]; l.Escalated != team.LeaseReasonETAPassed {
		t.Fatalf("eta_passed fields %+v", l)
	}
	if err := call(f.dora, team.OpLeaseRespond, team.LeaseRespondArgs{Lease: a.Lease, Answer: "refuse"}, &st); err != nil {
		t.Fatal(err)
	}
	wantLease(t, f.betoSub, team.EventLeaseRequested, a.Lease, team.LeaseReasonRefused)
	if err := call(f.dora, team.OpLeaseRespond, team.LeaseRespondArgs{Lease: a.Lease, Answer: "release"}, &st); err != nil ||
		st.State != team.LeaseReleasedState {
		t.Fatalf("release answer %+v %v", st, err)
	}
	// The escalated lease ended: the steward and the requester hear it too.
	wantLease(t, f.betoSub, team.EventLeaseReleased, a.Lease, "answer")
	wantLease(t, f.anaSub, team.EventLeaseReleased, a.Lease, "answer")
	if gr := wantLease(t, f.anaSub, team.EventLeaseGranted, "", ""); gr.Session != "a1" || gr.Token != 2 {
		t.Fatalf("granted %+v", gr)
	}
	if ls := leasesOf(t, f.ana, "db"); len(ls.Leases) != 1 || ls.Leases[0].RequestedAt != "" || ls.Leases[0].Escalated != "" {
		t.Fatalf("new holder carries request fields: %+v", ls.Leases)
	}
}

func TestLeaseForce(t *testing.T) {
	f := newLeaseFixture(t)
	now := f.clock.now()
	a := acquire(t, f.dora, "d1", "db", "", "")
	acquire(t, f.ana, "a1", "db", "", "")
	force := func(mux *relaywire.Mux, st team.SignedForceRelease) error {
		return call(mux, team.OpLeaseForce, team.LeaseForceArgs{Release: st}, nil)
	}
	// Forged: dora's key signs for beto.
	wantCode(t, force(f.beto, forceStmt(t, f.doraK, "beto", "db", a.Lease, now)), proto.CodeForbidden)
	// Non-steward member with a valid signature.
	wantCode(t, force(f.dora, forceStmt(t, f.doraK, "dora", "db", a.Lease, now)), proto.CodeForbidden)
	// A statement signed for someone else than the caller.
	wantCode(t, force(f.ana, forceStmt(t, f.betoK, "beto", "db", a.Lease, now)), proto.CodeForbidden)
	// Stale or for another resource.
	wantCode(t, force(f.beto, forceStmt(t, f.betoK, "beto", "db", a.Lease, now.Add(-2*time.Hour))), proto.CodeForbidden)
	wantCode(t, force(f.beto, forceStmt(t, f.betoK, "beto", "disk", a.Lease, now)), proto.CodeForbidden)
	// The steward forces it: holder told, the waiter granted.
	var st team.LeaseStateResult
	if err := call(f.beto, team.OpLeaseForce, team.LeaseForceArgs{Release: forceStmt(t, f.betoK, "beto", "db", a.Lease, now)}, &st); err != nil ||
		st.State != team.LeaseForcedState {
		t.Fatalf("force %+v %v", st, err)
	}
	wantLease(t, f.dSub, team.EventLeaseRequested, a.Lease, "")
	if ev := wantLease(t, f.dSub, team.EventLeaseForced, a.Lease, "by beto"); ev.Session != "d1" {
		t.Fatalf("forced event %+v", ev)
	}
	gr := wantLease(t, f.anaSub, team.EventLeaseGranted, "", "")
	wantCode(t, force(f.beto, forceStmt(t, f.betoK, "beto", "db", a.Lease, now)), proto.CodeConflict)
	// An admin forces any lease.
	if err := call(f.ana, team.OpLeaseForce, team.LeaseForceArgs{Release: forceStmt(t, f.anaK, "ana", "db", gr.Lease, now)}, &st); err != nil {
		t.Fatalf("admin force: %v", err)
	}
	if c, err := VerifyAudit(f.h.dir + "/" + AuditFileName); err != nil || c == 0 {
		t.Fatalf("audit chain %d %v", c, err)
	}
}

func TestLeaseReleaseOnLeaveAndRoster(t *testing.T) {
	f := newLeaseFixture(t)
	a := acquire(t, f.ana, "a1", "db", "", "")
	q := acquire(t, f.beto, "b1", "db", "", "")
	d := acquire(t, f.dora, "d1", "disk", "", "")
	if err := call(f.ana, team.OpLeave, team.LeaveArgs{Session: "a1"}, nil); err != nil {
		t.Fatal(err)
	}
	wantLease(t, f.anaSub, team.EventLeaseReleased, a.Lease, "session left")
	wantLease(t, f.betoSub, team.EventLeaseGranted, q.Lease, "")
	// A join without cap resources ends the session's leases.
	join(t, f.beto, "b1", []string{"backend"}, []string{team.CapPost})
	wantLease(t, f.betoSub, team.EventLeaseReleased, q.Lease, "cap resources removed")

	// Roster: disk removed and dora removed.
	f.resources = defaultResources()[:1]
	f.withDora = false
	join(t, f.beto, "b1", []string{"backend"}, []string{team.CapResources})
	acquire(t, f.beto, "b1", "db", "", "")
	f.propose(t)
	if ls := leasesOf(t, f.ana, ""); len(ls.Leases) != 1 || ls.Leases[0].Resource != "db" {
		t.Fatalf("leases after roster %+v", ls)
	}
	if ls := leasesOf(t, f.ana, "disk"); len(ls.Leases) != 0 || d.Lease == "" {
		t.Fatalf("lease of a removed resource kept: %+v", ls)
	}
}

func TestLeaseBoard(t *testing.T) {
	f := newLeaseFixture(t)
	empty := boardOf(t, f.dora, "")
	if len(empty.Leases) != len(f.resources) || empty.Leases[0].Holder != nil {
		t.Fatalf("free resources %+v", empty.Leases)
	}
	a := acquire(t, f.ana, "a1", "db", "", "")
	acquire(t, f.beto, "b1", "db", "", "")
	b := boardOf(t, f.dora, "")
	if b.Digest == empty.Digest || b.Leases[0].Resource != "db" || b.Leases[0].Holder == nil || b.Leases[0].Holder.Session != "a1" ||
		len(b.Leases[0].Queue) != 1 || b.Leases[0].Queue[0].Session != "b1" || b.Leases[0].Expires == "" {
		t.Fatalf("board leases %+v", b.Leases)
	}
	if err := call(f.ana, team.OpLeaseRenew, team.LeaseRef{Lease: a.Lease}, nil); err != nil {
		t.Fatal(err)
	}
	if nm := boardOf(t, f.dora, b.Digest); !nm.NotModified {
		t.Fatal("a renewal changed the board digest")
	}
}
