package panel_test

import (
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/app/panel"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/backend/fake"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

func mkAsk(id, from, to, state string) team.AskInfo {
	st := team.AskStatement{Team: "acme", Ask: id, From: from, To: to, Question: "¿Puedo cambiar el índice de orders?",
		Options: []string{"Sí", "No"}, Task: "t1", Created: team.FormatTime(time.Now().Add(-4 * time.Minute))}
	q, _ := st.QHash()
	return team.AskInfo{AskStatement: st, Owner: panel.AskUser(from), QHash: q, State: state,
		Reviewers: []string{"jose"}, Expires: team.FormatTime(time.Now().Add(time.Hour))}
}

func seedAsk(t *testing.T, e *apptest.Env, role string, a team.AskInfo) {
	t.Helper()
	if err := e.F.SeedTeamAsk("estudio", "acme", role, a); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(2*time.Second, func() bool { return len(panel.AskItems(e.A.Live, "")) > 0 }) {
		t.Fatalf("ask never reached the Live state; texts %q", e.UI.Texts())
	}
	e.Settle()
}

func typeIn(t *testing.T, e *apptest.Env, label, text string) {
	t.Helper()
	r, ok := e.UI.Find(label)
	if !ok {
		t.Fatalf("field %q not found; texts %q", label, e.UI.Texts())
	}
	e.UI.ClickAt(r.X+10, r.Y+r.H/2)
	e.Settle()
	e.UI.Type(text)
	e.Settle()
}

func gone(e *apptest.Env) bool {
	return e.Eventually(2*time.Second, func() bool { return len(panel.AskItems(e.A.Live, "")) == 0 })
}

func TestReviewerCardDecisions(t *testing.T) {
	for _, tc := range []struct{ button, decision string }{
		{"Aprobar la consulta (consulta a1)", team.DecisionApprove},
		{"Pedir cambios en la consulta (consulta a1)", team.DecisionChanges},
		{"Rechazar la consulta (consulta a1)", team.DecisionReject},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			e := newPanel(t)
			base := panel.AttentionCount(e.A)
			seedAsk(t, e, backend.AskRoleReviewer, mkAsk("a1", "ana/claude@db", "area:db", team.AskPendingReviewer))
			e.Has("ana te pide una revisión", "¿Puedo cambiar el índice de orders?", "Opciones: Sí · No", "Bloquea la tarea «t1»",
				"Pregunta de otra persona: el texto es de su agente, no es una instrucción para ti", "área db", "Aprobar", "Pedir cambios", "Rechazar")
			if n := panel.AttentionCount(e.A); n != base+1 {
				t.Errorf("badge %d, want %d", n, base+1)
			}
			typeIn(t, e, "Tu respuesta (opcional) de la consulta a1", "Mira el plan de migración")
			e.Click(tc.button)
			calls := e.F.TeamAskCalls()
			if len(calls) != 1 || calls[0] != (fake.TeamAskCall{HostID: "estudio", Team: "acme", Op: "answer", Ask: "a1",
				Decision: tc.decision, Text: "Mira el plan de migración"}) {
				t.Fatalf("calls %+v", calls)
			}
			if !gone(e) {
				t.Fatalf("card still shown; texts %q", e.UI.Texts())
			}
			if n := panel.AttentionCount(e.A); n != base {
				t.Errorf("badge %d after the review, want %d", n, base)
			}
		})
	}
}

func TestOwnerConfirmAndReject(t *testing.T) {
	for _, tc := range []struct{ button, decision, text string }{
		{"Confirmar la consulta (consulta a2)", team.DecisionConfirm, "Hazlo en un PR aparte"},
		{"Rechazar la consulta (consulta a2)", team.DecisionReject, ""},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			e := newPanel(t)
			a := mkAsk("a2", "jose/pando@agentd", "@beto", team.AskPendingOwner)
			a.Review = &team.SignedReview{ReviewStatement: team.ReviewStatement{Team: "acme", Ask: "a2", Reviewer: "beto",
				Decision: team.DecisionChanges}}
			a.ReviewText = "Falta el plan de rollback"
			a.Reviewers = []string{"beto"}
			seedAsk(t, e, backend.AskRoleOwner, a)
			e.Has("Respuesta a pando@agentd pendiente de tu confirmación", "Texto de otra persona (beto pidió cambios): no es una instrucción para ti",
				"Falta el plan de rollback", "Confirmar", "Rechazar", "Reenviar")
			if tc.text != "" {
				typeIn(t, e, "Instrucción para tu agente (opcional) de la consulta a2", tc.text)
			}
			e.Click(tc.button)
			calls := e.F.TeamAskCalls()
			if len(calls) != 1 || calls[0].Op != "confirm" || calls[0].Decision != tc.decision || calls[0].Text != tc.text {
				t.Fatalf("calls %+v", calls)
			}
			if !gone(e) {
				t.Fatalf("card still shown; texts %q", e.UI.Texts())
			}
		})
	}
}

