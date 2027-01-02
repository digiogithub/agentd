package panel

import (
	"strconv"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/egoist/mygo/ui"
)

// The top bar (Settings.TopBar, off by default): a notch-like window hanging
// from the top edge of the primary display. Closed it is a pill with the
// counts of what waits for the user; a click opens it into a panel with the
// Panel's "Necesita tu atención" cards (questions, waiting menus, blocked
// tasks, team asks and messages, group and access requests, approvals). It
// replaces the questions orb: while it is on, the orb never shows.
//
// It opens by itself when something new arrives (not from a muted session)
// and the main window does not have the focus, and closes by itself when
// nothing is left. The user drags it along the top edge (the shell moves the
// window and saves the place, Settings.TopBarX).

// Shape sizes drawn inside the window (the window has the open size while
// the shape is open or animating); the same as shell.TopBarClosedW/H and
// shell.TopBarOpenW/H (app never imports shell).
const (
	barClosedW, barClosedH = 260, 34
	barOpenW, barOpenH     = 540, 480
	// barOpenedAt is the shape height from which the open content is drawn.
	barOpenedAt = 120
)

// BarCounts are the numbers of the closed pill.
type BarCounts struct {
	// Waiting = questions, waiting menus, team asks and messages, group and
	// access requests: something to answer.
	Waiting int
	// Blocked = blocked tasks.
	Blocked int
	// Approvals = typed approvals (answered on the phone).
	Approvals int
	// Working = agentd sessions working now.
	Working int
}

// Total is what waits for the user.
func (b BarCounts) Total() int { return b.Waiting + b.Blocked + b.Approvals }

// barItems is what the open bar lists, every host.
type barItems struct {
	items  []Item
	asks   []AskItem
	reqs   []GroupRequestItem
	access []app.AccessRequest
	tmsgs  []TeamMessageItem
	apprs  []ApprovalItem
}

func collectBar(l *app.Live) barItems {
	return barItems{items: Collect(l, "").Items, asks: AskItems(l, ""), reqs: GroupRequestItems(l, ""),
		access: app.AccessRequests(l, ""), tmsgs: TeamMessageItems(l, ""), apprs: ApprovalItems(l, "")}
}

func (b barItems) counts(l *app.Live) BarCounts {
	var n BarCounts
	for _, it := range b.items {
		if it.Kind == ItemBlocked {
			n.Blocked++
		} else {
			n.Waiting++
		}
	}
	n.Waiting += len(b.asks) + len(b.reqs) + len(b.access) + len(b.tmsgs)
	n.Approvals = len(b.apprs)
	for _, s := range l.Sessions {
		if s.Source == backend.SourceAgentd && s.Status == "working" {
			n.Working++
		}
	}
	return n
}

// keys identifies every listed entry; muted reports entries of muted
// sessions, which never open the bar by themselves.
func (b barItems) keys(muted func(sessionKey string) bool) (all map[string]bool, quiet map[string]bool) {
	all, quiet = map[string]bool{}, map[string]bool{}
	for _, it := range b.items {
		all[it.Key()] = true
		if muted(it.Agent.Session.Key()) {
			quiet[it.Key()] = true
		}
	}
	for _, it := range b.asks {
		all[it.Key()] = true
	}
	for _, it := range b.reqs {
		all[it.Key()] = true
	}
	for _, r := range b.access {
		all[r.Key()] = true
	}
	for _, it := range b.tmsgs {
		all[it.Key()] = true
	}
	for _, it := range b.apprs {
		all[it.Key()] = true
	}
	return all, quiet
}

// BarCountsOf returns the pill's counts for the live state.
func BarCountsOf(l *app.Live) BarCounts { return collectBar(l).counts(l) }

// TopBar is the top bar's policy and view (UI thread only).
type TopBar struct {
	a *app.Context
	v *View // the Panel's cards, with their own drafts and busy state
	// open is the state the shape goes to; the window is shrunk once the
	// closing animation rests.
	open  bool
	known map[string]bool
	ready bool
	last  int
	// clicked is a click seen by the input handler, acted on in the next
	// frame.
	clicked bool
}

// StartTopBar connects the policy to the live state.
func StartTopBar(a *app.Context) *TopBar {
	b := &TopBar{a: a, v: New(a), known: map[string]bool{}}
	a.Live.OnBoards = append(a.Live.OnBoards, func(_, _ []backend.HostBoard) { b.refresh() })
	a.Live.OnTeams = append(a.Live.OnTeams, func(_, _ []backend.HostTeam) { b.refresh() })
	a.Live.OnSessions = append(a.Live.OnSessions, func(_, _ []backend.Session) { b.refresh() })
	return b
}

