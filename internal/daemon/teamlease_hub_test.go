package daemon_test

import (
	"crypto/ecdsa"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

type leaseTeam struct {
	ca, cb  *client.Client
	api     *client.Client // ana's session "api" (cap resources)
	web     *client.Client // beto's session "web" (cap resources)
	web2    *client.Client // a second connection as "web" (for a blocking wait)
	anaDev  *ecdsa.PrivateKey
	betoDev *ecdsa.PrivateKey
}

// startLeaseTeam links ana (admin) and beto (member) to the real hub with
// resource db (exclusive, max 1h, no stewards) and joins ana's "api" and
// beto's "web" with cap resources.
func startLeaseTeam(t *testing.T) *leaseTeam {
	t.Helper()
	bootstrap := startRealHub(t)
	a := startChannelDaemon(t)
	ca := a.dial(t)
	if _, err := ca.TeamJoinLink(proto.TeamJoinLinkArgs{Link: bootstrap, User: "ana", Display: "Ana"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "ana pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	anaDev, betoDev := testDeviceKey(t, "ana-phone"), testDeviceKey(t, "beto-phone")
	body := team.RosterBody{Team: "acme", Version: 1, Members: []team.Member{{User: "ana", Role: team.RoleAdmin,
		Hosts: []team.Host{{Key: hostKeyOf(t, a)}}, Devices: []team.Device{deviceEntry(t, anaDev, "ana-phone", true)}}},
		Channels:  []team.Channel{{Name: "backend"}},
		Resources: []team.Resource{{ID: "db", Mode: team.ModeExclusive, MaxLease: "1h"}}}
	g := signRoster(t, anaDev, body, team.GenesisPrev)
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g), Body: g.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "ana online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 1 })
	inv, err := ca.TeamInvite(proto.TeamInviteArgs{Role: "member", TTL: "5m"})
	if err != nil {
		t.Fatal(err)
	}
	b := startChannelDaemon(t)
	cb := b.dial(t)
	if _, err := cb.TeamJoinLink(proto.TeamJoinLinkArgs{Link: inv.Link, User: "beto", Display: "Beto"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, cb, "beto pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	body.Version = 2
	body.Members = append(body.Members, team.Member{User: "beto", Role: team.RoleMember,
		Hosts: []team.Host{{Key: hostKeyOf(t, b)}}, Devices: []team.Device{deviceEntry(t, betoDev, "beto-phone", false)}})
	g2 := signRoster(t, anaDev, body, hashOf(t, g))
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g2), Body: g2.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, cb, "beto online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })
	waitTeam(t, ca, "ana at v2", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })

	join := func(c *client.Client, name string) {
		catSession(t, c, name)
		if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: name, TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"},
			Caps: []string{"post", "resources"}}}); err != nil {
			t.Fatal(err)
		}
		waitInbox(t, c, name, "Team briefing")
	}
	join(ca, "api")
	join(cb, "web")
	return &leaseTeam{ca: ca, cb: cb, api: dialAsSrv(t, a.sock, a.srv, "api"), web: dialAsSrv(t, b.sock, b.srv, "web"),
		web2:   dialAsSrv(t, b.sock, b.srv, "web"),
		anaDev: anaDev, betoDev: betoDev}
}

func heldLeases(t *testing.T, c *client.Client) []team.LeaseInfo {
	t.Helper()
	res, err := c.TeamLeases(proto.TeamLeasesArgs{})
	if err != nil {
		t.Fatalf("team_leases: %v", err)
	}
	var out []team.LeaseInfo
	for _, r := range res.Leases {
		var l team.LeaseInfo
		if err := json.Unmarshal(r, &l); err != nil {
			t.Fatal(err)
		}
		out = append(out, l)
	}
	return out
}

