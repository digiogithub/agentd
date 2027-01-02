package shell

import (
	"fmt"
	"log/slog"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// The Preguntas window and the tray icon (app.QuestionsHost).
//
// Platform notes: always-on-top and placing a window by coordinates work on
// X11, Windows and macOS. A Wayland compositor decides both itself, so there
// the window opens where the compositor puts it and the pin may have no
// effect. The tray icon needs libayatana-appindicator3 on Linux; without it
// (or without a notification area) there is no tray and the window only
// opens by itself; the desktop notification of a new question remains the
// fallback.

const (
	questionsW, questionsH = 400, 580
	questionsMargin        = 16
)

// SetQuestions connects the window shell to the Preguntas window: view
// builds its content every frame, pinned says whether the user keeps it on
// top (the saved preference). Call it from Options.OnWindow.
func (c *Controller) SetQuestions(view func(c *ui.Context), pinned func() bool) {
	c.mu.Lock()
	c.qview, c.qpinned = view, pinned
	c.mu.Unlock()
}

func (c *Controller) questionsWindow() *mygo.Window {
	w := c.qwin.Load()
	if w == nil || w.IsDestroyed() {
		return nil
	}
	return w
}

// QuestionsVisible reports whether the Preguntas window is open.
func (c *Controller) QuestionsVisible() bool {
	w := c.questionsWindow()
	return w != nil && w.IsVisible()
}

// ShowQuestions opens the Preguntas window, or raises it.
func (c *Controller) ShowQuestions(corner, onTop bool) {
	c.mu.Lock()
	view := c.qview
	c.mu.Unlock()
	if view == nil {
		return
	}
	w := c.questionsWindow()
	if w == nil {
		opts := mygo.WindowOptions{Title: "Preguntas · agentd", Width: questionsW, Height: questionsH,
			MinWidth: 320, MinHeight: 260, AlwaysOnTop: onTop, Content: ui.View(view)}
		if corner {
			opts.X, opts.Y = cornerPosition()
		}
		w = mygo.NewWindow(opts)
		_ = w.SetIcon(appIcon)
		w.OnClosed(func() {
			c.qwin.CompareAndSwap(w, nil)
		})
		c.qwin.Store(w)
	} else {
		w.SetAlwaysOnTop(onTop)
		if corner {
			w.SetPosition(cornerPosition())
		}
	}
	if corner {
		// A popup must not take the keyboard from what the user is doing.
		w.ShowInactive()
		return
	}
	w.Show()
	w.Restore()
	w.Focus()
}

// cornerPosition is the bottom-right corner of the primary display's work area.
func cornerPosition() (x, y int) {
	wa := mygo.Screen.PrimaryDisplay().WorkArea
	if wa.Width == 0 {
		return 0, 0
	}
	return wa.X + wa.Width - questionsW - questionsMargin, wa.Y + wa.Height - questionsH - questionsMargin
}

// HideQuestions closes the Preguntas window.
func (c *Controller) HideQuestions() {
	if w := c.questionsWindow(); w != nil {
		w.Close()
		c.qwin.Store(nil)
	}
}

// SetQuestionsOnTop pins or unpins the open window.
func (c *Controller) SetQuestionsOnTop(on bool) {
	if w := c.questionsWindow(); w != nil {
		w.SetAlwaysOnTop(on)
	}
}

// InvalidateQuestions redraws the Preguntas window, the orb and the top bar;
// safe from any goroutine.
func (c *Controller) InvalidateQuestions() {
	if w := c.qwin.Load(); w != nil && !w.IsDestroyed() {
		w.Invalidate()
	}
	if w := c.owin.Load(); w != nil && !w.IsDestroyed() {
		w.Invalidate()
	}
	if w := c.twin.Load(); w != nil && !w.IsDestroyed() {
		w.Invalidate()
	}
}

// SetQuestionCount updates the tray menu's Preguntas label.
func (c *Controller) SetQuestionCount(n int) {
	if n == c.qcount {
		return
	}
	c.qcount = n
	if c.tray != nil {
		c.tray.SetMenu(c.trayMenu())
	}
}

func (c *Controller) trayMenu() *mygo.Menu {
	label := "Preguntas"
	if c.qcount > 0 {
		label = fmt.Sprintf("Preguntas (%d)", c.qcount)
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Label: label, Click: func(*mygo.MenuItem, *mygo.Window) {
			c.mu.Lock()
			pinned := c.qpinned
			c.mu.Unlock()
			c.ShowQuestions(false, pinned != nil && pinned())
		}},
		{Label: "Mostrar agentd", Click: func(*mygo.MenuItem, *mygo.Window) { c.Show() }},
		mygo.Separator(),
		{Role: mygo.RoleQuit},
	})
}

// startTray adds the tray icon; a platform without one only logs.
func (c *Controller) startTray() {
	t, err := mygo.NewTray(mygo.TrayOptions{ID: "agentd", Icon: appIcon, ToolTip: "agentd", Menu: c.trayMenu()})
	if err != nil {
		slog.Debug("desktopui: no tray icon", "error", err)
		return
	}
	c.tray = t
}
