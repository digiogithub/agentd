package shell

import (
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The orb: a small borderless, transparent, always-on-top window in the
// bottom-right corner that shows the pending questions without taking the
// focus. Clicking it opens the Preguntas window next to it.
//
// Platform notes: Transparent, Frameless, AlwaysOnTop, SkipTaskbar and
// ShowInactive are MyGo window options; Wayland compositors ignore the
// requested position and may ignore always-on-top, and a compositor without
// transparency draws the corners of the orb on a solid background.

const (
	orbSize   = 64
	orbMargin = 20
	gap       = 8
)

// SetOrb connects the orb: view builds its content, pos returns the position
// the user left it at (ok false = corner), moved is told (debounced) where
// the user dragged it. Call it from Options.OnWindow.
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
	view, pos, moved := c.oview, c.opos, c.omoved
	c.mu.Unlock()
	if view == nil || c.orbWindow() != nil {
		return
	}
	wa := mygo.Screen.PrimaryDisplay().WorkArea
	x, y := orbCorner(wa)
	if pos != nil {
		if px, py, ok := pos(); ok && inside(wa, px, py, orbSize, orbSize) {
			x, y = px, py
		}
	}
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: "agentd", Width: orbSize, Height: orbSize, X: x, Y: y,
		Frameless: true, Transparent: true, AlwaysOnTop: true, SkipTaskbar: true, Panel: true,
		DisableResize: true, DisableMinimize: true, DisableMaximize: true, DisableFullScreen: true, DisableShadow: true,
		Content: ui.View(view),
	})
	var timer *time.Timer
	w.OnMove(func() {
		if moved == nil {
			return
		}
		if timer != nil {
			timer.Stop()
		}
		timer = time.AfterFunc(400*time.Millisecond, func() {
			if !w.IsDestroyed() {
				mx, my := w.Position()
				moved(mx, my)
			}
		})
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
	x, y := placeNear(mygo.Screen.PrimaryDisplay().WorkArea, ox, oy)
	c.ShowQuestions(false, onTop)
	if w := c.questionsWindow(); w != nil {
		w.SetPosition(x, y)
	}
}

func orbCorner(wa mygo.Rectangle) (x, y int) {
	if wa.Width == 0 {
		return 0, 0
	}
	return wa.X + wa.Width - orbSize - orbMargin, wa.Y + wa.Height - orbSize - orbMargin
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
