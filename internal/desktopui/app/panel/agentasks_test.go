package panel_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/team"
)

func sessionOf(t *testing.T, e *apptest.Env, name string) backend.Session {
	t.Helper()
	for _, s := range e.A.Live.Sessions {
		if s.HostID == "estudio" && s.Name == name {
			return s
		}
	}
	t.Fatalf("no session %s", name)
	return backend.Session{}
}

func TestChatQuestionsButtonAndScreen(t *testing.T) {
	e := newPanel(t)
	s := sessionOf(t, e, "pando@agentd")
	if n := e.A.Live.AgentQuestionCount("estudio", "pando@agentd"); n != 1 {
		t.Fatalf("count %d, want 1", n)
	}
	e.A.Navigate(app.SessionPath(s))
	e.Settle()
	e.Click("1 pregunta pendiente")
	if p := e.A.Router.Path(); p != app.AgentQuestionsPath("estudio", "pando@agentd") {
		t.Fatalf("path %q", p)
	}
	e.Has("Preguntas de pando@agentd", "Abrir chat",
		"¿Migro el esquema del buzón a v4 en este mismo cambio o lo separo en otro?")
	if e.UI.HasText("Necesita tu atención") {
		t.Errorf("the screen must list only this agent's questions")
	}
	// Answered here; the screen stays, empty.
	e.Click("Responder «En este cambio» a pando@agentd")
	if reps := e.F.Replies(); len(reps) != 1 || reps[0].Body != "En este cambio" {
		t.Fatalf("replies %+v", reps)
	}
	if !e.Eventually(2*time.Second, func() bool { e.Settle(); return e.UI.HasText("Sin preguntas pendientes") }) {
		t.Fatalf("no empty state; texts %q", e.UI.Texts())
	}
	e.Click("Volver al chat")
	if p := e.A.Router.Path(); p != app.SessionPath(s) {
		t.Errorf("path after back %q", p)
	}
	if e.UI.HasText("1 pregunta pendiente") {
		t.Errorf("button still shown with no question")
	}
}

func TestChatQuestionsCountsOwnerAsks(t *testing.T) {
	e := newPanel(t)
	// An ask raised by pando@agentd waiting for my confirmation counts; a
	// reviewer ask from another person's agent does not.
	seedAsk(t, e, backend.AskRoleOwner, mkAsk("o1", "jose/pando@agentd", "@beto", team.AskPendingOwner))
	if err := e.F.SeedTeamAsk("estudio", "acme", backend.AskRoleReviewer, mkAsk("r1", "ana/pando@agentd", "@jose", team.AskPendingReviewer)); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(2*time.Second, func() bool { return len(e.A.Live.Teams) > 0 && len(e.A.Live.Teams[0].Asks) >= 2 }) {
		t.Fatal("asks not loaded")
	}
	if n := e.A.Live.AgentQuestionCount("estudio", "pando@agentd"); n != 2 {
		t.Fatalf("count %d, want 2", n)
	}
	e.A.Navigate(app.AgentQuestionsPath("estudio", "pando@agentd"))
	e.Settle()
	e.Has("Preguntas de pando@agentd", "¿Puedo cambiar el índice de orders?", "Confirmar")
}

func TestChatQuestionsHiddenWithout(t *testing.T) {
	e := newPanel(t)
	s := sessionOf(t, e, "codex@webapp")
	e.A.Navigate(app.SessionPath(s))
	e.Settle()
	for _, txt := range e.UI.Texts() {
		if txt == "1 pregunta pendiente" {
			t.Fatal("button shown for an agent without questions")
		}
	}
	e.A.Navigate(app.AgentQuestionsPath("estudio", "codex@webapp"))
	e.Settle()
	e.Has("Sin preguntas pendientes", "Volver al chat")
	e.A.Navigate(app.AgentQuestionsPath("estudio", "no@existe"))
	e.Settle()
	e.Has("Esta sesión ya no está")
}
