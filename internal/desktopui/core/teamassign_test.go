package core_test

import (
	"context"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestTeamAssignAndProjectOpsReachTheDaemon(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	b := newBackend(t, sshOpts(dir, fd.sock))
	ctx := context.Background()
	h := backend.LocalHostID

	r, err := b.TeamMessageAssign(ctx, h, 5, "a@p", []string{"general"})
	if err != nil || r.Session != "a@p" || !r.Joined {
		t.Fatalf("assign %+v err %v", r, err)
	}
	if err := b.TeamMessageDismiss(ctx, h, 5); err != nil {
		t.Fatal(err)
	}
	ps, err := b.TeamProjects(ctx, h, "acme")
	if err != nil || len(ps) != 1 || ps[0].Dir != "/home/j/app" {
		t.Fatalf("projects %+v err %v", ps, err)
	}
	if p, err := b.TeamProjectSet(ctx, h, "/home/j/app", false); err != nil || p.Remember {
		t.Fatalf("set %+v err %v", p, err)
	}
	if err := b.TeamProjectForget(ctx, h, "/home/j/app"); err != nil {
		t.Fatal(err)
	}
	if a, err := b.TeamAgents(ctx, h, "acme"); err != nil || len(a.Agents) != 1 {
		t.Fatalf("agents %+v err %v", a, err)
	}
	fd.mu.Lock()
	ops := append([]string(nil), fd.teamOps...)
	fd.mu.Unlock()
	want := []string{
		`team_message_assign {"id":5,"name":"a@p","channels":["general"]}`,
		`team_message_dismiss {"id":5}`,
		`team_projects {"team":"acme"}`,
		`team_project_set {"dir":"/home/j/app","remember":false}`,
		`team_project_forget {"dir":"/home/j/app"}`,
		`team_agents {"team":"acme"}`,
	}
	if len(ops) != len(want) {
		t.Fatalf("ops %q", ops)
	}
	for i := range want {
		if ops[i] != want[i] {
			t.Errorf("op %d = %q, want %q", i, ops[i], want[i])
		}
	}
}

func TestWatchBoardCarriesTeamMessages(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	fd.setBoard(proto.BoardResult{Digest: "d1", Sessions: []proto.BoardSession{}, TeamMessages: []proto.BoardTeamMessage{
		{ID: 5, Team: "acme", From: "team:acme/ana/claude@db", FromUser: "ana", FromSession: "claude@db", Body: "hola"}}})
	opts := sshOpts(dir, fd.sock)
	opts.BoardDebounce = 20 * time.Millisecond
	b := newBackend(t, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waitBoards(t, b.WatchBoard(ctx), "team messages", func(bs []backend.HostBoard) bool {
		hb, ok := localBoard(bs)
		return ok && len(hb.Board.TeamMessages) == 1 && hb.Board.TeamMessages[0].FromUser == "ana"
	})
}
