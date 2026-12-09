package shell

import (
	"log/slog"
	"math"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The orb: a small borderless, transparent, always-on-top window that shows
// the pending questions without taking the focus. It first shows centred on
// the primary display; the user drags it anywhere and it comes back there
// while that place is on a connected display. Clicking it (a press released
// without moving) opens the Preguntas window next to it.
//
// The drag is done here, not with ui DragWindow: MyGo ignores DragWindow on a
// clickable element, and the orb must stay clickable. The orb follows the
// pointer with Window.SetPosition.
//
// Platform notes: Transparent, Frameless, AlwaysOnTop, SkipTaskbar and
// ShowInactive are MyGo window options. On Wayland the orb is a Panel, which
// MyGo makes a wlr-layer-shell surface when libgtk-layer-shell is installed
// and the compositor speaks the protocol (COSMIC, KDE, Sway, Hyprland): it
// can then be placed and dragged. Without it (or on GNOME) the compositor
// places it and ignores the requested position, so it cannot be dragged and
// nothing is saved. A compositor without transparency draws the corners of
// the orb on a solid background.

const (
	orbSize = 64
	gap     = 8
	// dragSlop is how far (DIPs) the pointer moves before a press drags the
	// orb instead of clicking it.
	dragSlop = 4
	// dragStep is the minimum time between two moves of the orb: a layer
	// surface takes its new place on its next commit, and pointer events
	// that come before it are relative to the old place.
	dragStep = 30 * time.Millisecond
)

// SetOrb connects the orb: view builds its content, pos returns the position
// the user left it at (ok false = none), moved is told where the user dragged
// it. Call it from Options.OnWindow.
func (c *Controller) SetOrb(view func(c *ui.Context), pos func() (x, y int, ok bool), moved func(x, y int)) {
	c.mu.Lock()
	c.oview, c.opos, c.omoved = view, pos, moved
	c.mu.Unlock()
}

func (c *Controller) orbWindow() *mygo.Window {
	w := c.owin.Load()
	if w == nil || w.IsDestroyed() {
		return nil
	}
	return w
}

// OrbVisible reports whether the orb is on screen.
func (c *Controller) OrbVisible() bool { return c.orbWindow() != nil }

// ShowOrb shows the orb without taking the keyboard focus.
func (c *Controller) ShowOrb() {
	c.mu.Lock()
	view, pos := c.oview, c.opos
	c.mu.Unlock()
	if view == nil || c.orbWindow() != nil {
		return
	}
	var px, py int
	var ok bool
	if pos != nil {
		px, py, ok = pos()
	}
	x, y := orbStart(workAreas(), px, py, ok)
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: "agentd", Width: orbSize, Height: orbSize, X: x, Y: y,
		Frameless: true, Transparent: true, AlwaysOnTop: true, SkipTaskbar: true, Panel: true,
		DisableResize: true, DisableMinimize: true, DisableMaximize: true, DisableFullScreen: true, DisableShadow: true,
		Content: ui.View(view),
	})
	w.OnClosed(func() { c.owin.CompareAndSwap(w, nil) })
	c.owin.Store(w)
	w.ShowInactive()
}

// HideOrb removes the orb.
func (c *Controller) HideOrb() {
	if w := c.orbWindow(); w != nil {
		w.Close()
		c.owin.Store(nil)
	}
}

// ShowQuestionsAtOrb opens the Preguntas window beside the orb.
func (c *Controller) ShowQuestionsAtOrb(onTop bool) {
	ow := c.orbWindow()
	if ow == nil {
		c.ShowQuestions(true, onTop)
		return
	}
	ox, oy := ow.Position()
	x, y := placeNear(nearestWorkArea(ox, oy), ox, oy)
	c.ShowQuestions(false, onTop)
	if w := c.questionsWindow(); w != nil {
		w.SetPosition(x, y)
	}
}

// OrbInput takes the orb's pointer input (ui HandleInput, main thread): a
// press of the primary button released without moving is a click (click
// true), one that moves drags the orb, which is saved where it is dropped,
// pulled back inside its display. Other buttons are left to the element
// (took false), so its context menu still opens.
func (c *Controller) OrbInput(ev ui.InputEvent) (took, click bool) {
	w := c.orbWindow()
	d := &c.odrag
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
		if x, y, ok := d.move(ev.X, ev.Y, ev.Time); ok {
			wx, wy := w.Position()
			w.SetPosition(wx+x, wy+y)
		}
		return true, false
	case ui.InputPointerUp:
		if !d.on || ev.Button != 0 {
			return false, false
		}
		if w != nil {
			// The last move may have been held back by dragStep.
			if x, y, ok := d.move(ev.X, ev.Y, time.Time{}); ok {
				wx, wy := w.Position()
				w.SetPosition(wx+x, wy+y)
			}
		}
		if !d.release() {
			return true, true
		}
		if w != nil {
			c.dropOrb(w)
		}
		return true, false
	}
	return false, false
}

