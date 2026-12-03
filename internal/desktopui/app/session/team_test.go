package session_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/backend/fake"
	"github.com/digiogithub/agentd/internal/proto"
)

func openTeamSheet(t *testing.T, path string) *apptest.Env {
	t.Helper()
	e := apptest.New(t, path, 1400, 1400)
	if !e.Eventually(2*time.Second, func() bool { return len(e.A.Live.Teams) > 0 }) {
		t.Fatal("teams never loaded")
	}
	e.Settle()
	e.Click("Equipo de la sesión")
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("Equipo acme") }) {
		t.Fatalf("sheet not shown; texts %q", e.UI.Texts())
	}
	return e
}

func lastJoin(t *testing.T, e *apptest.Env) fake.TeamJoinCall {
	t.Helper()
	calls := e.F.TeamJoinCalls()
	if len(calls) == 0 {
		t.Fatal("no team join/leave call")
	}
	return calls[len(calls)-1]
}

func TestTeamSheetJoinChangeCapsAndLeave(t *testing.T) {
	e := openTeamSheet(t, "/agents/s/estudio/agentd/claude@docs")
	// #backend is a group channel: it is offered once its group is picked.
	e.Has("Esta sesión no está en ningún canal.", "#general", "#infra", "Sin grupo",
		"Publicar (post)", "Consultas (ask)", "Tablero (board)", "Menciones", "Resumen", "Todo", "Automático", "Revisar", "Unirse")
	// Join #infra with the defaults (post + board, menciones, automático) plus ask.
	e.Click("#infra")
	e.Click("Consultas (ask)")
	e.Click("Resumen")
	e.Click("Revisar")
	e.Click("Guardar la pertenencia al equipo")
	j := lastJoin(t, e)
	if j.Join == nil || j.HostID != "estudio" || j.Join.Name != "claude@docs" || j.Join.Team != "acme" ||
		len(j.Join.Channels) != 1 || j.Join.Channels[0] != "infra" ||
		len(j.Join.Caps) != 3 || j.Join.Caps[0] != "post" || j.Join.Caps[1] != "ask" || j.Join.Caps[2] != "board" ||
		j.Join.Delivery != "digest" || j.Join.Outbound != "review" {
		t.Fatalf("join %+v", j.Join)
	}
	if !e.Eventually(2*time.Second, func() bool {
		s, ok := e.A.Live.Session("estudio/agentd/claude@docs")
		return ok && s.Info != nil && s.Info.Team != nil && len(s.Info.Team.Channels) == 1
	}) {
		t.Fatal("SessionInfo.team not updated")
	}
	if e.UI.HasText("Equipo acme") {
		t.Error("sheet still open after saving")
	}

	// Reopen: the current join is shown; change caps and add #general, drop #infra.
	e.Click("Equipo de la sesión")
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("Unida a #infra") }) {
		t.Fatalf("current join not shown; texts %q", e.UI.Texts())
	}
	e.Click("#general")
	e.Click("#infra")
	e.Click("Mensajes directos (direct)")
	e.Click("Guardar la pertenencia al equipo")
	calls := e.F.TeamJoinCalls()
	if len(calls) < 3 {
		t.Fatalf("calls %+v", calls)
	}
	join, leave := calls[len(calls)-2], calls[len(calls)-1]
	if join.Join == nil || len(join.Join.Channels) != 1 || join.Join.Channels[0] != "general" || len(join.Join.Caps) != 4 ||
		leave.Leave == nil || len(leave.Leave.Channels) != 1 || leave.Leave.Channels[0] != "infra" {
		t.Fatalf("join %+v leave %+v", join.Join, leave.Leave)
	}

	// Leave the team entirely.
	e.Click("Equipo de la sesión")
	e.Eventually(2*time.Second, func() bool { return e.UI.HasText("Unida a #general") })
	e.Click("Salir de todos los canales")
	l := lastJoin(t, e)
	if l.Leave == nil || l.Leave.Name != "claude@docs" || len(l.Leave.Channels) != 0 {
		t.Fatalf("leave %+v", l.Leave)
	}
	if !e.Eventually(2*time.Second, func() bool {
		s, ok := e.A.Live.Session("estudio/agentd/claude@docs")
		return ok && s.Info != nil && s.Info.Team == nil
	}) {
		t.Fatal("SessionInfo.team not cleared")
	}
}

