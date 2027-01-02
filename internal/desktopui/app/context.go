// Package app is the core of the agentd-desktop UI: the app-wide Context
// handed to every view (backend, router, toasts, local preferences, the live
// hosts and sessions), the registry of areas (agents, hosts, mailbox,
// settings, ...), the router and the window layout (sidebar + content).
// Each area lives in its own package under app/<area> and registers itself
// from init(). The UI talks to hosts only through backend.Backend.
package app

import (
	"context"
	"fmt"
	"github.com/digiogithub/agentd/internal/desktopui/devicekey"
	"log/slog"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/egoist/mygo/ui"
)

// Dispatcher posts work to the UI thread. *mygo.Window implements it.
type Dispatcher interface {
	Update(fn func())
	Invalidate()
}

// Shell is what the app needs from the window shell (shell.Controller):
// desktop notifications and the focus state.
type Shell interface {
	Notify(id, title, body string, onClick func())
	Focused() bool
}

// QuestionsHost is implemented by a Shell that can show the Preguntas
// window (shell.Controller): a second OS window with only the decision
// questions, opened from the tray icon, pinned on top, in the screen corner
// when it pops up by itself.
type QuestionsHost interface {
	// QuestionsVisible reports whether the window is open.
	QuestionsVisible() bool
	// ShowQuestions opens the window (or raises it): in the bottom-right
	// corner when corner is set, above all other windows when onTop is set.
	ShowQuestions(corner, onTop bool)
	// HideQuestions closes the window.
	HideQuestions()
	// SetQuestionsOnTop pins or unpins the open window.
	SetQuestionsOnTop(on bool)
	// ShowOrb shows the orb (a small always-on-top, non-activating window
	// that counts the pending questions; centred on the primary display until
	// the user drags it) without taking the focus; HideOrb removes it;
	// OrbVisible reports it.
	ShowOrb()
	HideOrb()
	OrbVisible() bool
	// ShowQuestionsAtOrb opens the window next to the orb, kept on screen.
	ShowQuestionsAtOrb(onTop bool)
	// OrbInput takes the orb's pointer input (ui HandleInput): a primary
	// press that moves drags the orb, one released in place is a click.
	OrbInput(ev ui.InputEvent) (took, click bool)
	// SetQuestionCount tells how many questions wait (tray menu label).
	SetQuestionCount(n int)
}

// TopBarHost is implemented by a Shell that can show the top bar
// (shell.Controller): a borderless always-on-top window hanging from the top
// edge of the primary display, closed (a pill with counts) or open (a panel
// with the cards that wait for the user).
type TopBarHost interface {
	// ShowTopBar shows the closed bar without taking the focus; HideTopBar
	// removes it; TopBarVisible reports it.
	ShowTopBar()
	HideTopBar()
	TopBarVisible() bool
	// SetTopBarOpen gives the window the open or the closed size;
	// TopBarOpen reports which one it has.
	SetTopBarOpen(open bool)
	TopBarOpen() bool
	// TopBarInput takes the bar's pointer input (ui HandleInput): a primary
	// press that moves drags the bar along the top edge, one released in
	// place is a click.
	TopBarInput(ev ui.InputEvent) (took, click bool)
	// ResetTopBar puts the bar back in the centre.
	ResetTopBar()
	// Show brings the main window up.
	Show()
}

// WindowHost is implemented by a Shell whose window has no native title bar
// (shell.Controller on Linux and Windows): the UI draws the title bar and
// forwards the buttons to it.
type WindowHost interface {
	Minimize()
	ToggleMaximize()
	CloseWindow()
	IsMaximized() bool
}

// CustomFrame reports whether the window has no native title bar and the UI
// draws its own: Linux and Windows (same rule as shell.CustomFrame; app never
// imports shell). A variable so tests can force it.
var CustomFrame = func() bool { return runtime.GOOS != "darwin" }

// Context is the app-wide context every view receives. Mutate view state
// only on the UI thread (in Build, or through Update from goroutines).
type Context struct {
	// Ctx is canceled when the app shuts down.
	Ctx context.Context
	// Backend reaches the hosts.
	Backend backend.Backend
	// Router navigates between areas.
	Router *ui.Router
	// Toasts queues toasts from any goroutine.
	Toasts *kit.Toaster
	// Prefs are the local preferences (notifications, mutes, theme).
	Prefs *Prefs
	// Live holds the hosts and sessions the backend reports (UI thread).
	Live *Live
	// Views caches the semantic views of agentd sessions (UI thread).
	Views *Views
	// Drafts keeps the chat composer drafts per session across navigation.
	Drafts *Drafts
	// PickFile opens the system's file chooser for files with the given
	// extensions and blocks until it closes (call it off the UI thread); nil
	// when the shell has none. ok false = cancelled.
	PickFile func(title string, exts []string) (path string, ok bool)
	// Log is the UI logger.
	Log *slog.Logger
	// DeviceKey is this computer's team device key (signs roster
	// statements); nil = team administration unavailable.
	DeviceKey devicekey.Store

	auxInval atomic.Pointer[func()]

	// drops are the handlers of files dropped on the window (UI thread).
	drops   []*dropHandler
	dropSeq int

	dispMu sync.RWMutex
	disp   Dispatcher
	shell  Shell
}

