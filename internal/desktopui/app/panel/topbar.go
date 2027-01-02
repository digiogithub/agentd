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
// nothing is left.
//
// The shell gives a transparent strip as wide as the display's work area;
// the view draws the shape where the user put it and makes the shape the
// strip's input region (TopBarHost.SetTopBarRegion), so the rest of the strip
// lets the mouse through. Opening, closing and dragging are drawing only:
// the window never moves. A press on the pill (or the open header) that
// moves drags the bar along the edge; its centre is saved as a fraction of
// the strip's width (Settings.TopBarX), snapped to the centre.

// Shape sizes (DIPs); the strip is shell.TopBarH tall (app never imports
// shell).
const (
	barClosedW, barClosedH = 260, 34
	barOpenW, barOpenH     = 540, 480
	// barOpenedAt is the shape height from which the open content is drawn.
	barOpenedAt = 120
	// barSnap is how near the centre (DIPs) a dropped bar snaps to it.
	barSnap = 16
	// barSlop is how far (DIPs) a press moves before it drags the bar.
	barSlop = 4
)

// BarLeft is the left edge of a bar of width w whose centre is at frac of a
// strip of width sw (0 or out of range = the centre), kept inside the strip.
func BarLeft(sw, w, frac float32) float32 {
	if frac <= 0 || frac > 1 {
		frac = 0.5
	}
	return min(max(frac*sw-w/2, 0), max(sw-w, 0))
}

// BarFrac is the fraction saved for a bar of width w whose left edge is at
// left in a strip of width sw: its centre over the width, snapped to 0.5
// within barSnap.
func BarFrac(sw, w, left float32) float32 {
	if sw <= 0 {
		return 0.5
	}
	centre := left + w/2
	if d := centre - sw/2; d <= barSnap && d >= -barSnap {
		return 0.5
	}
	return min(max(centre/sw, 0.001), 1)
}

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
	// drag follows a press on the grip: px is where it was, in the grip;
	// left the bar's left edge while dragging (set = dragging).
	pressing, dragging bool
	px, left           float32
	// dropped: a drag just ended; the element may still report the
	// release as a click, which is ignored.
	dropped bool
	// region is the input region last set (x, y, w, h); sw the strip's
	// width.
	region [4]int
	sw     float32
}

// StartTopBar connects the policy to the live state.
func StartTopBar(a *app.Context) *TopBar {
	b := &TopBar{a: a, v: New(a), known: map[string]bool{}}
	a.Live.OnBoards = append(a.Live.OnBoards, func(_, _ []backend.HostBoard) { b.refresh() })
	a.Live.OnTeams = append(a.Live.OnTeams, func(_, _ []backend.HostTeam) { b.refresh() })
	a.Live.OnSessions = append(a.Live.OnSessions, func(_, _ []backend.Session) { b.refresh() })
	return b
}

// IsOpen reports whether the bar is open (or opening).
func (b *TopBar) IsOpen() bool { return b.open }

// SetOpen opens or closes the bar (animated by Build).
func (b *TopBar) SetOpen(open bool) {
	b.open = open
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

// Build draws the bar: the shape hangs from the top edge of the strip at the
// saved place, closed or open, animated between both, and is made the
// strip's input region. It draws nothing outside the shape.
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
	sw, _ := c.Size()
	b.sw = sw
	root := ui.Column(c).Fill()
	root.Children(func() {
		shape := ui.Column(c.Key("shape"))
		tw, th := float32(barClosedW), float32(barClosedH)
		if b.open {
			tw, th = barOpenW, barOpenH
		}
		w := shape.Spring("w", tw, ui.SpringOptions{Duration: 380 * time.Millisecond, Bounce: 0.18})
		h := shape.Spring("h", th, ui.SpringOptions{Duration: 340 * time.Millisecond, Bounce: 0.15})
		left := BarLeft(sw, w, float32(set.TopBarX))
		if b.dragging {
			b.left = min(max(b.left, 0), max(sw-w, 0))
			left = b.left
		}
		b.setRegion(host, left, w, h)
		r := min(h/2, 18)
		shape.Absolute().Left(left).Top(0).Width(w).Height(h).Clip().Radius(0, 0, r, r).Background(ui.RGB(10, 10, 12)).
			Border(1, ui.RGBA(95, 95, 100, 0.55)).Label(barLabel(n)).Children(func() {
			if b.open && h >= barOpenedAt {
				b.openContent(c, t, bi, n, host, left, w)
				return
			}
			b.pill(c, t, n, left, w)
		})
	})
}

