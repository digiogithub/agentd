package core_test

import (
	"context"
	"strings"
	"testing"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestTeamOpsReachTheDaemon(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	b := newBackend(t, sshOpts(dir, fd.sock))
	ctx := context.Background()
	h := backend.LocalHostID

	sts, err := b.TeamStatus(ctx, h)
	if err != nil || len(sts) != 1 || sts[0].Team != "acme" || sts[0].RosterVersion != 3 {
		t.Fatalf("status %+v err %v", sts, err)
	}
	if m, err := b.TeamMembers(ctx, h, "acme"); err != nil || m.Version != 3 || m.Body != "Ym9keQ" {
		t.Fatalf("members %+v err %v", m, err)
	}
	if p, err := b.TeamPending(ctx, h, "acme"); err != nil || len(p.Members) != 1 || p.Members[0].User != "beto" {
		t.Fatalf("pending %+v err %v", p, err)
	}
	if i, err := b.TeamInvite(ctx, h, "acme", "member", "10m"); err != nil || !strings.HasPrefix(i.Link, "agentd://team") {
		t.Fatalf("invite %+v err %v", i, err)
	}
	st := proto.TeamRosterStatement{Team: "acme", Version: 4, Prev: "p", Body: "b", IssuedAt: "t", KID: "k", Sig: "s"}
	if v, err := b.TeamRosterPropose(ctx, h, "acme", st, "Ym9keQ"); err != nil || v != 4 {
		t.Fatalf("propose %d err %v", v, err)
	}
	if r, err := b.TeamDeviceAdd(ctx, h, "acme", "pub", "Portátil", false, "software"); err != nil || r.KID != "kabc" {
		t.Fatalf("device add %+v err %v", r, err)
	}
	if r, err := b.TeamPause(ctx, h, "acme"); err != nil || r.State != "paused" {
		t.Fatalf("pause %+v err %v", r, err)
	}
	if _, err := b.TeamResume(ctx, h, "acme"); err != nil {
		t.Fatal(err)
	}
	if r, err := b.TeamJoinLink(ctx, h, "agentd://team?v=1", "jose", "Jose"); err != nil || r.State != "pending" {
		t.Fatalf("join %+v err %v", r, err)
	}
	if _, err := b.TeamStatus(ctx, "no-such-host"); err == nil {
		t.Error("expected an error for an unknown host")
	}

	fd.mu.Lock()
	ops := append([]string(nil), fd.teamOps...)
	fd.mu.Unlock()
	if len(ops) != 9 {
		t.Fatalf("daemon saw %d team ops: %q", len(ops), ops)
	}
	for _, want := range []string{
		proto.OpTeamInvite + ` {"team":"acme","role":"member","ttl":"10m"}`,
		proto.OpTeamDeviceAdd + ` {"team":"acme","pub":"pub","name":"Portátil","hw":false,"level":"software"}`,
		proto.OpTeamJoinLink + ` {"link":"agentd://team?v=1","user":"jose","display":"Jose"}`,
	} {
		found := false
		for _, o := range ops {
			found = found || o == want
		}
		if !found {
			t.Errorf("op %q not sent; got %q", want, ops)
		}
	}
}
