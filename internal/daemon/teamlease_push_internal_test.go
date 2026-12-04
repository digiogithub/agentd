package daemon

import (
	"crypto/ecdsa"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

func leaseEv(s *Server, state, lease, reason, holder, by string) {
	s.bus.publish(proto.EvTeamLease, "", "", "", proto.TeamLeaseEventData{Team: "acme", Resource: "db", State: state, Lease: lease,
		Reason: reason, HolderUser: holder, ByUser: by})
}

// TestPushTeamLease: an escalation pushes team_lease (ids and closed words
// only) to the holder's owner and to a steward of the resource, never to a
// bystander, never for a plain request or a non-escalation reason; data
// tokens get a resolved push when the lease ends.
func TestPushTeamLease(t *testing.T) {
	f := newFakeFCM(t)
	s := pushServer(t, f, func(c *config.PushConfig) { c.On = append(c.On, proto.PushTeamLease) })
	if _, err := s.pushRegister(humanCaller, proto.PushRegisterArgs{Token: "DATA", Platform: "android", Name: "p", HostRef: "r", Mode: "data"}); err != nil {
		t.Fatal(err)
	}
	register(t, s, "NOTIF")
	keys := map[string]*ecdsa.PrivateKey{}
	for _, u := range []string{"ana", "beto", "cris", "dora"} {
		keys[u] = groupTestKey(t, u)
	}
	// This daemon is beto; cris stewards db.
	groupPushLinkWith(t, s, keys, func(b *team.RosterBody) {
		b.Resources = []team.Resource{{ID: "db", Mode: "exclusive", MaxLease: "1h", Stewards: []string{"cris"}},
			{ID: "cache", Mode: "exclusive", MaxLease: "1h", Stewards: []string{"beto"}}}
	})

	// A plain request, or a bystander's escalation (holder dora, steward cris): no push.
	leaseEv(s, "requested", "l1", "", "beto", "ana")
	leaseEv(s, "requested", "l1", "weird", "beto", "ana")
	leaseEv(s, "requested", "l2", team.LeaseReasonRefused, "dora", "ana")
	time.Sleep(150 * time.Millisecond)
	if f.count() != 0 {
		t.Fatalf("unexpected pushes: %d", f.count())
	}

	// Holder's owner (beto): both tokens.
	leaseEv(s, "requested", "l3", team.LeaseReasonUnanswered, "beto", "ana")
	ms := f.wait(t, 2)
	bt := byToken(ms)
	if len(bt["NOTIF"]) != 1 || len(bt["DATA"]) != 1 {
		t.Fatalf("messages %v", ms)
	}
	n := bt["NOTIF"][0]
	nd := n["data"].(map[string]any)
	want := map[string]string{"v": "1", "host": "hst", "host_ref": "ref1", "reason": "team_lease", "team": "acme", "resource": "db",
		"lease": "l3", "cause": "unanswered", "user": "beto", "by": "ana"}
	for k, v := range want {
		if nd[k] != v {
			t.Fatalf("data %s = %v, want %s (%v)", k, nd[k], v, nd)
		}
	}
	if notif := n["notification"].(map[string]any); notif["title"] != "db: lease escalado" {
		t.Fatalf("notification %v", notif)
	}
	dd := bt["DATA"][0]["data"].(map[string]any)
	if dd["tag"] != "hst/team/acme/lease/l3/team_lease" || dd["title"] != "db: lease escalado" {
		t.Fatalf("data-mode %v", dd)
	}

	// Resolved on release (data token only).
	leaseEv(s, "released", "l3", "answer", "beto", "")
	ms = f.wait(t, 3)
	rd := ms[2]["data"].(map[string]any)
	if ms[2]["token"] != "DATA" || rd["reason"] != proto.PushResolved || rd["resolves"] != proto.PushTeamLease ||
		rd["lease"] != "l3" || rd["tag"] != "hst/team/acme/lease/l3/team_lease" {
		t.Fatalf("resolved %v", ms[2])
	}
	// Nothing open any more: a second end pushes nothing.
	leaseEv(s, "released", "l3", "answer", "beto", "")
	time.Sleep(150 * time.Millisecond)
	if f.count() != 3 {
		t.Fatalf("count %d", f.count())
	}

	// Steward (resource cache stewarded by beto, holder dora): pushed.
	s.bus.publish(proto.EvTeamLease, "", "", "", proto.TeamLeaseEventData{Team: "acme", Resource: "cache", State: "requested",
		Lease: "l4", Reason: team.LeaseReasonDeadlock, HolderUser: "dora", ByUser: "cris"})
	ms = f.wait(t, 5)
	if d := ms[len(ms)-1]["data"].(map[string]any); d["lease"] != "l4" || d["cause"] != "deadlock" || d["by"] != "cris" {
		t.Fatalf("steward push %v", ms)
	}
}