// setRegion makes the shape the strip's input region when it changed.
func (b *TopBar) setRegion(host app.TopBarHost, left, w, h float32) {
	r := [4]int{int(left), 0, int(w + 0.5), int(h + 0.5)}
	if host == nil || r == b.region {
		return
	}
	b.region = r
	host.SetTopBarRegion(r[0], r[1], r[2], r[3])
}

// grip makes e drag the bar along the edge. A press that does not move is
// left to the element, whose Clicked opens or closes the bar (pointer and
// keyboard alike); a drag takes the release, so it is no click. left and w
// are the bar's place this frame.
func (b *TopBar) grip(e ui.Element, left, w float32) {
	e.HandleInput(func(ev ui.InputEvent) bool {
		switch ev.Kind {
		case ui.InputPointerDown:
			if ev.Button == 0 {
				b.pressing, b.dragging, b.dropped, b.px = true, false, false, ev.X
			}
			return false
		case ui.InputPointerMove:
			if !b.pressing {
				return false
			}
			dx := ev.X - b.px
			if !b.dragging && dx*dx < barSlop*barSlop {
				return false
			}
			if !b.dragging {
				b.dragging, b.left = true, left
			}
			// The grip moves with the bar: ev.X is relative to where it
			// is drawn now.
			b.left += dx
			b.a.Invalidate()
			return true
		case ui.InputPointerUp:
			if !b.pressing || ev.Button != 0 {
				return false
			}
			b.pressing = false
			if !b.dragging {
				return false
			}
			b.dragging, b.dropped = false, true
			b.drop(left, w)
			return true
		}
		return false
	})
}

// gripClicked reports a click on the grip that did not end a drag.
func (b *TopBar) gripClicked(e ui.Element) bool {
	if !e.Clicked() {
		return false
	}
	if b.dropped {
		b.dropped = false
		return false
	}
	return true
}

// drop saves where the drag left the bar.
func (b *TopBar) drop(left, w float32) {
	f := BarFrac(b.sw, w, left)
	_ = b.a.Prefs.Update(func(s *app.Settings) { s.TopBarX = float64(f) })
	b.a.Invalidate()
}

func barLabel(n BarCounts) string {
	if n.Total() == 0 {
		return "agentd: nada pendiente"
	}
	return "agentd: " + app.Plural(n.Total(), "cosa espera tu respuesta", "cosas esperan tu respuesta")
}

var barWhite = ui.RGB(245, 245, 247)

func (b *TopBar) pill(c *ui.Context, t *kit.Tokens, n BarCounts, left, w float32) {
	tip := "Abrir la barra"
	if b.open {
		tip = "Cerrar la barra"
	}
	p := ui.ButtonBase(c.Key("pill")).Label(tip).Tooltip(tip+" · arrástrala por el borde superior").Fill().
		Padding(0, 14).Gap(10).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
	b.grip(p, left, w)
	if b.gripClicked(p) {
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

func (b *TopBar) openContent(c *ui.Context, t *kit.Tokens, bi barItems, n BarCounts, host app.TopBarHost, left, w float32) {
	now := b.v.Now()
	ui.Column(c).Fill().AlignItems(ui.Stretch).Children(func() {
		head := ui.ButtonBase(c.Key("head")).Label("Cerrar la barra").Shrink(0).Padding(10, 12, 8, 16).Gap(10).
			AlignItems(ui.Center).Cursor(ui.CursorPointer)
		b.grip(head, left, w)
		if b.gripClicked(head) {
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