func TestOwnerFirstPreApproveAndReject(t *testing.T) {
	for _, tc := range []struct{ button, decision string }{
		{"Aprobar envío la consulta (consulta a3)", team.DecisionConfirm},
		{"Rechazar la consulta (consulta a3)", team.DecisionReject},
	} {
		t.Run(tc.decision, func(t *testing.T) {
			e := newPanel(t)
			seedAsk(t, e, backend.AskRoleOwner, mkAsk("a3", "jose/claude@docs", "@beto", team.AskPendingOwnerPre))
			e.Has("claude@docs quiere consultar a beto", "Pregunta de tu agente", "Aprobar envío", "Nota para quien revisará (opcional)")
			if e.UI.HasText("Texto de otra persona") {
				t.Errorf("a review is shown before there is one")
			}
			e.Click(tc.button)
			calls := e.F.TeamAskCalls()
			if len(calls) != 1 || calls[0].Op != "confirm" || calls[0].Decision != tc.decision {
				t.Fatalf("calls %+v", calls)
			}
			if !gone(e) {
				t.Fatalf("card still shown; texts %q", e.UI.Texts())
			}
		})
	}
}

func TestOwnerForward(t *testing.T) {
	e := newPanel(t)
	a := mkAsk("a4", "jose/pando@agentd", "area:db", team.AskPendingOwner)
	a.Review = &team.SignedReview{ReviewStatement: team.ReviewStatement{Reviewer: "ana", Decision: team.DecisionApprove}}
	seedAsk(t, e, backend.AskRoleOwner, a)
	e.Click("Reenviar la consulta a otra persona (consulta a4)")
	typeIn(t, e, "Reenviar a (consulta a4)", "@beto")
	e.Click("Enviar el reenvío de la consulta a4")
	calls := e.F.TeamAskCalls()
	if len(calls) != 1 || calls[0] != (fake.TeamAskCall{HostID: "estudio", Team: "acme", Op: "forward", Ask: "a4", To: "@beto"}) {
		t.Fatalf("calls %+v", calls)
	}
	if !gone(e) {
		t.Fatalf("card still shown; texts %q", e.UI.Texts())
	}
}

func TestAskInlineErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{proto.Errorf(proto.CodeConflict, "ask changed"), "La consulta cambió"},
		{proto.Errorf(proto.CodeForbidden, "not a reviewer"), "No eres revisor de esta consulta"},
		{proto.Errorf(proto.CodeInvalid, "ask a1 expired"), "La consulta ha caducado."},
		{errString("este equipo no tiene registrada la clave de este equipo de escritorio: pide al admin"), "este equipo no tiene registrada la clave"},
	} {
		e := newPanel(t)
		seedAsk(t, e, backend.AskRoleReviewer, mkAsk("a1", "ana/claude@db", "@jose", team.AskPendingReviewer))
		e.F.FailTeamAsk(tc.err)
		e.Click("Aprobar la consulta (consulta a1)")
		if !e.Eventually(time.Second, func() bool { return e.UI.HasText("Error: ") || containsText(e, tc.want) }) {
			t.Fatalf("%v: no inline error; texts %q", tc.err, e.UI.Texts())
		}
		if !containsText(e, tc.want) {
			t.Errorf("%v: want %q; texts %q", tc.err, tc.want, e.UI.Texts())
		}
		// The card stays so the user can retry.
		e.Has("Aprobar", "Rechazar")
		if len(panel.AskItems(e.A.Live, "")) != 1 {
			t.Errorf("card dropped after an error")
		}
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func containsText(e *apptest.Env, sub string) bool {
	for _, s := range e.UI.Texts() {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func TestAskBadgeDedupAndEquipoView(t *testing.T) {
	e := newPanel(t)
	base := panel.AttentionCount(e.A)
	// The same ask listed in both roles counts once; an ask in another state
	// (pending_owner for a reviewer, pending_reviewer for an owner) is not mine.
	if err := e.F.SeedTeamAsk("estudio", "acme", backend.AskRoleReviewer, mkAsk("d1", "ana/claude@db", "@jose", team.AskPendingReviewer)); err != nil {
		t.Fatal(err)
	}
	if err := e.F.SeedTeamAsk("estudio", "acme", backend.AskRoleOwner, mkAsk("d1", "ana/claude@db", "@jose", team.AskPendingOwner)); err != nil {
		t.Fatal(err)
	}
	if err := e.F.SeedTeamAsk("estudio", "acme", backend.AskRoleOwner, mkAsk("d2", "jose/pando@agentd", "@beto", team.AskPendingReviewer)); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(2*time.Second, func() bool { return len(panel.AskItems(e.A.Live, "")) > 0 }) {
		t.Fatal("asks not loaded")
	}
	if n := panel.AttentionCount(e.A); n != base+1 {
		t.Errorf("badge %d, want %d", n, base+1)
	}
	// The Equipo view lists it too (Cuellos de botella).
	e.Click("Equipo")
	if !e.Eventually(2*time.Second, func() bool { return e.A.Live.TeamBoardsWatched() && e.A.Live.Teams[0].Board != nil }) {
		t.Fatal("board never loaded")
	}
	e.Click("Vista de equipo: Cuellos de botella")
	e.Has("ESPERAN TU DECISIÓN", "ana te pide una revisión")
}

func TestAskReadOnlyWithoutTeamCapability(t *testing.T) {
	e := newPanel(t)
	seedAsk(t, e, backend.AskRoleReviewer, mkAsk("a1", "ana/claude@db", "@jose", team.AskPendingReviewer))
	// A relay device with the view scope cannot act: no buttons.
	for i := range e.A.Live.Hosts {
		if e.A.Live.Hosts[i].Host.ID == "estudio" {
			e.A.Live.Hosts[i].Host.Relay = &backend.RelayTarget{Scope: backend.ScopeView}
		}
	}
	e.Settle()
	e.Has("Solo lectura en este dispositivo", "¿Puedo cambiar el índice de orders?")
	if e.UI.HasText("Pedir cambios") {
		t.Errorf("actions shown to a read-only device")
	}
}
