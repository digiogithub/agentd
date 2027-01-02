package panel

import (
	"strconv"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/egoist/mygo/ui"
)

// The Preguntas window: a second OS window, opened from the tray icon, with
// only the decisions waiting for the user: the open mailbox questions of the
// agents (kind question) and the team asks waiting for a decision. Blocked
// tasks and waiting menus stay in the Panel. Each question is the Panel's own
// card (answer = op reply), stacked, so answering one removes it and the next
// stays visible.

// Questions are the open mailbox questions of every host (Panel items of
// kind ItemQuestion, oldest first) and the team asks waiting for me.
func Questions(l *app.Live) ([]Item, []AskItem, []TeamMessageItem) {
	var qs []Item
	for _, it := range Collect(l, "").Items {
		if it.Kind == ItemQuestion {
			qs = append(qs, it)
		}
	}
	return qs, AskItems(l, ""), TeamMessageItems(l, "")
}

// QuestionCount is how many decisions the Preguntas window lists.
func QuestionCount(l *app.Live) int {
	qs, asks, msgs := Questions(l)
	return len(qs) + len(asks) + len(msgs)
}

// QuestionsView is the content of the Preguntas window (UI thread only).
type QuestionsView struct {
	a *app.Context
	v *View // the Panel's cards, with their own drafts and busy state
}

// NewQuestionsView returns the window content.
func NewQuestionsView(a *app.Context) *QuestionsView { return &QuestionsView{a: a, v: New(a)} }

// Build draws the window: a header with the pin and the stacked cards. It
// applies the app theme itself, being the view of a window of its own.
func (q *QuestionsView) Build(c *ui.Context) {
	a := q.a
	set := a.Prefs.Get()
	t := kit.Apply(c, set.Theme, set.DarkScheme, set.LightScheme)
	a.Toasts.Flush(c)
	qs, asks, msgs := Questions(a.Live)
	now := q.v.Now()
	host, _ := a.ShellHost().(app.QuestionsHost)
	ui.Column(c).Fill().AlignItems(ui.Stretch).Background(t.Bg).Children(func() {
		ui.Row(c).Shrink(0).Padding(14, 16, 10, 16).Gap(10).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(t.Divider).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "Preguntas").FontSize(16).FontWeight(600).Level(1)
				sub := "Nada pendiente"
				if n := len(qs) + len(asks) + len(msgs); n > 0 {
					sub = app.Plural(n, "decisión pendiente", "decisiones pendientes")
				}
				ui.Text(c, sub).FontSize(12).TextColor(t.Muted)
			})
			variant, tip := kit.Surface, "Fijar encima de las demás ventanas"
			if set.QuestionsPinned {
				variant, tip = kit.Primary, "Desfijar: cierra esta ventana"
			}
			if kit.Button(c.Key("pin"), kit.ButtonOpts{Variant: variant, Icon: kit.IconPin, Tooltip: tip, Aria: tip, Height: 36, Round: true}).Clicked() {
				q.togglePin(host, set.QuestionsPinned)
			}
		})
		ui.Scroll(c.Key("body")).Grow(1).MinHeight(0).Padding(12, 14, 14, 14).Children(func() {
			ui.Column(c).Gap(12).FillWidth().Children(func() {
				if len(qs)+len(asks)+len(msgs) == 0 {
					kit.EmptyState(c, kit.IconCheck, "Sin preguntas pendientes", "Cuando un agente te pregunte algo aparecerá aquí.")
					return
				}
				views := 0
				for _, it := range qs {
					q.v.questionCard(c.Key(it.Key()), t, it, now, &views)
				}
				for _, it := range asks {
					q.v.askCard(c.Key(it.Key()), t, it, now)
				}
				for _, it := range msgs {
					q.v.teamMessageCard(c.Key(it.Key()), t, it, now)
				}
			})
		})
	})
}

// togglePin pins the window on top, or unpins it, which closes it.
func (q *QuestionsView) togglePin(host app.QuestionsHost, pinned bool) {
	if err := q.a.Prefs.Update(func(s *app.Settings) { s.QuestionsPinned = !pinned }); err != nil {
		q.a.Toasts.Error("No se pudieron guardar los ajustes", err.Error())
	}
	if host == nil {
		return
	}
	if pinned {
		host.HideOrb()
		host.HideQuestions()
		return
	}
	host.SetQuestionsOnTop(true)
}

// QuestionsWindow decides when the questions orb shows: when a question newly
// arrives, the Preguntas window is closed and the app is not in the
// foreground, a small orb with the count appears in the screen corner (only
// while pinned, the default); clicking it opens the window beside it. The
// orb stays while questions remain (the user can dismiss it until the next
// new one) and goes away, with the window, when the last one is answered.
// Unpinning disables the orb. A question of a muted session does not raise
// it.
type QuestionsWindow struct {
	a     *app.Context
	known map[string]bool
	ready bool
	last  int
	// dismissed hides the orb until the next new question.
	dismissed bool
	// orbClicked is a click on the orb seen by its input handler, acted on
	// in the next frame (main thread only).
	orbClicked bool
}

