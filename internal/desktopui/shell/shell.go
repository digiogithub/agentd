// Package shell bootstraps agentd-desktop on MyGo: the application, the main
// window with native decorations, the application menu and desktop
// notifications. It owns the MyGo event loop, which must run on the main
// goroutine.
package shell

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// ErrNoDisplay is returned by Run when no display server is reachable.
var ErrNoDisplay = errors.New("no display available for the agentd-desktop window")

// Options configures Run.
type Options struct {
	// Name is the application name (menu bar, notifications).
	Name string
	// Title of the main window.
	Title string
	// Width and Height of the main window in DIPs (default 1280x820).
	Width, Height int
	// View builds the window's content every frame.
	View func(c *ui.Context)
	// OnWindow runs on the main thread once the main window exists, with
	// the controller: connect dispatchers here.
	OnWindow func(w *mygo.Window, c *Controller)
	// Ctx, when canceled, quits the app.
	Ctx context.Context
}

// Controller is the window shell handed to the app: focus state and
// notifications.
type Controller struct {
	mu        sync.Mutex
	win       *mygo.Window
	focused   atomic.Bool
	maximized atomic.Bool // the window is maximised (title bar icon)

	// Preguntas window and tray (questions.go); main thread only except
	// qview/qpinned (mu).
	qview   func(c *ui.Context)
	qpinned func() bool
	qwin    atomic.Pointer[mygo.Window]
	qcount  int
	owin    atomic.Pointer[mygo.Window]
	oview   func(c *ui.Context)
	opos    func() (int, int, bool)
	omoved  func(x, y int)
	// Orb drag (orb.go); main thread only.
	odrag    orbDrag
	onoPlace bool // logged that the orb cannot be placed
	// Top bar (topbar.go): tview/tfrac/tmoved under mu, the rest main
	// thread only.
	tview    func(c *ui.Context)
	tfrac    func() float64
	tmoved   func(float64)
	twin     atomic.Pointer[mygo.Window]
	topen    atomic.Bool
	tdrag    orbDrag
	tnoPlace bool // logged that the top bar cannot be placed
	tray     *mygo.Tray
}

// CustomFrame reports whether the window has no native title bar and the UI
// draws its own with minimise, maximise and close buttons: Linux and Windows.
// macOS keeps the native title bar (traffic lights) and menu bar.
func CustomFrame() bool { return runtime.GOOS != "darwin" }

// windowFrame returns the frame options of the main window for a GOOS.
//
// Linux is Frameless: GTK decorates it itself on Wayland (client-side
// decorations with shadow and resize borders, and MyGo announces CSD so the
// compositor draws no title bar) and resizes it from the outer edge on X11.
// Windows uses a hidden title bar without its buttons, which keeps the DWM
// shadow, rounded corners, snap layouts and the resizing edges (a plain
// frameless window lacks the top one). Same choice as Pando's desktop.
func windowFrame(goos string) (frameless bool, style mygo.TitleBarStyle, hideButtons bool) {
	switch goos {
	case "darwin":
		return false, mygo.TitleBarDefault, false
	case "windows":
		return false, mygo.TitleBarHidden, true
	default:
		return true, mygo.TitleBarDefault, false
	}
}

func (c *Controller) window() *mygo.Window {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.win == nil || c.win.IsDestroyed() {
		return nil
	}
	return c.win
}

// Minimize is the title bar's minimise button.
func (c *Controller) Minimize() {
	if w := c.window(); w != nil {
		w.Minimize()
	}
}

// ToggleMaximize maximises the window or restores it.
func (c *Controller) ToggleMaximize() {
	if w := c.window(); w != nil {
		w.ToggleMaximize()
	}
}

// IsMaximized reports whether the window is maximised.
func (c *Controller) IsMaximized() bool { return c.maximized.Load() }

// CloseWindow is the title bar's close button; being the last window, it quits.
func (c *Controller) CloseWindow() {
	if w := c.window(); w != nil {
		w.Close()
	}
}

// Focused reports whether the main window has the keyboard focus.
func (c *Controller) Focused() bool { return c.focused.Load() }

// Show brings the window to the front.
func (c *Controller) Show() {
	c.mu.Lock()
	w := c.win
	c.mu.Unlock()
	if w != nil && !w.IsDestroyed() {
		w.Show()
		w.Restore()
		w.Focus()
	}
}