// dropOrb keeps the orb where the drag left it: pulled inside the work area
// of the display nearest to it, and saved. A window manager that does not
// let apps place windows (Wayland without layer-shell) leaves it where it
// was: nothing is saved then.
func (c *Controller) dropOrb(w *mygo.Window) {
	x, y := w.Position()
	if x == c.odrag.wx && y == c.odrag.wy {
		if !c.onoPlace {
			c.onoPlace = true
			slog.Info("desktop: the window manager does not let the orb be placed; on Wayland install libgtk-layer-shell")
		}
		return
	}
	nx, ny := clampTo(nearestWorkArea(x, y), x, y, orbSize, orbSize)
	if nx != x || ny != y {
		w.SetPosition(nx, ny)
	}
	c.mu.Lock()
	moved := c.omoved
	c.mu.Unlock()
	if moved != nil {
		moved(nx, ny)
	}
}

// orbDrag follows one press on the orb. Coordinates are DIPs relative to the
// orb's box; the orb moves with the pointer, so the pointer stays at the
// point it was pressed at.
type orbDrag struct {
	on, dragging bool
	px, py       float32 // where the press was, in the orb
	wx, wy       int     // where the orb was at the press
	last         time.Time
}

func (d *orbDrag) press(x, y float32, wx, wy int) {
	*d = orbDrag{on: true, px: x, py: y, wx: wx, wy: wy}
}

// move returns how far to move the orb for a pointer at x, y (ok false =
// not yet: still within the slop, or too soon after the last move; a zero
// now is never too soon).
func (d *orbDrag) move(x, y float32, now time.Time) (dx, dy int, ok bool) {
	fx, fy := x-d.px, y-d.py
	if !d.dragging {
		if fx*fx+fy*fy < dragSlop*dragSlop {
			return 0, 0, false
		}
		d.dragging = true
	} else if !now.IsZero() && now.Sub(d.last) < dragStep {
		return 0, 0, false
	}
	dx, dy = int(math.Round(float64(fx))), int(math.Round(float64(fy)))
	if dx == 0 && dy == 0 {
		return 0, 0, false
	}
	d.last = now
	return dx, dy, true
}

// release ends the press and reports whether it was a drag.
func (d *orbDrag) release() bool {
	dragging := d.dragging
	*d = orbDrag{wx: d.wx, wy: d.wy}
	return dragging
}

// workAreas returns the work areas of the connected displays, the primary
// first.
func workAreas() []mygo.Rectangle {
	var out []mygo.Rectangle
	for _, d := range mygo.Screen.Displays() {
		out = append(out, d.WorkArea)
	}
	return out
}

// nearestWorkArea returns the work area of the display nearest to the orb
// at x, y.
func nearestWorkArea(x, y int) mygo.Rectangle {
	return mygo.Screen.DisplayNearestPoint(mygo.Point{X: x + orbSize/2, Y: y + orbSize/2}).WorkArea
}

// orbStart returns where the orb shows: at the saved place (x, y, ok) when
// it is wholly inside the work area of a connected display, else centred on
// the primary display (the first area). No display known = 0, 0, which a
// window system takes as "place it yourself".
func orbStart(areas []mygo.Rectangle, x, y int, ok bool) (int, int) {
	if ok {
		for _, wa := range areas {
			if wa.Width > 0 && inside(wa, x, y, orbSize, orbSize) {
				return x, y
			}
		}
	}
	if len(areas) == 0 || areas[0].Width == 0 {
		return 0, 0
	}
	wa := areas[0]
	return wa.X + (wa.Width-orbSize)/2, wa.Y + (wa.Height-orbSize)/2
}

// clampTo pulls a w×h box at x, y inside wa.
func clampTo(wa mygo.Rectangle, x, y, w, h int) (int, int) {
	if wa.Width == 0 {
		return x, y
	}
	x = min(max(x, wa.X), wa.X+wa.Width-w)
	y = min(max(y, wa.Y), wa.Y+wa.Height-h)
	return x, y
}

func inside(wa mygo.Rectangle, x, y, w, h int) bool {
	return wa.Width == 0 || x >= wa.X && y >= wa.Y && x+w <= wa.X+wa.Width && y+h <= wa.Y+wa.Height
}

// placeNear returns the top-left corner of the questions window next to an
// orb at (ox, oy): to its left, bottom aligned (to its right when there is no
// room on the left), clamped to the work area.
func placeNear(wa mygo.Rectangle, ox, oy int) (x, y int) {
	if wa.Width == 0 {
		return ox, oy
	}
	x = ox - questionsW - gap
	if x < wa.X {
		x = ox + orbSize + gap
	}
	y = oy + orbSize - questionsH
	x = min(max(x, wa.X), wa.X+wa.Width-questionsW)
	y = min(max(y, wa.Y), wa.Y+wa.Height-questionsH)
	return x, y
}
