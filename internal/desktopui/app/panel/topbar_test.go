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
	bar    bool
	shows  int
	main   int
	region [4]int
}

func (h *barHost) ShowTopBar()         { h.bar = true; h.shows++ }
func (h *barHost) HideTopBar()         { h.bar = false }
func (h *barHost) TopBarVisible() bool { return h.bar }
func (h *barHost) Show()               { h.main++ }
func (h *barHost) SetTopBarRegion(x, y, w, hh int) {
	h.region = [4]int{x, y, w, hh}
}

func TestBarPlacement(t *testing.T) {
	const sw, w = 1920, 260
	// Unset or out-of-range fractions mean the centre.
	for _, f := range []float32{0, -1, 2, 0.5} {
		if l := panel.BarLeft(sw, w, f); l != sw/2-w/2 {
			t.Errorf("frac %v: left %v", f, l)
		}
	}
	if l := panel.BarLeft(sw, w, 0.001); l != 0 {
		t.Errorf("left edge: %v", l)
	}
	if l := panel.BarLeft(sw, w, 1); l != sw-w {
		t.Errorf("right edge: %v", l)
	}
	// Open and closed keep the same centre.
	if a, b := panel.BarLeft(sw, 260, 0.3)+130, panel.BarLeft(sw, 540, 0.3)+270; a != b {
		t.Errorf("centre moved: %v %v", a, b)
	}
	mid := float32(sw/2 - w/2)
	if f := panel.BarFrac(sw, w, mid+16); f != 0.5 {
		t.Errorf("snap: %v", f)
	}
	if f := panel.BarFrac(sw, w, mid+17); f == 0.5 {
		t.Error("no snap expected")
	}
	if l := panel.BarLeft(sw, w, panel.BarFrac(sw, w, 300)); l < 299.9 || l > 300.1 {
		t.Errorf("round trip: %v", l)
	}
	if f := panel.BarFrac(0, w, 5); f != 0.5 {
		t.Errorf("empty strip: %v", f)
	}
}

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
	if e.A.Prefs.Get().TopBarX != 0.5 {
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
	if tb.IsOpen() {
		t.Fatal("opened while the app has the focus")
	}
	// In the background: it opens by itself, once.
	h.focused = false
	e.F.Ask("claude@docs", "¿Dos?", "Sí")
	wait(3)
	if !tb.IsOpen() {
		t.Fatal("not opened in the background")
	}
}

func TestTopBarViewOpensAndCloses(t *testing.T) {
	e := newPanel(t)
	h := &barHost{bar: true}
	e.A.SetShell(h)
	tb := panel.StartTopBar(e.A)
	w := ui.NewTester(tb.Build, 1600, 500)
	// Frames with the clock moving, so the shape's springs advance.
	step := func() bool { frames(e, w); w.Advance(100 * time.Millisecond); w.Frame(); return true }
	step()
	if !w.HasText("5 esperan tu respuesta") || !w.HasText("1 bloqueadas") {
		t.Fatalf("pill counts missing: %q", w.Texts())
	}
	// Only the pill takes the mouse: centred, 260x34.
	if h.region != [4]int{800 - 130, 0, 260, 34} {
		t.Fatalf("closed region %v", h.region)
	}
	if err := w.Click("Abrir la barra"); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(3*time.Second, func() bool { step(); return w.HasText("Necesita tu atención") }) {
		t.Fatalf("not open: %q", w.Texts())
	}
	if !e.Eventually(3*time.Second, func() bool { step(); return h.region == [4]int{800 - 270, 0, 540, 480} }) {
		t.Fatalf("open region %v", h.region)
	}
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
	if !e.Eventually(3*time.Second, func() bool { step(); return h.region == [4]int{800 - 130, 0, 260, 34} }) {
		t.Fatalf("closed again: region %v", h.region)
	}
	if tb.IsOpen() || w.HasText("Necesita tu atención") {
		t.Errorf("still open: %q", w.Texts())
	}
}

func TestTopBarDragAlongTheEdge(t *testing.T) {
	e := newPanel(t)
	h := &barHost{bar: true}
	e.A.SetShell(h)
	tb := panel.StartTopBar(e.A)
	w := ui.NewTester(tb.Build, 1600, 500)
	frames(e, w)
	// Drag the pill 400 DIPs to the left, in steps (the bar follows the
	// pointer, so each move is relative to where it is drawn).
	x, y := float32(800), float32(17)
	w.Press(x, y)
	for i := 0; i < 8; i++ {
		x -= 50
		w.Move(x, y)
		w.Frame()
	}
	w.Release(x, y)
	frames(e, w)
	if tb.IsOpen() {
		t.Fatal("a drag opened the bar")
	}
	f := e.A.Prefs.Get().TopBarX
	if f < 0.24 || f > 0.26 {
		t.Fatalf("saved fraction %v, want ~0.25", f)
	}
	if h.region[0] < 265 || h.region[0] > 275 || h.region[2] != 260 {
		t.Errorf("region after drag %v", h.region)
	}
	// Dropped near the centre it snaps back to it.
	x = 400
	w.Press(x, y)
	for i := 0; i < 8; i++ {
		x += 49
		w.Move(x, y)
		w.Frame()
	}
	w.Release(x, y)
	frames(e, w)
	if f := e.A.Prefs.Get().TopBarX; f != 0.5 {
		t.Errorf("not snapped to the centre: %v", f)
	}
}