// TestTeamLeaseNegotiationAndForce: ana's api holds db; beto's web queues
// (and waits); api gets the request notice and answers release; web is
// granted with a higher fencing token; then ana (admin) force-releases it
// with a statement signed by her device and web is told.
func TestTeamLeaseNegotiationAndForce(t *testing.T) {
	x := startLeaseTeam(t)
	// Humans do not hold leases; unknown resources are not_found.
	if _, err := x.ca.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{TeamLeaseReq: proto.TeamLeaseReq{Resource: "db"}}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("human acquire: %v", err)
	}
	if _, err := x.api.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{TeamLeaseReq: proto.TeamLeaseReq{Resource: "nope"}}); client.ErrorCode(err) != proto.CodeNotFound {
		t.Fatalf("unknown resource: %v", err)
	}
	first, err := x.api.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{TeamLeaseReq: proto.TeamLeaseReq{Resource: "db", Purpose: "migration"}})
	if err != nil || first.Queued || first.Token == 0 || first.Team != "acme" || first.Mode != team.LeaseModeExclusive {
		t.Fatalf("api acquire %+v %v", first, err)
	}

	// web waits in the background for the grant.
	type got struct {
		l   proto.TeamLease
		err error
	}
	done := make(chan got, 1)
	go func() {
		l, err := x.web2.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{Wait: 30,
			TeamLeaseReq: proto.TeamLeaseReq{Resource: "db", Purpose: "load test fixtures"}})
		done <- got{l, err}
	}()

	// The holder session gets the closed-choice notice.
	m := waitInbox(t, x.ca, "api", "[agentd team lease db requested]")
	if m.Kind != "team_notice" {
		t.Fatalf("notice kind %q", m.Kind)
	}
	for _, want := range []string{"beto/web", first.Lease, "agentd_lease_respond", `"load test fixtures"`} {
		if !strings.Contains(m.Body, want) {
			t.Fatalf("notice %q lacks %q", m.Body, want)
		}
	}
	waitDump(t, x.ca, "api", "[agentd team lease db requested]")
	ls := heldLeases(t, x.cb)
	if len(ls) != 1 || ls[0].RequestedBy == nil || ls[0].RequestedBy.Session != "web" {
		t.Fatalf("leases while requested %+v", ls)
	}
	// Only the holder answers; a bad answer is invalid.
	if _, err := x.web.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Lease: first.Lease, Answer: "release"}); err == nil {
		t.Fatal("a waiter answered for the holder")
	}
	if _, err := x.api.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Lease: first.Lease, Answer: "maybe"}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("bad answer: %v", err)
	}
	st, err := x.api.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Lease: first.Lease, Answer: "release"})
	if err != nil || st.State != team.LeaseReleasedState {
		t.Fatalf("respond release %+v %v", st, err)
	}
	var g got
	select {
	case g = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("web's acquire was not granted")
	}
	if g.err != nil || g.l.Queued || g.l.Token <= first.Token {
		t.Fatalf("web grant %+v %v (first token %d)", g.l, g.err, first.Token)
	}
	ls = heldLeases(t, x.ca)
	if len(ls) != 1 || ls[0].Holder.User != "beto" || ls[0].Token != g.l.Token {
		t.Fatalf("leases after the hand-over %+v", ls)
	}

	// Forced release: beto is no steward (refused locally), ana is admin.
	mk := func(k *ecdsa.PrivateKey, by string) team.SignedForceRelease {
		st := team.ForceReleaseStatement{Team: "acme", Resource: "db", Lease: g.l.Lease, By: by, At: team.FormatTime(time.Now())}
		sig, err := team.SignStatement(k, st)
		if err != nil {
			t.Fatal(err)
		}
		return team.SignedForceRelease{ForceReleaseStatement: st, Signature: sig}
	}
	if _, err := x.cb.TeamLeaseForce("", mk(x.betoDev, "beto")); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("non-steward force: %v", err)
	}
	if _, err := x.api.TeamLeaseForce("", mk(x.anaDev, "ana")); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("session force: %v", err)
	}
	fs, err := x.ca.TeamLeaseForce("", mk(x.anaDev, "ana"))
	if err != nil || fs.State != team.LeaseForcedState {
		t.Fatalf("admin force %+v %v", fs, err)
	}
	waitInbox(t, x.cb, "web", "[agentd team lease db forced]")
	testutil.WaitFor(t, 5*time.Second, func() bool { return len(heldLeases(t, x.cb)) == 0 }, "no lease after the forced release", nil)
	if _, err := x.web.TeamLeaseRenew(proto.TeamLeaseRefArgs{Lease: g.l.Lease}); err == nil {
		t.Fatal("renewed a forced lease")
	}

	// A grant from the queue nobody waits for is typed in as a notice.
	w2, err := x.web.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{TeamLeaseReq: proto.TeamLeaseReq{Resource: "db"}})
	if err != nil || w2.Queued || w2.Token <= g.l.Token {
		t.Fatalf("web re-acquire %+v %v", w2, err)
	}
	q, err := x.api.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{TeamLeaseReq: proto.TeamLeaseReq{Resource: "db", Purpose: "again"}})
	if err != nil || !q.Queued || q.Position != 1 || q.Holder != "beto/web" {
		t.Fatalf("api queued %+v %v", q, err)
	}
	if rs, err := x.web.TeamLeaseRelease(proto.TeamLeaseRefArgs{Lease: w2.Lease}); err != nil || rs.State != team.LeaseReleasedState {
		t.Fatalf("web release %+v %v", rs, err)
	}
	waitInbox(t, x.ca, "api", "[agentd team lease db granted]")
}

