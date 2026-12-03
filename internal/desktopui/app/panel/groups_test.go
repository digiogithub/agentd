package panel_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/panel"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestGroupSelectorFiltersBoard(t *testing.T) {
	e := openTeam(t)
	e.Has("Grupo", "Mis grupos", "Backend", "Plataforma", "Todo el equipo",
		"Tus sesiones, las de tus grupos y las sin grupo de los canales que lees.")
	// Default: ana's gemini@docs (a group jose is not in) is not on the board.
	if e.UI.HasText("gemini@docs") {
		t.Fatal("a session of a foreign group is on the default board")
	}
	// A specific group: only its sessions; saved per team.
	e.Click("Vista del tablero: Backend")
	if !e.Eventually(3*time.Second, func() bool {
		return e.UI.HasText("Solo las sesiones del grupo Backend.") && !e.UI.HasText("codex@infra")
	}) {
		t.Fatalf("group board not shown; texts %q", e.UI.Texts())
	}
	e.Has("claude@db", "pando@agentd")
	calls := e.F.TeamGroupCalls()
	if last := calls[len(calls)-1]; last.Op != "board_view" || last.Group != "backend" {
		t.Fatalf("calls %+v", calls)
	}
	if got := e.A.Prefs.Get().TeamBoardViews["estudio/acme"]; got != app.TeamViewGroup("backend") {
		t.Fatalf("saved view %q", got)
	}
	// Todo el equipo (jose is an admin of the team): every session.
	e.Click("Vista del tablero: Todo el equipo")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("gemini@docs") }) {
		t.Fatalf("team board not shown; texts %q", e.UI.Texts())
	}
	e.Has("Todas las sesiones del equipo (vista de admin).")
	// Back to my groups.
	e.Click("Vista del tablero: Mis grupos")
	if !e.Eventually(3*time.Second, func() bool { return !e.UI.HasText("gemini@docs") }) {
		t.Fatalf("default board not back; texts %q", e.UI.Texts())
	}
	if got := e.A.Prefs.Get().TeamBoardViews["estudio/acme"]; got != "" {
		t.Fatalf("saved view %q", got)
	}
}

func TestGroupSelectorHidesTeamViewForNonAdmin(t *testing.T) {
	e := openTeam(t)
	e.Has("Todo el equipo")
	// A non-admin role: no "Todo el equipo".
	for i := range e.A.Live.Teams {
		e.A.Live.Teams[i].Status.Role = "member"
	}
	e.Settle()
	if e.UI.HasText("Todo el equipo") {
		t.Error("Todo el equipo offered to a non-admin")
	}
}

func TestSavedGroupViewDroppedWhenLeft(t *testing.T) {
	e := openTeam(t)
	_ = e.A.Prefs.Update(func(s *app.Settings) { s.TeamBoardViews = map[string]string{"estudio/acme": app.TeamViewGroup("docs")} })
	e.Settle()
	// jose is not in docs: the selector shows my groups again.
	if e.UI.HasText("Solo las sesiones del grupo Documentación.") {
		t.Fatal("a group the user is not in is shown")
	}
}

func TestGroupRequestCardApproveAndBadge(t *testing.T) {
	e := newPanel(t)
	if !e.Eventually(2*time.Second, func() bool { return e.A.Live.TeamsLoaded && len(panel.GroupRequestItems(e.A.Live, "")) == 1 }) {
		t.Fatalf("request not listed; texts %q", e.UI.Texts())
	}
	base := panel.AttentionCount(e.A)
	e.Has("Solicitud de grupo de beto", "@beto quiere entrar en «Backend»")
	e.Click("Aprobar a beto en Backend")
	if !e.Eventually(3*time.Second, func() bool { return len(panel.GroupRequestItems(e.A.Live, "")) == 0 }) {
		t.Fatalf("request still listed; texts %q", e.UI.Texts())
	}
	calls := e.F.TeamGroupCalls()
	if last := calls[len(calls)-1]; last.Op != "approve" || last.Group != "backend" || last.User != "beto" {
		t.Fatalf("calls %+v", calls)
	}
	if n := panel.AttentionCount(e.A); n != base-1 {
		t.Errorf("badge %d, want %d", n, base-1)
	}
}

func TestGroupRequestDeny(t *testing.T) {
	e := newPanel(t)
	e.Eventually(2*time.Second, func() bool { return len(panel.GroupRequestItems(e.A.Live, "")) == 1 })
	e.Settle()
	e.Click("Denegar a beto en Backend")
	if !e.Eventually(3*time.Second, func() bool { return len(panel.GroupRequestItems(e.A.Live, "")) == 0 }) {
		t.Fatalf("request still listed")
	}
	if last := e.F.TeamGroupCalls(); last[len(last)-1].Op != "deny" {
		t.Fatalf("calls %+v", last)
	}
}

func TestGroupRequestOfAnotherOwnerIsNotMine(t *testing.T) {
	e := newPanel(t)
	e.Eventually(2*time.Second, func() bool { return len(panel.GroupRequestItems(e.A.Live, "")) == 1 })
	// A request in a group ana owns does not wait for jose.
	if err := e.F.SeedTeamGroups("estudio", "acme", []proto.TeamGroup{{Name: "docs", Join: proto.TeamGroupJoinApproval,
		Owners: []string{"ana"}, Members: []string{"ana"}, Pending: []proto.TeamGroupRequest{{User: "beto", Request: "h"}}}}); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(3*time.Second, func() bool { return len(panel.GroupRequestItems(e.A.Live, "")) == 0 }) {
		t.Fatalf("a request of a group jose does not own counts")
	}
}