// Frac is the saved horizontal place (0 = the centre).
func (b *TopBar) Frac() float64 { return b.a.Prefs.Get().TopBarX }

// Moved saves where the user dragged the bar.
func (b *TopBar) Moved(f float64) {
	_ = b.a.Prefs.Update(func(s *app.Settings) { s.TopBarX = f })
}

// IsOpen reports whether the bar is open (or opening).
func (b *TopBar) IsOpen() bool { return b.open }

// SetOpen opens or closes the bar. Opening grows the window at once; closing
// lets the shape shrink first (Build shrinks the window when it rests).
func (b *TopBar) SetOpen(open bool) {
	b.open = open
	if h, ok := b.a.ShellHost().(app.TopBarHost); ok && open {
		h.SetTopBarOpen(true)
	}
	b.a.Invalidate()
}

func (b *TopBar) refresh() {
	a := b.a
	set := a.Prefs.Get()
	bi := collectBar(a.Live)
	now := time.Now()
	keys, quiet := bi.keys(func(k string) bool { return set.IsMuted(k, now) })
	n := len(keys)
	fresh := false
	for k := range keys {
		if !b.known[k] && !quiet[k] {
			fresh = true
		}
	}
	// The first data only sets the baseline: what is open when the app
	// starts opens nothing.
	first := !b.ready
	b.ready = a.Live.BoardsLoaded
	b.known = keys
	defer func() { b.last = n }()
	h, ok := a.ShellHost().(app.TopBarHost)
	if first || !ok || !set.TopBar || !h.TopBarVisible() {
		return
	}
	switch {
	case n == 0 && b.last > 0 && b.open:
		b.SetOpen(false)
	case fresh && !b.open && !a.ShellHost().Focused():
		b.SetOpen(true)
	}
}

// Build draws the bar: the shape hangs from the top edge, centred in the
// window, closed or open, animated between both. It draws no background
// outside the shape, the window is transparent.
func (b *TopBar) Build(c *ui.Context) {
	a := b.a
	set := a.Prefs.Get()
	t := kit.Apply(c, set.Theme, set.DarkScheme, set.LightScheme)
	a.Toasts.Flush(c)
	host, _ := a.ShellHost().(app.TopBarHost)
	bi := collectBar(a.Live)
	n := bi.counts(a.Live)
	if b.clicked {
		b.clicked = false
		b.SetOpen(!b.open)
	}
	if b.open {
		c.OnShortcut(0, ui.KeyEscape, func() { b.SetOpen(false) })
	}
	ui.Row(c).Fill().Justify(ui.Center).AlignItems(ui.Start).Children(func() {
		shape := ui.Column(c.Key("shape"))
		tw, th := float32(barClosedW), float32(barClosedH)
		if b.open {
			tw, th = barOpenW, barOpenH
		}
		w := shape.Spring("w", tw, ui.SpringOptions{Duration: 380 * time.Millisecond, Bounce: 0.18})
		h := shape.Spring("h", th, ui.SpringOptions{Duration: 340 * time.Millisecond, Bounce: 0.15})
		if !b.open && host != nil && host.TopBarOpen() && shape.Settled("w") && shape.Settled("h") {
			host.SetTopBarOpen(false)
		}
		r := min(h/2, 18)
		shape.Width(w).Height(h).Shrink(0).Clip().Radius(0, 0, r, r).Background(ui.RGB(10, 10, 12)).
			Border(1, ui.RGBA(95, 95, 100, 0.55)).Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, 0.35)).
			Label(barLabel(n)).Children(func() {
			if b.open && h >= barOpenedAt {
				b.openContent(c, t, bi, n, host)
				return
			}
			b.pill(c, t, n, host)
		})
	})
}

func barLabel(n BarCounts) string {
	if n.Total() == 0 {
		return "agentd: nada pendiente"
	}
	return "agentd: " + app.Plural(n.Total(), "cosa espera tu respuesta", "cosas esperan tu respuesta")
}

// grip is the part of the bar that drags it and opens or closes it.
func (b *TopBar) grip(e ui.Element, host app.TopBarHost) {
	if host == nil {
		return
	}
	e.HandleInput(func(ev ui.InputEvent) bool {
		took, click := host.TopBarInput(ev)
		if click {
			b.clicked = true
			b.a.Invalidate()
		}
		return took
	})
}

var barWhite = ui.RGB(245, 245, 247)

