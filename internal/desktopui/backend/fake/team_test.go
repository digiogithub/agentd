package fake

import (
	"context"
	"testing"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

func TestTeamSeedAndAdminOnlyOps(t *testing.T) {
	f := New()
	f.Delay = 0
	ctx := context.Background()
	sts, err := f.TeamStatus(ctx, "estudio")
	if err != nil || len(sts) != 1 || sts[0].Team != "acme" || sts[0].Role != "admin" || sts[0].RosterVersion != 1 {
		t.Fatalf("status %+v %v", sts, err)
	}
	res, err := f.TeamMembers(ctx, "estudio", "acme")
	if err != nil || res.Version != 1 || len(res.Body) == 0 {
		t.Fatalf("members %+v %v", res, err)
	}
	// labs has no roster yet: members not_ready, pending allowed (bootstrap).
	if _, err := f.TeamMembers(ctx, "vps-hetzner", "labs"); proto.CodeOf(err) != proto.CodeNotReady {
		t.Errorf("members of labs: %v", err)
	}
	if _, err := f.TeamPending(ctx, "vps-hetzner", ""); proto.CodeOf(err) != proto.CodeForbidden {
		t.Errorf("pending of labs: %v", err)
	}
	if _, err := f.TeamStatus(ctx, "no-host"); err == nil {
		t.Error("unknown host")
	}
}

func TestTeamProposeVerifiesLikeTheHub(t *testing.T) {
	f := New()
	f.Delay = 0
	ctx := context.Background()
	// A proposal signed by a key that is not an admin device is refused.
	stranger, _ := team.GenerateDeviceKey()
	head, _ := f.TeamMembers(ctx, "estudio", "acme")
	body, _ := team.DecodeB64(head.Body)
	parsed, _ := team.ParseRosterBody(body)
	parsed.Version = 2
	raw, _ := jsonMarshal(parsed)
	prev := team.SignedRoster{RosterStatement: team.RosterStatement{Team: "acme", Version: 1, Prev: "-", Body: head.Statement.Body, IssuedAt: head.Statement.IssuedAt}}
	ph, _ := team.StatementHash(prev.RosterStatement)
	st := team.RosterStatement{Team: "acme", Version: 2, Prev: ph, Body: team.HashHex(raw), IssuedAt: "2026-12-02T10:00:00Z"}
	sig, _ := team.SignStatement(stranger, st)
	_, err := f.TeamRosterPropose(ctx, "estudio", "acme", proto.TeamRosterStatement{Team: "acme", Version: 2, Prev: ph, Body: st.Body,
		IssuedAt: st.IssuedAt, KID: sig.KID, Sig: sig.Sig}, team.EncodeB64(raw))
	if err == nil {
		t.Fatal("stranger's roster accepted")
	}
	if ps := f.TeamProposals(); len(ps) != 1 || ps[0].Accepted {
		t.Errorf("proposals %+v", ps)
	}
}

func TestTeamRelayHostNeedsCap(t *testing.T) {
	f := New()
	f.Delay = 0
	f.mu.Lock()
	h := f.hostLocked("nube")
	h.st.Host.Relay.Scope = backend.ScopeView
	f.mu.Unlock()
	if _, err := f.TeamStatus(context.Background(), "nube"); proto.CodeOf(err) != proto.CodeForbidden {
		t.Errorf("view device: %v", err)
	}
}
