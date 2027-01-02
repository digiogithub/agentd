package panel_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/panel"
	"github.com/egoist/mygo/ui"
)

// barHost is a Shell with a top bar (and the orb the bar replaces).
type barHost struct {
	fakeHost
	bar, open, reset bool
	shows, opens     int
	main             int
}

func (h *barHost) ShowTopBar()         { h.bar = true; h.shows++ }
func (h *barHost) HideTopBar()         { h.bar, h.open = false, false }
func (h *barHost) TopBarVisible() bool { return h.bar }
func (h *barHost) TopBarOpen() bool    { return h.open }
func (h *barHost) ResetTopBar()        { h.reset = true }
func (h *barHost) Show()               { h.main++ }
func (h *barHost) SetTopBarOpen(o bool) {
	if o && !h.open {
		h.opens++
	}
	h.open = o
}
func (h *barHost) TopBarInput(ev ui.InputEvent) (bool, bool) { return false, false }

func TestTopBarCounts(t *testing.T) {
	e := newPanel(t)
	n := panel.BarCountsOf(e.A.Live)
	// The seed: questions, waiting menus and team items to answer, one
	// blocked task, one agent working.
	if n.Waiting != 5 || n.Blocked != 1 || n.Working != 1 || n.Total() != 6 {
		t.Fatalf("counts %+v", n)
	}
}

func TestApplyTopBarReplacesOrb(t *testing.T) {
	e := newPanel(t)
	h := &barHost{}
	h.orb = true
	e.A.SetShell(h)
	app.ApplyTopBar(e.A)
	if h.bar {
		t.Fatal("bar shown while off (default)")
	}
	_ = e.A.Prefs.Update(func(s *app.Settings) { s.TopBar = true })
	app.ApplyTopBar(e.A)
	if !h.bar || h.orb {
		t.Fatalf("bar %v orb %v", h.bar, h.orb)
	}
	// The orb policy never shows the orb while the bar is on.
	panel.StartQuestionsWindow(e.A)
	e.F.Ask("claude@docs", "¿Con barra?", "Sí")
	if !e.Eventually(3*time.Second, func() bool { e.Settle(); return panel.QuestionCount(e.A.Live) == 2 }) {
		t.Fatal("question never arrived")
	}
	if h.orb || h.orbs != 0 {
		t.Errorf("orb shown with the bar on: %v %d", h.orb, h.orbs)
	}
	_ = e.A.Prefs.Update(func(s *app.Settings) { s.TopBar = false })
	app.ApplyTopBar(e.A)
	if h.bar {
		t.Error("bar not removed")
	}
	app.ResetTopBar(e.A)
	if !h.reset || e.A.Prefs.Get().TopBarX != 0.5 {
		t.Error("reset")
	}
}

func TestTopBarOpensOnNewItemInBackground(t *testing.T) {
	e := newPanel(t)
	h := &barHost{}
	h.focused = true
	e.A.SetShell(h)
	_ = e.A.Prefs.Update(func(s *app.Settings) { s.TopBar = true })
	tb := panel.StartTopBar(e.A)
	app.ApplyTopBar(e.A)
	wait := func(n int) {
		t.Helper()
		if !e.Eventually(3*time.Second, func() bool { e.Settle(); return panel.QuestionCount(e.A.Live) == n }) {
			t.Fatalf("question count %d, want %d", panel.QuestionCount(e.A.Live), n)
		}
	}
	// Focused: nothing opens.
	e.F.Ask("claude@docs", "¿Uno?", "Sí")
	wait(2)
	if tb.IsOpen() || h.opens != 0 {
		t.Fatal("opened while the app has the focus")
	}
	// In the background: it opens by itself, once.
	h.focused = false
	e.F.Ask("claude@docs", "¿Dos?", "Sí")
	wait(3)
	if !tb.IsOpen() || h.opens != 1 {
		t.Fatalf("open %v opens %d", tb.IsOpen(), h.opens)
	}
}

func TestTopBarViewOpensAndCloses(t *testing.T) {
	e := newPanel(t)
	h := &barHost{bar: true}
	e.A.SetShell(h)
	tb := panel.StartTopBar(e.A)
	w := ui.NewTester(tb.Build, 540, 480)
	// Frames with the clock moving, so the shape's springs advance.
	step := func() bool { frames(e, w); w.Advance(100 * time.Millisecond); w.Frame(); return true }
	step()
	if !w.HasText("5 esperan tu respuesta") || !w.HasText("1 bloqueadas") {
		t.Fatalf("pill counts missing: %q", w.Texts())
	}
	if err := w.Click("Abrir la barra"); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(3*time.Second, func() bool { step(); return w.HasText("Necesita tu atención") }) {
		t.Fatalf("not open: %q", w.Texts())
	}
	if !tb.IsOpen() || !h.open {
		t.Fatal("window not grown")
	}
	// The Panel's cards: the question and the blocked task.
	for _, s := range []string{"¿Migro el esquema del buzón a v4 en este mismo cambio o lo separo en otro?", "Falta el token de alta del VPS"} {
		if !w.HasText(s) {
			t.Errorf("missing %q", s)
		}
	}
	if err := w.Click("Abrir agentd"); err != nil || h.main != 1 {
		t.Errorf("main window: %v %d", err, h.main)
	}
	if err := w.Click("Cerrar la barra"); err != nil {
		t.Fatal(err)
	}
	// The shape shrinks first, then the window.
	if !e.Eventually(3*time.Second, func() bool { step(); return !h.open }) {
		t.Fatal("window never shrunk")
	}
	if tb.IsOpen() || w.HasText("Necesita tu atención") {
		t.Errorf("still open: %q", w.Texts())
	}
}