// NewContext returns a context on backend b. prefs may be nil (in memory).
func NewContext(ctx context.Context, b backend.Backend, prefs *Prefs) *Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if prefs == nil {
		prefs = NewPrefs("")
	}
	r := ui.NewRouter(DefaultPath)
	r.Transition = ui.TransitionNone
	a := &Context{
		Ctx:     ctx,
		Backend: b,
		Router:  r,
		Toasts:  &kit.Toaster{},
		Prefs:   prefs,
		Drafts:  &Drafts{},
		Log:     slog.Default().With("component", "desktopui"),
	}
	a.Live = &Live{a: a}
	a.Views = newViews(a)
	a.Toasts.Invalidate = a.Invalidate
	return a
}

// SetDispatcher connects the context to its window (or a test queue).
func (a *Context) SetDispatcher(d Dispatcher) {
	a.dispMu.Lock()
	a.disp = d
	a.dispMu.Unlock()
}

// SetShell connects the window shell (notifications, focus).
func (a *Context) SetShell(s Shell) {
	a.dispMu.Lock()
	a.shell = s
	a.dispMu.Unlock()
}

// ShellHost returns the window shell, nil before the window exists.
func (a *Context) ShellHost() Shell {
	a.dispMu.RLock()
	defer a.dispMu.RUnlock()
	return a.shell
}

func (a *Context) dispatcher() Dispatcher {
	a.dispMu.RLock()
	defer a.dispMu.RUnlock()
	return a.disp
}

// Update runs fn on the UI thread and redraws.
func (a *Context) Update(fn func()) {
	if d := a.dispatcher(); d != nil {
		d.Update(func() {
			fn()
			a.invalidateAux()
		})
	}
}

// Invalidate asks for a redraw.
func (a *Context) Invalidate() {
	if d := a.dispatcher(); d != nil {
		d.Invalidate()
	}
	a.invalidateAux()
}

// SetAuxInvalidate sets what redraws the secondary windows (the Preguntas
// window) whenever the main window is redrawn; fn must be safe from any
// goroutine. nil removes it.
func (a *Context) SetAuxInvalidate(fn func()) {
	if fn == nil {
		a.auxInval.Store(nil)
		return
	}
	a.auxInval.Store(&fn)
}

func (a *Context) invalidateAux() {
	if f := a.auxInval.Load(); f != nil {
		(*f)()
	}
}

// Go runs fn on a goroutine with the app context, turning a panic into an
// error toast instead of a crash.
func (a *Context) Go(fn func(ctx context.Context)) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				a.Log.Error("background task panicked", "panic", r, "stack", string(debug.Stack()))
				a.Toasts.Error("Error interno", fmt.Sprint(r))
			}
		}()
		fn(a.Ctx)
	}()
}

// Navigate pushes a path on the router (UI thread).
func (a *Context) Navigate(path string) { a.Router.Push(path) }

// Batch coalesces items pushed from goroutines into one UI update per
// frame.
type Batch[T any] struct {
	mu        sync.Mutex
	items     []T
	scheduled bool
	update    func(func())
	apply     func([]T)
}

// NewBatch returns a batch applying items on the UI thread through update
// (usually Context.Update).
func NewBatch[T any](update func(func()), apply func([]T)) *Batch[T] {
	return &Batch[T]{update: update, apply: apply}
}

// Push queues an item. Safe from any goroutine.
func (b *Batch[T]) Push(v T) {
	b.mu.Lock()
	b.items = append(b.items, v)
	if b.scheduled {
		b.mu.Unlock()
		return
	}
	b.scheduled = true
	b.mu.Unlock()
	b.update(b.flush)
}

func (b *Batch[T]) flush() {
	b.mu.Lock()
	items := b.items
	b.items = nil
	b.scheduled = false
	b.mu.Unlock()
	if len(items) > 0 {
		b.apply(items)
	}
}

// QueueDispatcher is a Dispatcher for tests: Update queues fn until Drain
// runs the queue on the caller's goroutine.
type QueueDispatcher struct {
	mu    sync.Mutex
	queue []func()
	inval int
}

// Update queues fn.
func (q *QueueDispatcher) Update(fn func()) {
	q.mu.Lock()
	q.queue = append(q.queue, fn)
	q.mu.Unlock()
}

// Invalidate counts a redraw request.
func (q *QueueDispatcher) Invalidate() {
	q.mu.Lock()
	q.inval++
	q.mu.Unlock()
}

// Drain runs the queued functions (and those they queue).
func (q *QueueDispatcher) Drain() int {
	n := 0
	for {
		q.mu.Lock()
		fns := q.queue
		q.queue = nil
		q.mu.Unlock()
		if len(fns) == 0 {
			return n
		}
		for _, fn := range fns {
			fn()
			n++
		}
	}
}

// dropHandler is one registered DropHandler.
type dropHandler struct {
	id int
	fn func(paths []string) bool
}

// OnFileDrop registers fn for files dropped on the main window that no
// element took (mygo Window.OnFileDrop, wired by desktopui.Run). Handlers run
// newest first on the UI thread until one returns true (it took the files);
// a handler that is not interested (its page is not shown) returns false.
// The returned function removes it. UI thread only.
func (a *Context) OnFileDrop(fn func(paths []string) bool) (off func()) {
	a.dropSeq++
	h := &dropHandler{id: a.dropSeq, fn: fn}
	a.drops = append(a.drops, h)
	return func() {
		for i, x := range a.drops {
			if x.id == h.id {
				a.drops = append(a.drops[:i], a.drops[i+1:]...)
				return
			}
		}
	}
}

// DropFiles hands dropped files to the handlers (newest first) and reports
// whether one took them. UI thread only.
func (a *Context) DropFiles(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for i := len(a.drops) - 1; i >= 0; i-- {
		if a.drops[i].fn(paths) {
			return true
		}
	}
	return false
}
