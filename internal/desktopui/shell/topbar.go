package shell

import (
	"log/slog"
	"math"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The top bar: a borderless, transparent, always-on-top window hanging from
// the top edge of the primary display, like a notch. Closed it is a small
// pill with the counts of what waits for the user; a click opens it into a
// panel with the same cards as the Panel's "Necesita tu atención".
//
// The window is sized to what is drawn, not a full-screen canvas with
// click-through regions: MyGo has no input region API. Opening grows the
// window first and the view animates the shape inside it; closing animates
// the shape first and then shrinks the window (SetTopBarOpen(false) from the
// view once the animation rests). The horizontal place is a fraction of the
// work area's width (the centre of the bar), so it follows resolution
// changes; the user drags the bar along the top edge and it snaps to the
// centre. Platform notes are the orb's (orb.go): on Wayland it is a Panel,
// placed only with wlr-layer-shell (libgtk-layer-shell).

const (
	// TopBarClosedW / TopBarClosedH is the size of the closed pill.
	TopBarClosedW, TopBarClosedH = 260, 34
	// TopBarOpenW / TopBarOpenH is the size of the open panel.
	TopBarOpenW, TopBarOpenH = 540, 480
	// topBarSnap is how near the centre (DIPs) a dropped bar snaps to it.
	topBarSnap = 16
)

// SetTopBar connects the top bar: view builds its content, frac returns the
// saved horizontal place (the bar's centre as a fraction of the work area's
// width; 0 = the centre), moved is told where the user dragged it. Call it
// from Options.OnWindow.
func (c *Controller) SetTopBar(view func(c *ui.Context), frac func() float64, moved func(float64)) {
	c.mu.Lock()
	c.tview, c.tfrac, c.tmoved = view, frac, moved
	c.mu.Unlock()
}

func (c *Controller) topBarWindow() *mygo.Window {
	w := c.twin.Load()
	if w == nil || w.IsDestroyed() {
		return nil
	}
	return w
}

// TopBarVisible reports whether the top bar is on screen.
func (c *Controller) TopBarVisible() bool { return c.topBarWindow() != nil }

// TopBarOpen reports whether the window has the open size.
func (c *Controller) TopBarOpen() bool { return c.topen.Load() }

// ShowTopBar shows the closed top bar without taking the keyboard focus.
func (c *Controller) ShowTopBar() {
	c.mu.Lock()
	view := c.tview
	c.mu.Unlock()
	if view == nil || c.topBarWindow() != nil {
		return
	}
	c.topen.Store(false)
	wa := mygo.Screen.PrimaryDisplay().WorkArea
	x := topBarX(wa, c.topBarFrac(), TopBarClosedW)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: "agentd", Width: TopBarClosedW, Height: TopBarClosedH, X: x, Y: wa.Y,
		Frameless: true, Transparent: true, AlwaysOnTop: true, SkipTaskbar: true, Panel: true,
		DisableResize: true, DisableMinimize: true, DisableMaximize: true, DisableFullScreen: true, DisableShadow: true,
		Content: ui.View(view),
	})
	w.OnClosed(func() { c.twin.CompareAndSwap(w, nil) })
	c.twin.Store(w)
	w.ShowInactive()
}

// HideTopBar removes the top bar.
func (c *Controller) HideTopBar() {
	if w := c.topBarWindow(); w != nil {
		w.Close()
		c.twin.Store(nil)
	}
	c.topen.Store(false)
}

// SetTopBarOpen gives the window the open or the closed size, keeping the
// bar's centre where it is.
func (c *Controller) SetTopBarOpen(open bool) {
	w := c.topBarWindow()
	if w == nil || c.topen.Load() == open {
		return
	}
	c.topen.Store(open)
	wa := mygo.Screen.PrimaryDisplay().WorkArea
	width, height := TopBarClosedW, TopBarClosedH
	if open {
		width, height = TopBarOpenW, TopBarOpenH
	}
	w.SetSize(width, height)
	w.SetPosition(topBarX(wa, c.topBarFrac(), width), wa.Y)
}

