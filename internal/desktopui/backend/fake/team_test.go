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

func TestFakeGroups(t *testing.T) {
	f := New()
	f.Delay = 0
	ctx := context.Background()
	res, err := f.TeamGroups(ctx, "estudio", "acme")
	if err != nil || len(res.Groups) != 3 || res.Self.User != "jose" || !res.CanCreate {
		t.Fatalf("groups %+v err %v", res, err)
	}
	// jose owns "backend", which has beto's request.
	hts := <-f.WatchTeams(ctx, true)
	var acme backend.HostTeam
	for _, ht := range hts {
		if ht.Status.Team == "acme" {
			acme = ht
		}
	}
	if rq := acme.GroupRequests(); len(rq) != 1 || rq[0].Group.Name != "backend" || rq[0].Request.User != "beto" {
		t.Fatalf("requests %+v", rq)
	}
	if r, err := f.TeamGroupApprove(ctx, "estudio", "acme", "backend", "beto", true); err != nil || r.State != proto.TeamGroupStateApproved {
		t.Fatalf("approve %+v %v", r, err)
	}
	if _, err := f.TeamGroupApprove(ctx, "estudio", "acme", "backend", "beto", true); err == nil {
		t.Fatal("approved twice")
	}
	// Open group: member at once; closed: refused; pinned: cannot leave.
	if r, err := f.TeamGroupJoin(ctx, "estudio", "acme", "docs"); err != nil || r.State != proto.TeamGroupStateMember {
		t.Fatalf("join %+v %v", r, err)
	}
	if _, err := f.TeamGroupLeave(ctx, "estudio", "acme", "plataforma"); err == nil {
		t.Fatal("left a pinned group")
	}
	if r, err := f.TeamGroupCreate(ctx, "estudio", "acme", "ops", "Ops", proto.TeamGroupJoinApproval); err != nil || r.State != proto.TeamGroupStateCreated {
		t.Fatalf("create %+v %v", r, err)
	}
	if _, err := f.TeamGroupCreate(ctx, "estudio", "acme", "ops", "", proto.TeamGroupJoinOpen); err == nil {
		t.Fatal("name taken accepted")
	}
	if r, err := f.TeamGroupLeave(ctx, "estudio", "acme", "ops"); err != nil || r.State != proto.TeamGroupStateDissolved {
		t.Fatalf("leave %+v %v", r, err)
	}
}

func TestFakeBoardScopesAndSessionGroup(t *testing.T) {
	f := New()
	f.Delay = 0
	ctx := context.Background()
	names := func(b *proto.TeamBoardResult) (out []string) {
		for _, m := range b.Members {
			for _, s := range m.Sessions {
				out = append(out, s.Name)
			}
		}
		return out
	}
	def, err := f.TeamBoard(ctx, "estudio", "acme", "", "", "")
	if err != nil || len(def.Groups) != 2 {
		t.Fatalf("default %+v %v", def, err)
	}
	// ana's gemini@docs is in a group jose does not belong to.
	if got := names(def); len(got) != 3 {
		t.Fatalf("default sessions %v", got)
	}
	all, err := f.TeamBoard(ctx, "estudio", "acme", proto.TeamBoardScopeTeam, "", "")
	if err != nil || len(names(all)) != 4 {
		t.Fatalf("team scope %v %v", names(all), err)
	}
	one, err := f.TeamBoard(ctx, "estudio", "acme", "", "backend", "")
	if err != nil || len(names(one)) != 2 || one.Group != "backend" {
		t.Fatalf("group board %v %v", names(one), err)
	}
	if _, err := f.TeamBoard(ctx, "estudio", "acme", "", "docs", ""); err == nil {
		t.Fatal("a board of a group the user is not in")
	}
	// Session group: the new group replaces the old one with its channels.
	if _, err := f.TeamJoin(ctx, "estudio", proto.TeamJoinArgs{Name: "pando@agentd", TeamJoinSpec: proto.TeamJoinSpec{
		Team: "acme", Channels: []string{"docs"}, Group: "docs"}}); err == nil {
		t.Fatal("joined a group the user is not in")
	}
	if _, err := f.TeamGroupJoin(ctx, "estudio", "acme", "docs"); err != nil {
		t.Fatal(err)
	}
	r, err := f.TeamJoin(ctx, "estudio", proto.TeamJoinArgs{Name: "pando@agentd", TeamJoinSpec: proto.TeamJoinSpec{
		Team: "acme", Channels: []string{"docs"}, Group: "docs"}})
	if err != nil || r.Group != "docs" || len(r.Channels) != 2 {
		t.Fatalf("join %+v %v", r, err)
	}
	if _, err := f.TeamLeaveGroup(ctx, "estudio", "pando@agentd", "acme", "backend"); err == nil {
		t.Fatal("left a group the session is not in")
	}
	r, err = f.TeamLeaveGroup(ctx, "estudio", "pando@agentd", "acme", "docs")
	if err != nil || r.Group != "" || len(r.Channels) != 1 || r.Channels[0] != "general" {
		t.Fatalf("leave group %+v %v", r, err)
	}
}