func (b *TopBar) pill(c *ui.Context, t *kit.Tokens, n BarCounts, host app.TopBarHost) {
	tip := "Abrir la barra"
	if b.open {
		tip = "Cerrar la barra"
	}
	p := ui.ButtonBase(c.Key("pill")).Label(tip).Tooltip(tip+" · arrástrala por el borde superior").Fill().
		Padding(0, 14).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
	b.grip(p, host)
	if p.Clicked() {
		b.clicked = true
	}
	p.Children(func() {
		kit.Icon(c, kit.IconOrb).FontSize(18)
		if n.Total() == 0 {
			label := "agentd"
			if n.Working > 0 {
				barDot(c, t.Working, n.Working, "trabajando")
				label = "trabajando"
			}
			ui.Text(c, label).FontSize(12.5).TextColor(ui.RGBA(245, 245, 247, 0.65)).SingleLine()
			return
		}
		if n.Waiting > 0 {
			barDot(c, t.Waiting, n.Waiting, "esperan tu respuesta")
		}
		if n.Blocked > 0 {
			barDot(c, t.Danger, n.Blocked, "bloqueadas")
		}
		if n.Approvals > 0 {
			barDot(c, t.Accent, n.Approvals, "aprobaciones")
		}
		if n.Working > 0 {
			barDot(c, t.Working, n.Working, "trabajando")
		}
	})
}

// barDot is one count of the pill: a coloured dot and the number.
func barDot(c *ui.Context, color ui.Color, n int, what string) {
	ui.Row(c.Key("dot:" + what)).Gap(5).AlignItems(ui.Center).Label(strconv.Itoa(n) + " " + what).Tooltip(strconv.Itoa(n) + " " + what).Children(func() {
		ui.Row(c).Size(8, 8).Radius(4).Background(color)
		ui.Text(c, strconv.Itoa(n)).FontSize(13).FontWeight(650).TextColor(barWhite)
	})
}

func (b *TopBar) openContent(c *ui.Context, t *kit.Tokens, bi barItems, n BarCounts, host app.TopBarHost) {
	now := b.v.Now()
	ui.Column(c).Fill().AlignItems(ui.Stretch).Children(func() {
		head := ui.ButtonBase(c.Key("head")).Label("Cerrar la barra").Shrink(0).Padding(10, 12, 8, 16).Gap(10).
			AlignItems(ui.Center).Cursor(ui.CursorPointer)
		b.grip(head, host)
		if head.Clicked() {
			b.clicked = true
		}
		head.Children(func() {
			kit.Icon(c, kit.IconOrb).FontSize(20)
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, "Necesita tu atención").FontSize(14.5).FontWeight(600).TextColor(barWhite).SingleLine()
				sub := "Nada pendiente"
				if n.Total() > 0 {
					sub = app.Plural(n.Total(), "cosa espera", "cosas esperan")
				}
				if n.Working > 0 {
					sub += " · " + strconv.Itoa(n.Working) + " trabajando"
				}
				ui.Text(c, sub).FontSize(12).TextColor(ui.RGBA(245, 245, 247, 0.6)).SingleLine()
			})
			if kit.Button(c.Key("main"), kit.ButtonOpts{Variant: kit.Surface, Label: "Abrir agentd", Height: 30}).Clicked() && host != nil {
				host.Show()
			}
			if kit.Button(c.Key("close"), kit.ButtonOpts{Variant: kit.Surface, Icon: kit.IconChevronUp, Tooltip: "Cerrar", Aria: "Cerrar la barra", Height: 30, Round: true}).Clicked() {
				b.SetOpen(false)
			}
		})
		ui.Scroll(c.Key("body")).Grow(1).MinHeight(0).Padding(4, 12, 12, 12).Radius(0, 0, 16, 16).Background(t.Bg).Children(func() {
			ui.Column(c).Gap(10).FillWidth().Padding(8, 0, 0, 0).Children(func() {
				if n.Total() == 0 {
					kit.EmptyState(c, kit.IconCheck, "Nada pendiente", "Ningún agente espera tu respuesta.")
					return
				}
				for _, it := range bi.asks {
					b.v.askCard(c.Key(it.Key()), t, it, now)
				}
				for _, it := range bi.tmsgs {
					b.v.teamMessageCard(c.Key(it.Key()), t, it, now)
				}
				for _, it := range bi.apprs {
					b.v.approvalCard(c.Key(it.Key()), t, it, now)
				}
				for _, it := range bi.reqs {
					b.v.groupRequestCard(c.Key(it.Key()), t, it, now)
				}
				for _, r := range bi.access {
					b.v.accessRequestCard(c.Key(r.Key()), t, r, now)
				}
				views := 0
				for _, it := range bi.items {
					b.v.item(c.Key(it.Key()), t, it, now, &views)
				}
			})
		})
	})
}