// StartQuestionsWindow connects the policy to the live boards and teams.
func StartQuestionsWindow(a *app.Context) *QuestionsWindow {
	w := &QuestionsWindow{a: a, known: map[string]bool{}}
	a.Live.OnBoards = append(a.Live.OnBoards, func(_, _ []backend.HostBoard) { w.refresh() })
	a.Live.OnTeams = append(a.Live.OnTeams, func(_, _ []backend.HostTeam) { w.refresh() })
	return w
}

// Dismiss hides the orb until the next new question.
func (w *QuestionsWindow) Dismiss() {
	w.dismissed = true
	if h, ok := w.a.ShellHost().(app.QuestionsHost); ok {
		h.HideOrb()
	}
}

// OrbPos is the saved orb position (ok false = the corner).
func (w *QuestionsWindow) OrbPos() (x, y int, ok bool) {
	s := w.a.Prefs.Get()
	return s.OrbX, s.OrbY, s.OrbMoved
}

// OrbMoved saves where the user dragged the orb.
func (w *QuestionsWindow) OrbMoved(x, y int) {
	_ = w.a.Prefs.Update(func(s *app.Settings) { s.OrbMoved, s.OrbX, s.OrbY = true, x, y })
}

// BuildOrb draws the orb: the app icon as a glowing sphere with the count
// of pending questions. A click opens the Preguntas window next to it, the
// context menu hides it. It draws no background, the window is transparent.
func (w *QuestionsWindow) BuildOrb(c *ui.Context) {
	a := w.a
	set := a.Prefs.Get()
	t := kit.Apply(c, set.Theme, set.DarkScheme, set.LightScheme)
	n := QuestionCount(a.Live)
	host, _ := a.ShellHost().(app.QuestionsHost)
	ui.Row(c).Fill().AlignItems(ui.Center).Justify(ui.Center).Children(func() {
		orb := ui.ButtonBase(c.Key("orb")).Label(app.Plural(n, "pregunta pendiente", "preguntas pendientes")).
			Tooltip("Preguntas pendientes").Size(48, 48).Radius(24).AlignItems(ui.Center).Justify(ui.Center).
			Cursor(ui.CursorPointer).Gradient(t.AccentLight, t.Accent, 135).Border(1, t.AccentLight).
			Shadow(0, 0, 14, 2, t.Accent.Alpha(0.55)).TextColor(t.OnAccent).
			ContextMenu(func(m *ui.Menu) {
				if m.Item("Ocultar").Chosen() {
					w.Dismiss()
				}
			})
		orb.Children(func() {
			kit.Icon(c, kit.IconOrb).FontSize(28)
			if n > 0 {
				ui.Row(c).Absolute().Top(-4).Right(-4).MinWidth(20).Height(20).Padding(0, 5).Radius(10).Background(t.Waiting).
					Border(2, t.Bg).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c, strconv.Itoa(n)).FontSize(11).FontWeight(700).TextColor(t.OnWaiting)
				})
			}
		})
		if host != nil {
			// A press that moves drags the orb (the shell moves the window
			// and saves the place); one released in place opens the window.
			orb.HandleInput(func(ev ui.InputEvent) bool {
				took, click := host.OrbInput(ev)
				if click {
					w.orbClicked = true
				}
				return took
			})
		}
		if (orb.Clicked() || w.orbClicked) && host != nil {
			w.orbClicked = false
			host.ShowQuestionsAtOrb(set.QuestionsPinned)
		}
	})
}

func (w *QuestionsWindow) refresh() {
	a := w.a
	host, ok := a.ShellHost().(app.QuestionsHost)
	if !ok {
		return
	}
	qs, asks, msgs := Questions(a.Live)
	n := len(qs) + len(asks) + len(msgs)
	host.SetQuestionCount(n)
	keys := map[string]bool{}
	var fresh bool
	set := a.Prefs.Get()
	now := time.Now()
	for _, it := range qs {
		keys[it.Key()] = true
		if !w.known[it.Key()] && !set.IsMuted(it.Agent.Session.Key(), now) {
			fresh = true
		}
	}
	for _, it := range asks {
		keys[it.Key()] = true
		if !w.known[it.Key()] {
			fresh = true
		}
	}
	for _, it := range msgs {
		keys[it.Key()] = true
		if !w.known[it.Key()] {
			fresh = true
		}
	}
	// The first data only sets the baseline: questions already open when the
	// app starts raise nothing.
	first := !w.ready
	w.ready = a.Live.BoardsLoaded
	w.known = keys
	defer func() { w.last = n }()
	if first {
		return
	}
	if fresh {
		w.dismissed = false
	}
	if set.TopBar {
		// The top bar replaces the orb.
		host.HideOrb()
		return
	}
	switch {
	case n == 0:
		w.dismissed = false
		host.HideOrb()
		if w.last > 0 && host.QuestionsVisible() {
			host.HideQuestions()
		}
	case !set.QuestionsPinned || w.dismissed:
		host.HideOrb()
	case fresh && !host.QuestionsVisible() && !a.ShellHost().Focused():
		host.ShowOrb()
	}
}