// Notify shows a desktop notification; a click brings the window up and
// runs onClick on the main thread. MyGo notifications have no action
// buttons, so "responder desde el aviso" opens the session instead.
func (c *Controller) Notify(id, title, body string, onClick func()) {
	if !mygo.NotificationsSupported() {
		return
	}
	n := mygo.NewNotification(mygo.NotificationOptions{ID: id, Title: title, Body: body, Group: "agentd"})
	n.OnClick(func() {
		c.Show()
		n.Close()
		if onClick != nil {
			onClick()
		}
	})
	go func() {
		if err := n.Show(); err != nil {
			slog.Debug("desktopui: notification not shown", "error", err)
		}
	}()
}

// Run starts the event loop and shows the main window. It blocks until the
// app quits and must be called from the main goroutine.
func Run(o Options) error {
	if o.View == nil {
		return errors.New("shell: Options.View is required")
	}
	if o.Name == "" {
		o.Name = "agentd"
	}
	if o.Title == "" {
		o.Title = o.Name
	}
	if o.Width <= 0 {
		o.Width = 1280
	}
	if o.Height <= 0 {
		o.Height = 820
	}
	app := mygo.App
	app.SetName(o.Name)
	app.SetMenu(DefaultMenu())
	c := &Controller{}
	app.WhenReady(func() {
		frameless, style, hideButtons := windowFrame(runtime.GOOS)
		w := mygo.NewWindow(mygo.WindowOptions{
			Title:             o.Title,
			Width:             o.Width,
			Height:            o.Height,
			MinWidth:          720,
			MinHeight:         520,
			StateKey:          "main",
			Content:           ui.View(o.View),
			Frameless:         frameless,
			TitleBarStyle:     style,
			HideWindowButtons: hideButtons,
		})
		// The app icon (packaging/agentd-desktop.svg rendered): title bar and
		// taskbar on Linux, the Dock on macOS. Failures only lose the icon.
		_ = w.SetIcon(appIcon)
		if runtime.GOOS == "darwin" {
			_ = app.Dock.SetIcon(appIcon)
		}
		c.mu.Lock()
		c.win = w
		c.mu.Unlock()
		c.focused.Store(true)
		w.OnFocus(func() {
			c.focused.Store(true)
			// Views that act on focus (the open chat acks its finished
			// turn) see it on the next frame.
			w.Invalidate()
		})
		w.OnBlur(func() { c.focused.Store(false) })
		c.maximized.Store(w.IsMaximized())
		syncMax := func() {
			if m := w.IsMaximized(); m != c.maximized.Swap(m) {
				w.Invalidate()
			}
		}
		w.OnMaximize(syncMax)
		w.OnUnmaximize(syncMax)
		w.OnResize(syncMax)
		// The Preguntas window cannot outlive the main one (the last window
		// closing quits the app).
		w.OnClosed(func() { c.HideQuestions(); c.HideOrb() })
		c.startTray()
		if o.OnWindow != nil {
			o.OnWindow(w, c)
		}
	})
	app.OnWindowAllClosed(func() { app.Quit() })
	app.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			c.Show()
		}
	})
	if o.Ctx != nil {
		stop := context.AfterFunc(o.Ctx, func() { app.Quit() })
		defer stop()
	}
	if err := app.Run(); err != nil {
		if isNoDisplay(err) {
			return fmt.Errorf("%w: %v", ErrNoDisplay, err)
		}
		return err
	}
	return nil
}

func isNoDisplay(err error) bool {
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "cannot open display") || strings.Contains(msg, "no display") ||
		strings.Contains(msg, "failed to init gtk") || strings.Contains(msg, "gtk_init")
}

// DefaultMenu is the application menu: the app menu (macOS), File, the Edit
// role menu (copy and paste keys need it on macOS), View and Window.
func DefaultMenu() *mygo.Menu {
	file := []*mygo.MenuItem{{Role: mygo.RoleClose}}
	if runtime.GOOS != "darwin" {
		file = append(file, &mygo.MenuItem{Role: mygo.RoleQuit})
	}
	items := []*mygo.MenuItem{}
	if runtime.GOOS == "darwin" {
		items = append(items, &mygo.MenuItem{Role: mygo.RoleAppMenu})
	}
	items = append(items,
		&mygo.MenuItem{Label: "Archivo", Submenu: file},
		&mygo.MenuItem{Role: mygo.RoleEditMenu},
		&mygo.MenuItem{Label: "Ver", Submenu: []*mygo.MenuItem{{Role: mygo.RoleToggleFullScreen}}},
		&mygo.MenuItem{Role: mygo.RoleWindowMenu},
	)
	return mygo.NewMenu(items)
}
