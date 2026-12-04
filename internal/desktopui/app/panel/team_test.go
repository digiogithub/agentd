package panel_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/app/panel"
	"github.com/digiogithub/agentd/internal/proto"
)

func openTeam(t *testing.T) *apptest.Env {
	t.Helper()
	e := newPanel(t)
	e.A.Prefs = app.NewPrefs(filepath.Join(t.TempDir(), "settings.json"))
	if !e.Eventually(2*time.Second, func() bool { return e.A.Live.TeamsLoaded && len(e.A.Live.Teams) > 0 }) {
		t.Fatal("teams never loaded")
	}
	e.Settle()
	e.Click("Equipo")
	if !e.Eventually(2*time.Second, func() bool {
		return e.A.Live.TeamBoardsWatched() && len(e.A.Live.Teams) > 0 && e.A.Live.Teams[0].Board != nil
	}) {
		t.Fatalf("board never loaded; texts %q", e.UI.Texts())
	}
	e.Settle()
	return e
}

func TestEquipoTabOnlyWithLinkedTeam(t *testing.T) {
	e := newPanel(t)
	e.Eventually(2*time.Second, func() bool { return len(e.A.Live.Teams) > 0 })
	e.Settle()
	e.Has("Por agente", "Tablero", "Equipo")
	// No team linked anywhere: no third view, and a saved "team" falls back.
	e.A.Live.Teams = nil
	e.A.Live.TeamsLoaded = true
	e.Settle()
	if e.UI.HasText("Equipo") {
		t.Errorf("Equipo shown without teams; texts %q", e.UI.Texts())
	}
	if err := e.A.Prefs.Update(func(s *app.Settings) { s.PanelView = app.PanelTeam }); err != nil {
		t.Fatal(err)
	}
	e.Settle()
	e.Has("NECESITA TU ATENCIÓN")
}

func TestEquipoByPerson(t *testing.T) {
	e := openTeam(t)
	if got := e.A.Prefs.Get().PanelView; got != app.PanelTeam {
		t.Fatalf("saved view %q", got)
	}
	e.Has("Por persona", "Por canal", "Cuellos de botella", "Recursos",
		"jose", "tú", "pando@agentd", "Ana", "claude@db", "codex@infra",
		// current task: first in progress, else blocked, else next pending
		"Migración de pedidos", "Rotar certificados del balanceador", "Bloqueada", "En curso",
		"1 / 3")
	// pando@agentd reports a list: its own in-progress task is the current one.
	e.Has("Op board: resumen agregado por sesión")
	// Only the sessions joined to the team are published: claude@webapp is not.
	if e.UI.HasText("claude@webapp") {
		t.Errorf("a session that did not join is shown")
	}
}

func TestEquipoByChannel(t *testing.T) {
	e := openTeam(t)
	e.Click("Vista de equipo: Por canal")
	e.Has("#general", "#backend", "#infra", "2 sesiones", "1 sesión", "claude@db", "codex@infra", "pando@agentd")
}

func TestEquipoTablero(t *testing.T) {
	e := openTeam(t)
	e.Click("Vista de equipo: Tablero")
	e.Has("Pendiente", "En curso", "Bloqueada", "Hecha hoy", "Limpiar datos de prueba", "Falta acceso al DNS", "Ana · codex@infra")
}

func TestEquipoBottlenecksAndResources(t *testing.T) {
	e := openTeam(t)
	e.Click("Vista de equipo: Cuellos de botella")
	e.Has("ana/claude@db", "jose/pando@agentd", "abierta", "Abierta desde hace 9 min")
	e.Click("Vista de equipo: Recursos")
	e.Has("Sin recursos en uso")
	// Leases and no asks.
	if err := e.F.SeedTeamBoard("estudio", "acme", []string{"general"}, nil, nil, []proto.TeamBoardLease{{
		Resource: "db-staging", Holder: &proto.TeamBoardHolder{User: "ana", Session: "claude@db"},
		Queue: []proto.TeamBoardHolder{{User: "jose", Session: "pando@agentd"}}}}); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("db-staging") }) {
		t.Fatalf("lease not shown; texts %q", e.UI.Texts())
	}
	e.Has("En uso: ana/claude@db", "1 en espera")
	e.Click("Vista de equipo: Cuellos de botella")
	e.Has("Sin consultas abiertas")
}

func TestEquipoReleasesBoardsWhenLeft(t *testing.T) {
	e := openTeam(t)
	if n := e.F.TeamBoardWatchers(); n != 1 {
		t.Fatalf("board watchers %d, want 1", n)
	}
	e.Click("Por agente")
	if !e.Eventually(5*time.Second, func() bool { e.UI.Frame(); return e.F.TeamBoardWatchers() == 0 }) {
		t.Errorf("board watcher still active after leaving the Equipo view")
	}
}

func TestEquipoBadgeCountsOnlyMyBlockedTasks(t *testing.T) {
	e := openTeam(t)
	before := panel.AttentionCount(e.A)
	// Ana's blocked task (codex@infra) never counts; mine already counted by the host board.
	if before != 6 { // 4 + beto's request for the group jose owns + beto's access request to acme
		t.Errorf("badge %d, want 6 (others' blocked tasks excluded)", before)
	}
	// A blocked task of mine that the host board does not list counts.
	e.A.Live.Teams[0].Board.Members[0].Sessions[0].Tasks = append(e.A.Live.Teams[0].Board.Members[0].Sessions[0].Tasks,
		proto.Task{ID: "tx", Title: "Solo en el equipo", Status: proto.TaskBlocked})
	if n := panel.AttentionCount(e.A); n != before+1 {
		t.Errorf("badge %d, want %d", n, before+1)
	}
}

func TestEquipoDeepLink(t *testing.T) {
	e := apptest.New(t, "/panel?view=equipo", 1500, 1000)
	e.Eventually(2*time.Second, func() bool { return len(e.A.Live.Teams) > 0 })
	e.Settle()
	e.Settle()
	e.Has("Por persona", "Ana")
}