// ResetTopBar puts the bar back in the centre.
func (c *Controller) ResetTopBar() {
	c.saveTopBar(0.5)
	if w := c.topBarWindow(); w != nil {
		width, _ := w.Size()
		wa := mygo.Screen.PrimaryDisplay().WorkArea
		w.SetPosition(topBarX(wa, 0.5, width), wa.Y)
	}
}

func (c *Controller) topBarFrac() float64 {
	c.mu.Lock()
	frac := c.tfrac
	c.mu.Unlock()
	if frac == nil {
		return 0.5
	}
	return frac()
}

func (c *Controller) saveTopBar(f float64) {
	c.mu.Lock()
	moved := c.tmoved
	c.mu.Unlock()
	if moved != nil {
		moved(f)
	}
}

// TopBarInput takes the bar's pointer input (ui HandleInput, main thread):
// a primary press released without moving is a click (click true), one that
// moves drags the bar along the top edge only, saved where it is dropped.
// Other buttons are left to the element.
func (c *Controller) TopBarInput(ev ui.InputEvent) (took, click bool) {
	w := c.topBarWindow()
	d := &c.tdrag
	switch ev.Kind {
	case ui.InputPointerDown:
		if ev.Button != 0 || w == nil {
			return false, false
		}
		wx, wy := w.Position()
		d.press(ev.X, ev.Y, wx, wy)
		return true, false
	case ui.InputPointerMove:
		if !d.on || w == nil {
			return false, false
		}
		if dx, _, ok := d.move(ev.X, d.py, ev.Time); ok {
			wx, wy := w.Position()
			w.SetPosition(wx+dx, wy)
		}
		return true, false
	case ui.InputPointerUp:
		if !d.on || ev.Button != 0 {
			return false, false
		}
		if w != nil {
			if dx, _, ok := d.move(ev.X, d.py, time.Time{}); ok {
				wx, wy := w.Position()
				w.SetPosition(wx+dx, wy)
			}
		}
		if !d.release() {
			return true, true
		}
		if w != nil {
			c.dropTopBar(w)
		}
		return true, false
	}
	return false, false
}

// dropTopBar keeps the bar where the drag left it (snapped to the centre
// when near it) and saves the place. A window manager that does not let
// apps place windows leaves it where it was: nothing is saved then.
func (c *Controller) dropTopBar(w *mygo.Window) {
	x, y := w.Position()
	if x == c.tdrag.wx {
		if !c.tnoPlace {
			c.tnoPlace = true
			slog.Info("desktop: the window manager does not let the top bar be placed; on Wayland install libgtk-layer-shell")
		}
		return
	}
	width, _ := w.Size()
	wa := mygo.Screen.PrimaryDisplay().WorkArea
	f := topBarFracAt(wa, x, width)
	if nx := topBarX(wa, f, width); nx != x {
		w.SetPosition(nx, y)
	}
	c.saveTopBar(f)
}

// topBarX is the left edge of a bar of the given width whose centre is at
// frac of the work area's width (0 or out of range = the centre), kept
// inside the work area.
func topBarX(wa mygo.Rectangle, frac float64, width int) int {
	if frac <= 0 || frac > 1 {
		frac = 0.5
	}
	x := wa.X + int(math.Round(frac*float64(wa.Width))) - width/2
	return min(max(x, wa.X), wa.X+max(wa.Width-width, 0))
}

// topBarFracAt is the fraction saved for a bar whose left edge is at x:
// its centre over the work area's width, snapped to 0.5 within topBarSnap.
func topBarFracAt(wa mygo.Rectangle, x, width int) float64 {
	if wa.Width <= 0 {
		return 0.5
	}
	centre := x + width/2
	mid := wa.X + wa.Width/2
	if abs(centre-mid) <= topBarSnap {
		return 0.5
	}
	f := float64(centre-wa.X) / float64(wa.Width)
	return min(max(f, 0.001), 1)
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
