package agents_test

import (
	"testing"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
)

func TestAccountChipOnCards(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	stateMode(e)
	// claude@webapp and claude@docs run under "trabajo" (label Trabajo),
	// pando@agentd under "personal" (no label: the id is shown).
	e.Has("Trabajo", "personal")
	if r, ok := e.UI.Find("Trabajo"); !ok || r.Y < y(t, e, "claude@webapp") {
		t.Errorf("account chip not on a card")
	}
}

func TestAccountGroupMode(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	e.Click("Perfil")
	if g := e.A.Prefs.Get().AgentsGroup; g != app.GroupAccount {
		t.Fatalf("group %q after Perfil", g)
	}
	e.Has("personal", "Trabajo", app.NoAccount, "estudio · 2 sesiones", "pando@agentd", "codex@api")
	if !(y(t, e, "personal") < y(t, e, "Trabajo") && y(t, e, "Trabajo") < y(t, e, app.NoAccount)) {
		t.Errorf("account groups out of order: %q", e.UI.Texts())
	}
	if e.UI.HasText("NECESITAN RESPUESTA · 2") {
		t.Errorf("state sections shown in account mode")
	}
}

func TestAccountFilterChips(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	e.Has("Todos los perfiles", "Trabajo · 2", "personal · 1", "Todos · 8")
	e.Click("Trabajo · 2")
	e.Has("Todos · 2", "claude@webapp", "claude@docs")
	if e.UI.HasText("pando@agentd") || e.UI.HasText("codex@api: pregunta") {
		t.Errorf("account filter left other sessions: %q", e.UI.Texts())
	}
	e.Click("Todos los perfiles")
	e.Has("Todos · 8", "pando@agentd")
}
