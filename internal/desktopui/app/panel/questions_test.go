package panel_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/app/panel"
	"github.com/digiogithub/agentd/internal/desktopui/backend/fake"
	"github.com/egoist/mygo/ui"
)

// fakeHost is a Shell with a Preguntas window and orb that records what the
// policy asks of it.
type fakeHost struct {
	focused, visible, orb bool
	shown                 []string
	hidden, count, orbs   int
}

func (h *fakeHost) Notify(string, string, string, func()) {}
func (h *fakeHost) Focused() bool                         { return h.focused }
func (h *fakeHost) QuestionsVisible() bool                { return h.visible }
func (h *fakeHost) ShowQuestions(corner, onTop bool) {
	h.visible = true
	h.shown = append(h.shown, map[bool]string{true: "corner", false: "centre"}[corner])
}
func (h *fakeHost) HideQuestions()                      { h.visible = false; h.hidden++ }
func (h *fakeHost) SetQuestionsOnTop(bool)              {}
func (h *fakeHost) SetQuestionCount(n int)              { h.count = n }
func (h *fakeHost) ShowOrb()                            { h.orb = true; h.orbs++ }
func (h *fakeHost) HideOrb()                            { h.orb = false }
func (h *fakeHost) OrbVisible() bool                    { return h.orb }
func (h *fakeHost) OrbInput(ui.InputEvent) (bool, bool) { return false, false }
func (h *fakeHost) ShowQuestionsAtOrb(bool) {
	h.visible = true
	h.shown = append(h.shown, "orb")
}

func TestQuestionsListsOnlyDecisions(t *testing.T) {
	e := newPanel(t)
	qs, asks, _ := panel.Questions(e.A.Live)
	// The seed also has two menus and a blocked task: none of them is a question.
	if len(qs) != 1 || len(asks) != 0 || panel.QuestionCount(e.A.Live) != 1 {
		t.Fatalf("questions %d asks %d", len(qs), len(asks))
	}
	if qs[0].Question.ID != fake.QuestionID {
		t.Errorf("question %+v", qs[0].Question)
	}
}

func TestQuestionsViewAnswersAndStacks(t *testing.T) {
	e := newPanel(t)
	e.F.Ask("claude@docs", "¿Publico ya la versión?", "Sí", "No")
	if !e.Eventually(3*time.Second, func() bool { return panel.QuestionCount(e.A.Live) == 2 }) {
		t.Fatalf("second question never arrived: %d", panel.QuestionCount(e.A.Live))
	}
	qv := panel.NewQuestionsView(e.A)
	w := ui.NewTester(qv.Build, 420, 900)
	frames(e, w)
	for _, s := range []string{"Preguntas", "2 decisiones pendientes", "¿Publico ya la versión?",
		"¿Migro el esquema del buzón a v4 en este mismo cambio o lo separo en otro?"} {
		if !w.HasText(s) {
			t.Fatalf("missing %q in %q", s, w.Texts())
		}
	}
	// Blocked tasks and menus do not show.
	if w.HasText("Falta el token de alta del VPS") || w.HasText("Bash · go test ./internal/... -race") {
		t.Error("blocked task or menu in the questions window")
	}
	if err := w.Click("Responder «Sí» a claude@docs"); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(3*time.Second, func() bool { frames(e, w); return panel.QuestionCount(e.A.Live) == 1 }) {
		t.Fatal("answered question still open")
	}
	frames(e, w)
	if w.HasText("¿Publico ya la versión?") || !w.HasText("¿Migro el esquema del buzón a v4 en este mismo cambio o lo separo en otro?") {
		t.Errorf("stack after answering: %q", w.Texts())
	}
}

func TestQuestionsPinToggleClosesWindow(t *testing.T) {
	e := newPanel(t)
	h := &fakeHost{visible: true}
	e.A.SetShell(h)
	qv := panel.NewQuestionsView(e.A)
	w := ui.NewTester(qv.Build, 420, 700)
	frames(e, w)
	if err := w.Click("Desfijar: cierra esta ventana"); err != nil {
		t.Fatal(err)
	}
	if h.visible || e.A.Prefs.Get().QuestionsPinned {
		t.Errorf("visible %v pinned %v", h.visible, e.A.Prefs.Get().QuestionsPinned)
	}
	frames(e, w)
	if err := w.Click("Fijar encima de las demás ventanas"); err != nil {
		t.Fatal(err)
	}
	if !e.A.Prefs.Get().QuestionsPinned {
		t.Error("pin not saved")
	}
}

