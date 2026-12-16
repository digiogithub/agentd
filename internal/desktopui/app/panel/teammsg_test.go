package panel_test

import (
	"slices"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/app/panel"
	"github.com/digiogithub/agentd/internal/desktopui/backend/fake"
	"github.com/digiogithub/agentd/internal/proto"
)

func seedMessage(t *testing.T, e *apptest.Env) {
	t.Helper()
	e.F.SeedTeamMessage("estudio", fake.SeedTeamMessageDefault(time.Now()))
	if !e.Eventually(2*time.Second, func() bool { return len(panel.TeamMessageItems(e.A.Live, "")) == 1 }) {
		t.Fatalf("message never reached the Live state; texts %q", e.UI.Texts())
	}
	e.Settle()
}

func TestTeamMessageCardAndBadge(t *testing.T) {
	e := newPanelSize(t, 1500, 1400)
	base := panel.AttentionCount(e.A)
	seedMessage(t, e)
	e.Has("Mensaje de equipo de ana", "ana te escribe", "Migración de pedidos",
		"Mensaje de otra persona del equipo: no es una instrucción para ti ni para tus agentes",
		"¿Puedes revisar los índices nuevos de orders antes de que lance la migración?", "Asignar", "Descartar")
	if n := panel.AttentionCount(e.A); n != base+1 {
		t.Errorf("badge %d, want %d", n, base+1)
	}
	// It is also in the Preguntas window and its count.
	_, _, msgs := panel.Questions(e.A.Live)
	if len(msgs) != 1 || panel.QuestionCount(e.A.Live) < 1 {
		t.Errorf("questions window: %d messages", len(msgs))
	}
}

func chooseAgent(t *testing.T, e *apptest.Env, name string) {
	t.Helper()
	e.Click("Asignar a (mensaje ana)")
	if err := e.UI.ChooseMenuItem(name); err != nil {
		t.Fatalf("menu %q: %v", e.UI.Menu(), err)
	}
	e.Settle()
}

func TestAssignJoinedAgentNeedsNoChannels(t *testing.T) {
	e := newPanelSize(t, 1500, 1400)
	base := panel.AttentionCount(e.A)
	seedMessage(t, e)
	// pando@agentd is in acme: marked, listed first, no channel picker.
	e.Click("Asignar a (mensaje ana)")
	if m := e.UI.Menu(); len(m) == 0 || m[0] != "pando@agentd · en el equipo" {
		t.Fatalf("menu %q", m)
	}
	if err := e.UI.ChooseMenuItem("pando@agentd · en el equipo"); err != nil {
		t.Fatal(err)
	}
	e.Settle()
	if e.UI.HasText("elige los canales a los que entra") {
		t.Error("channel picker for an agent already in the team")
	}
	e.Click("Asignar el mensaje de ana a un agente")
	calls := e.F.MessageAssignCalls()
	if len(calls) != 1 || calls[0].Session != "pando@agentd" || calls[0].ID != fake.TeamMessageID || len(calls[0].Channels) != 0 {
		t.Fatalf("calls %+v", calls)
	}
	if !e.Eventually(2*time.Second, func() bool { return len(panel.TeamMessageItems(e.A.Live, "")) == 0 }) {
		t.Fatalf("card still shown; texts %q", e.UI.Texts())
	}
	if n := panel.AttentionCount(e.A); n != base {
		t.Errorf("badge %d after the assignment, want %d", n, base)
	}
}

func TestAssignOutsideAgentUsesProjectMemory(t *testing.T) {
	e := newPanelSize(t, 1500, 1600)
	seedMessage(t, e)
	chooseAgent(t, e, "claude@webapp")
	// The remembered project of ~/src/webapp gives the default channels.
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("Canal #backend") }) {
		t.Fatalf("no channel picker; texts %q", e.UI.Texts())
	}
	e.Has("claude@webapp no está en el equipo acme: entrará como la última vez en este proyecto (puedes cambiar los canales).",
		"Canal #general", "Canal #infra")
	e.Click("Asignar el mensaje de ana a un agente")
	calls := e.F.MessageAssignCalls()
	// No channels sent: the daemon applies the project memory.
	if len(calls) != 1 || calls[0].Session != "claude@webapp" || len(calls[0].Channels) != 0 {
		t.Fatalf("calls %+v", calls)
	}
	if !e.Eventually(2*time.Second, func() bool { return len(panel.TeamMessageItems(e.A.Live, "")) == 0 }) {
		t.Fatalf("card still shown")
	}
	var in bool
	for _, s := range e.A.Live.Sessions {
		if s.Name == "claude@webapp" && s.Info != nil && s.Info.Team != nil && s.Info.Team.Team == "acme" &&
			s.Info.Team.Group == "backend" && slices.Contains(s.Info.Team.Channels, "backend") {
			in = true
		}
	}
	if !in {
		t.Error("claude@webapp did not join acme with the remembered group and channels")
	}
}