// TestTeamLeaseRespondByOwner: the owner (a human on the socket) answers a
// request for the session that holds the lease; the session is told, the hub
// lists the request fields, and nobody else may answer for it.
func TestTeamLeaseRespondByOwner(t *testing.T) {
	x := startLeaseTeam(t)
	first, err := x.api.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{TeamLeaseReq: proto.TeamLeaseReq{Resource: "db", Purpose: "migration"}})
	if err != nil || first.Queued {
		t.Fatalf("api acquire %+v %v", first, err)
	}
	if _, err := x.web2.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{TeamLeaseReq: proto.TeamLeaseReq{Resource: "db", Purpose: "tests"}}); err != nil {
		t.Fatal(err)
	}
	waitInbox(t, x.ca, "api", "[agentd team lease db requested]")
	ls := heldLeases(t, x.ca)
	if len(ls) != 1 || ls[0].RequestedAt == "" || ls[0].Escalated != "" || ls[0].EscalatedAt != "" {
		t.Fatalf("request fields %+v", ls)
	}

	// A session cannot name another session; a human needs a name; the name
	// must be the holder.
	if _, err := x.web.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Name: "api", Lease: first.Lease, Answer: "release"}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("session naming another: %v", err)
	}
	if _, err := x.ca.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Lease: first.Lease, Answer: "release"}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("human without name: %v", err)
	}
	if _, err := x.ca.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Name: "nope", Lease: first.Lease, Answer: "release"}); client.ErrorCode(err) != proto.CodeNotFound {
		t.Fatalf("unknown session: %v", err)
	}
	if _, err := x.ca.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Name: "api", Lease: first.Lease, Answer: "maybe"}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("bad answer: %v", err)
	}
	if _, err := x.cb.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Name: "web", Lease: first.Lease, Answer: "release"}); err == nil {
		t.Fatal("beto answered for a lease his session does not hold")
	}

	// ETA: the hub records it and the session gets a notice.
	st, err := x.ca.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Name: "api", Lease: first.Lease, Answer: "eta", ETAMinutes: 5})
	if err != nil || st.State != team.LeaseHeldState {
		t.Fatalf("eta by owner %+v %v", st, err)
	}
	m := waitInbox(t, x.ca, "api", "[agentd team lease db answered by owner]")
	if m.Kind != "team_notice" || !strings.Contains(m.Body, "5 minutes") || !strings.Contains(m.Body, "@ana") {
		t.Fatalf("notice %+v", m)
	}
	if l := heldLeases(t, x.ca); len(l) != 1 || l[0].Answer != "eta" || l[0].ETA == "" {
		t.Fatalf("lease after eta %+v", l)
	}

	// Release by the owner: the waiter is granted.
	if st, err := x.ca.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Name: "api", Lease: first.Lease, Answer: "release"}); err != nil || st.State != team.LeaseReleasedState {
		t.Fatalf("release by owner %+v %v", st, err)
	}
	testutil.WaitFor(t, 10*time.Second, func() bool {
		l := heldLeases(t, x.ca)
		return len(l) == 1 && l[0].Holder.User == "beto"
	}, "web granted after the owner's release", nil)
}