func TestOrbPolicy(t *testing.T) {
	e := newPanel(t)
	h := &fakeHost{focused: true}
	e.A.SetShell(h)
	qw := panel.StartQuestionsWindow(e.A)
	waitCount := func(n int) {
		t.Helper()
		if !e.Eventually(3*time.Second, func() bool { e.Settle(); return panel.QuestionCount(e.A.Live) == n }) {
			t.Fatalf("question count %d, want %d", panel.QuestionCount(e.A.Live), n)
		}
	}
	// A new question while the app is focused: no orb.
	e.F.Ask("claude@docs", "¿Primera?", "Sí")
	waitCount(2)
	if h.orb || len(h.shown) != 0 {
		t.Fatalf("orb or window while focused: orb %v shown %v", h.orb, h.shown)
	}
	// In the background: the orb shows, the window does not open by itself.
	h.focused = false
	e.F.Ask("claude@docs", "¿Segunda?", "Sí")
	waitCount(3)
	if !h.orb || len(h.shown) != 0 || h.count != 3 {
		t.Fatalf("orb %v shown %v count %d", h.orb, h.shown, h.count)
	}
	// Dismissed: gone until the next new question.
	qw.Dismiss()
	if h.orb {
		t.Fatal("orb not dismissed")
	}
	e.F.Ask("claude@docs", "¿Tercera?")
	waitCount(4)
	if !h.orb {
		t.Error("a new question must bring the orb back")
	}
	// Closing the window leaves the orb while questions remain.
	h.visible = false
	e.A.Update(func() {})
	e.Settle()
	if !h.orb {
		t.Error("orb gone after closing the window")
	}
	// Unpinned: no orb at all.
	_ = e.A.Prefs.Update(func(s *app.Settings) { s.QuestionsPinned = false })
	e.F.Ask("claude@docs", "¿Cuarta?")
	waitCount(5)
	if h.orb {
		t.Error("orb shown while unpinned")
	}
}

func TestOrbClickOpensWindowAndAnsweringAllHidesBoth(t *testing.T) {
	e := newPanel(t)
	h := &fakeHost{focused: true, orb: true}
	e.A.SetShell(h)
	qw := panel.StartQuestionsWindow(e.A)
	e.F.Ask("claude@docs", "¿Una más?", "Sí")
	if !e.Eventually(3*time.Second, func() bool { e.Settle(); return panel.QuestionCount(e.A.Live) == 2 }) {
		t.Fatal("question never arrived")
	}
	orb := ui.NewTester(qw.BuildOrb, 64, 64)
	orb.Frame()
	if !orb.HasText("2") {
		t.Errorf("badge missing: %q", orb.Texts())
	}
	if err := orb.Click("2 preguntas pendientes"); err != nil {
		t.Fatal(err)
	}
	if len(h.shown) != 1 || h.shown[0] != "orb" || !h.visible {
		t.Fatalf("click did not open the window at the orb: %v", h.shown)
	}
	// Answer everything: orb and window go away.
	qs, _, _ := panel.Questions(e.A.Live)
	for _, it := range qs {
		if _, err := e.A.Backend.Reply(e.A.Ctx, it.Agent.Session.HostID, it.Question.ID, "ok", false); err != nil {
			t.Fatal(err)
		}
	}
	if !e.Eventually(3*time.Second, func() bool { e.Settle(); return panel.QuestionCount(e.A.Live) == 0 }) {
		t.Fatal("questions still open")
	}
	if h.orb || h.visible {
		t.Errorf("orb %v window %v after answering all", h.orb, h.visible)
	}
}

// frames settles the app and redraws the questions window tester.
func frames(e *apptest.Env, w *ui.Tester) {
	e.Settle()
	w.Frame()
	w.Frame()
}