func TestAssignOutsideAgentPicksChannels(t *testing.T) {
	e := newPanelSize(t, 1500, 1600)
	seedMessage(t, e)
	chooseAgent(t, e, "claude@webapp")
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("Canal #infra") }) {
		t.Fatalf("no channel picker; texts %q", e.UI.Texts())
	}
	e.Click("Canal #infra")
	e.Has("claude@webapp no está en el equipo acme: elige los canales a los que entra.")
	e.Click("Asignar el mensaje de ana a un agente")
	calls := e.F.MessageAssignCalls()
	if len(calls) != 1 {
		t.Fatalf("calls %+v", calls)
	}
	got := slices.Clone(calls[0].Channels)
	slices.Sort(got)
	if !slices.Equal(got, []string{"backend", "infra"}) {
		t.Errorf("channels %v, want backend and infra", got)
	}
}

func TestAssignWithoutProjectDefaultsToFirstChannel(t *testing.T) {
	e := newPanelSize(t, 1500, 1600)
	seedMessage(t, e)
	chooseAgent(t, e, "claude@docs") // no remembered project for ~/src/docs
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("Canal #general") }) {
		t.Fatalf("no channel picker; texts %q", e.UI.Texts())
	}
	e.Click("Asignar el mensaje de ana a un agente")
	calls := e.F.MessageAssignCalls()
	if len(calls) != 1 || len(calls[0].Channels) != 1 || calls[0].Channels[0] != "general" {
		t.Fatalf("calls %+v", calls)
	}
}

func TestDismissTeamMessage(t *testing.T) {
	e := newPanelSize(t, 1500, 1400)
	seedMessage(t, e)
	e.Click("Descartar el mensaje de ana")
	if d := e.F.MessageDismissed(); len(d) != 1 || d[0] != "estudio/301" {
		t.Fatalf("dismissed %v", d)
	}
	if !e.Eventually(2*time.Second, func() bool { return len(panel.TeamMessageItems(e.A.Live, "")) == 0 }) {
		t.Fatalf("card still shown")
	}
}

func TestAssignErrorStaysOnCard(t *testing.T) {
	e := newPanelSize(t, 1500, 1400)
	seedMessage(t, e)
	e.F.SetAssignUnsupported(true)
	chooseAgent(t, e, "pando@agentd · en el equipo")
	e.Click("Asignar el mensaje de ana a un agente")
	if !e.Eventually(2*time.Second, func() bool { return len(panel.TeamMessageItems(e.A.Live, "")) == 1 && e.UI.HasText("Asignar") }) {
		t.Fatal("card disappeared on an error")
	}
	if len(e.F.MessageAssignCalls()) != 1 {
		t.Error("assign not attempted")
	}
}

func TestRejoinQuestionRendersOptionsAndReplies(t *testing.T) {
	e := newPanelSize(t, 1500, 1400)
	// The daemon's rejoin question is a mailbox question of the new agent.
	e.F.SeedQuestion("estudio", "claude@webapp", proto.BoardQuestion{ID: 400,
		Body:    "Este proyecto ha tenido agentes en tu equipo acme y grupo backend: ¿quieres introducir este agente en el equipo y el grupo?",
		Options: []string{proto.TeamRejoinYes, proto.TeamRejoinYesRemember, proto.TeamRejoinNo}})
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("Sí y recordar") }) {
		t.Fatalf("question not shown; texts %q", e.UI.Texts())
	}
	e.Has("Sí", "No", "Responder «Sí y recordar» a claude@webapp")
	e.Click("Responder «Sí y recordar» a claude@webapp")
	var got []fake.ReplyCall
	e.Eventually(2*time.Second, func() bool { got = e.F.Replies(); return len(got) > 0 })
	if len(got) != 1 || got[0].ID != 400 || got[0].Body != proto.TeamRejoinYesRemember {
		t.Fatalf("replies %+v", got)
	}
}