func TestTeamSheetShowsCurrentJoin(t *testing.T) {
	e := openTeamSheet(t, "/agents/s/estudio/agentd/pando@agentd")
	e.Has("Unida a #general #backend", "Guardar", "Salir de todos los canales")
}

func TestTeamSheetShowsDaemonErrorInline(t *testing.T) {
	e := openTeamSheet(t, "/agents/s/estudio/agentd/claude@docs")
	e.Click("Guardar la pertenencia al equipo") // nothing chosen
	e.Has("Elige al menos un canal.")
	// The daemon refuses a channel that left the roster meanwhile.
	e.Click("#infra")
	if err := e.F.SeedTeamBoard("estudio", "acme", []string{"general"}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	e.Click("Guardar la pertenencia al equipo")
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText(`unknown channel "infra"`) }) {
		t.Fatalf("error not shown; texts %q", e.UI.Texts())
	}
	e.Has("Equipo acme") // the sheet stays open
	_ = proto.CodeInvalid
}

func TestTeamButtonHiddenWithoutTeam(t *testing.T) {
	// codex@api lives on vps-hetzner, whose team "labs" has no roster but is
	// linked: the button is offered; a host without a team (nube) has none.
	e := apptest.New(t, "/agents/s/nube/agentd/claude@landing", 1400, 900)
	e.Eventually(2*time.Second, func() bool { return len(e.A.Live.Teams) > 0 })
	e.Settle()
	if e.UI.HasText("Equipo de la sesión") {
		t.Errorf("Equipo button on a host without a team; texts %q", e.UI.Texts())
	}
}

func TestTeamSheetGroupPickJoinAndLeave(t *testing.T) {
	e := openTeamSheet(t, "/agents/s/estudio/agentd/claude@docs")
	// My groups are offered; the group's channels come with the pick.
	e.Has("Grupo", "Sin grupo", "Backend", "Plataforma")
	if e.UI.HasText("#backend") {
		t.Fatal("a group channel is offered before its group is picked")
	}
	e.Click("Grupo de la sesión: Backend")
	e.Has("Canales del grupo: #backend")
	e.Click("#backend")
	e.Click("Guardar la pertenencia al equipo")
	j := lastJoin(t, e)
	if j.Join == nil || j.Join.Group != "backend" || len(j.Join.Channels) != 1 || j.Join.Channels[0] != "backend" {
		t.Fatalf("join %+v", j.Join)
	}
	if !e.Eventually(2*time.Second, func() bool {
		s, ok := e.A.Live.Session("estudio/agentd/claude@docs")
		return ok && s.Info != nil && s.Info.Team != nil && s.Info.Team.Group == "backend"
	}) {
		t.Fatal("SessionInfo.team.group not set")
	}

	// Reopen: it shows the group; sin grupo leaves the group, team-wide channels stay.
	e.Click("Equipo de la sesión")
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("Unida a #backend · grupo Backend") }) {
		t.Fatalf("group not shown; texts %q", e.UI.Texts())
	}
	e.Click("#general")
	e.Click("Grupo de la sesión: Sin grupo")
	e.Click("Guardar la pertenencia al equipo")
	calls := e.F.TeamGroupCalls()
	if last := calls[len(calls)-1]; last.Op != "leave_session" || last.Group != "backend" || last.User != "claude@docs" {
		t.Fatalf("group calls %+v", calls)
	}
	j = lastJoin(t, e)
	if j.Join == nil || j.Join.Group != "" || len(j.Join.Channels) != 1 || j.Join.Channels[0] != "general" {
		t.Fatalf("join %+v", j.Join)
	}
	if !e.Eventually(2*time.Second, func() bool {
		s, ok := e.A.Live.Session("estudio/agentd/claude@docs")
		return ok && s.Info != nil && s.Info.Team != nil && s.Info.Team.Group == "" && len(s.Info.Team.Channels) == 1
	}) {
		t.Fatal("session did not leave its group")
	}
}
