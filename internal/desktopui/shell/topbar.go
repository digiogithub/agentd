package shell

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The top bar: a borderless, transparent, always-on-top window that is a
// strip along the top edge of the primary display's work area (its whole
// width, TopBarH tall). The view draws the bar (a notch-like shape) where
// the user put it and sets the window's input region to the shape, so only
// the shape takes the mouse and everything else goes through to what is
// behind the strip (MyGo Window.SetInputRegion: X11 input shape, Wayland
// input region). The window never moves or resizes: opening, closing and
// dragging the bar along the edge are drawing only, as OpenBar's island.
//
// Platform notes: on Wayland the strip is a Panel, which MyGo makes a
// wlr-layer-shell surface when libgtk-layer-shell is installed and the
// compositor speaks the protocol; without it the compositor places the
// strip where it likes (usually centred on the screen). A compositor without
// transparency draws the strip solid.

// TopBarH is the height of the strip: the open bar's height plus room for
// its shadow.
const TopBarH = 500

// SetTopBar connects the top bar: view builds its content. Call it from
// Options.OnWindow.
func (c *Controller) SetTopBar(view func(c *ui.Context)) {
	c.mu.Lock()
	c.tview = view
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

// ShowTopBar shows the strip without taking the keyboard focus. It takes no
// mouse until the view sets its input region.
func (c *Controller) ShowTopBar() {
	c.mu.Lock()
	view := c.tview
	c.mu.Unlock()
	if view == nil || c.topBarWindow() != nil {
		return
	}
	wa := mygo.Screen.PrimaryDisplay().WorkArea
	width := wa.Width
	if width <= 0 {
		width = 1280
	}
	w := mygo.NewWindow(mygo.WindowOptions{
		Title: "agentd", Width: width, Height: TopBarH, Position: &mygo.Point{X: wa.X, Y: wa.Y},
		Frameless: true, Transparent: true, AlwaysOnTop: true, SkipTaskbar: true, Panel: true,
		DisableResize: true, DisableMinimize: true, DisableMaximize: true, DisableFullScreen: true, DisableShadow: true,
		Content: ui.View(view),
	})
	w.SetInputRegion([]mygo.Rectangle{})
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
}

// SetTopBarRegion sets the part of the strip that takes the mouse, in DIPs
// from its top-left corner (the drawn bar); the rest lets the mouse through.
func (c *Controller) SetTopBarRegion(x, y, width, height int) {
	if w := c.topBarWindow(); w != nil {
		w.SetInputRegion([]mygo.Rectangle{{X: x, Y: y, Width: width, Height: height}})
	}
}
