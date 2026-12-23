package agents

import (
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/session"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/egoist/mygo/ui"
)

// Revisar novedades: the agents with something new go by one at a time,
// each with its live chat (pending question or permission answerable, the
// composer to send a prompt), without going back to the list. Same rules as
// the mobile app's review screen (agentd-app 1.34.0); keyboard and mouse
// instead of swipes. Client only: no daemon op of its own (looking at a
// card acks it through the session view, as opening the session does).

// ReviewPath is the review screen.
const ReviewPath = "/agents/revisar"

func init() {
	app.Register(app.Area{
		ID: "review", Path: ReviewPath, Title: "Revisar novedades", Section: app.SectionHidden, Parent: "agents",
		New: func(a *app.Context) app.View { return NewReview(a) },
	})
}

// HasNews reports whether s has something to review: an agentd session not
// exited with unseen output (attention) or waiting for an answer.
func HasNews(s backend.Session) bool {
	return s.Source == backend.SourceAgentd && s.Status != "exited" && (s.Attention || s.Status == "waiting")
}

// ReviewQueue returns the sessions with news: those waiting for an answer
// first, then the most recently updated; the key breaks ties.
func ReviewQueue(ss []backend.Session) []backend.Session {
	var out []backend.Session
	for _, s := range ss {
		if HasNews(s) {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		wi, wj := out[i].Status == "waiting", out[j].Status == "waiting"
		if wi != wj {
			return wi
		}
		if !out[i].Updated.Equal(out[j].Updated) {
			return out[i].Updated.After(out[j].Updated)
		}
		return out[i].Key() < out[j].Key()
	})
	return out
}

// reviewNames is the card's summary: "a", "a y b", "a, b y N más".
func reviewNames(q []backend.Session) string {
	switch len(q) {
	case 0:
		return ""
	case 1:
		return app.SessionTitle(q[0])
	case 2:
		return app.SessionTitle(q[0]) + " y " + app.SessionTitle(q[1])
	}
	return app.SessionTitle(q[0]) + ", " + app.SessionTitle(q[1]) + " y " + strconv.Itoa(len(q)-2) + " más"
}

// reviewCard is the Agentes list entry "Revisar novedades · N" (none at 0).
func (v *View) reviewCard(c *ui.Context, t *kit.Tokens) {
	q := ReviewQueue(v.a.Live.Sessions)
	if len(q) == 0 || v.sel.on {
		return
	}
	b := ui.ButtonBase(c.Key("review")).Label("Revisar novedades · "+itoa(len(q))).Row().Gap(10).Padding(10, 14).Radius(14).
		Background(t.AccentBg).Border(1, t.Accent).AlignItems(ui.Center).Cursor(ui.CursorPointer).Tooltip("Revisar uno a uno los agentes con novedades")
	b.Children(func() {
		kit.Icon(c, kit.IconEye).FontSize(16).TextColor(t.Accent)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, "Revisar novedades · "+itoa(len(q))).FontSize(14).FontWeight(600).TextColor(t.Accent)
			ui.Text(c, reviewNames(q)).FontSize(12).TextColor(t.Secondary).SingleLine().Ellipsis("…")
		})
		kit.Icon(c, kit.IconChevronR).FontSize(16).TextColor(t.Accent)
	})
	if b.Clicked() {
		v.a.Navigate(ReviewPath + "?n=" + strconv.FormatInt(v.Now().UnixNano(), 10))
	}
}

// Review is the review screen (UI thread only).
type Review struct {
	a *app.Context
	// run identifies the review started from the card (route query n): a
	// new one rebuilds the queue.
	run     string
	started bool
	// queue holds session keys; it only grows while the review is open.
	queue  []string
	idx    int
	seen   map[string]bool
	detail *session.View
	Now    func() time.Time
}

// NewReview returns the review screen.
func NewReview(a *app.Context) *Review {
	return &Review{a: a, seen: map[string]bool{}, Now: time.Now}
}

// Close stops the shown session.
func (r *Review) Close() {
	if r.detail != nil {
		r.detail.Close()
		r.detail = nil
	}
}

// Queue returns the review's session keys and the current index (tests).
func (r *Review) Queue() ([]string, int) { return r.queue, r.idx }

func (r *Review) start(run string) {
	r.Close()
	r.run, r.started, r.queue, r.idx, r.seen = run, true, nil, 0, map[string]bool{}
}

// grow appends the sessions with news that are not in the queue yet; the
// indexes of the others never change.
func (r *Review) grow() {
	in := map[string]bool{}
	for _, k := range r.queue {
		in[k] = true
	}
	for _, s := range ReviewQueue(r.a.Live.Sessions) {
		if !in[s.Key()] {
			r.queue = append(r.queue, s.Key())
		}
	}
}

func (r *Review) step(d int) {
	n := r.idx + d
	if n < 0 || n > len(r.queue) {
		return
	}
	r.idx = n
}

func (r *Review) leave() { r.Close(); r.a.Navigate("/agents") }

func (r *Review) openSession() {
	if r.idx >= len(r.queue) {
		return
	}
	if s, ok := r.a.Live.Session(r.queue[r.idx]); ok {
		r.Close()
		r.a.Navigate(app.SessionPath(s))
	}
}

// Build shows the screen.
func (r *Review) Build(c *ui.Context, rt *ui.Route) {
	t := kit.Current()
	run := ""
	if rt != nil {
		run = rt.Query("n")
	}
	if run != r.run || !r.started {
		r.start(run)
	}
	r.grow()
	w, _ := c.Size()
	wide := w >= WideWidth
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		if wide && len(r.queue) > 0 {
			r.side(c, t)
		}
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			r.header(c, t)
			r.body(c, t)
		})
	})
}

// WindowShortcuts registers the review's keys while it shows.
func (r *Review) WindowShortcuts(c *ui.Context, path string) {
	if path != ReviewPath {
		return
	}
	next, prev := func() { r.step(1) }, func() { r.step(-1) }
	// Plain keys reach here only when no text field takes them (the
	// composer keeps its letters and arrows); Alt+arrows also while typing
	// (outside macOS, where they move by words).
	c.OnShortcut(0, ui.KeyJ, next)
	c.OnShortcut(0, ui.KeyRight, next)
	c.OnShortcut(0, ui.KeyK, prev)
	c.OnShortcut(0, ui.KeyLeft, prev)
	if runtime.GOOS != "darwin" {
		c.OnShortcut(ui.Alt, ui.KeyRight, next)
		c.OnShortcut(ui.Alt, ui.KeyLeft, prev)
	}
	c.OnShortcut(0, ui.KeyEnter, r.openSession)
	c.OnShortcut(0, ui.KeyEscape, r.leave)
}

// side is the queue column of wide windows: a click jumps to that agent.
func (r *Review) side(c *ui.Context, t *kit.Tokens) {
	ui.Scroll(c.Key("review-queue")).Width(250).Shrink(0).MinHeight(0).Padding(12, 10, 16, 10).Gap(4).
		BorderWidth(0, 1, 0, 0).BorderColor(t.Divider).Children(func() {
		kit.SectionLabel(c, "COLA · "+itoa(len(r.queue)), t.Muted).Padding(4, 6, 6, 6)
		for i, k := range r.queue {
			s, ok := r.a.Live.Session(k)
			name, status := k, "exited"
			if ok {
				name, status = app.SessionTitle(s), s.Status
			}
			cur := i == r.idx
			ic := c.Key("q:" + k)
			b := ui.ButtonBase(ic).Label(name).Row().Gap(8).Padding(8, 10).Radius(10).AlignItems(ui.Center).Cursor(ui.CursorPointer)
			if cur {
				b.Background(t.AccentBg)
			} else if b.Hovered() {
				b.Background(t.Raised)
			}
			b.Children(func() {
				mark, color := kit.IconChevronR, t.Accent
				if !cur {
					mark, color = "", t.Muted
					if r.seen[k] {
						mark = kit.IconCheck
					}
				}
				ui.Box(ic).Width(16).Shrink(0).Children(func() {
					if mark != "" {
						kit.Icon(ic, mark).FontSize(14).TextColor(color)
					}
				})
				ui.Column(ic).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
					tx := ui.Text(ic, name).FontSize(13).SingleLine().Ellipsis("…")
					if cur {
						tx.FontWeight(600)
					} else if r.seen[k] {
						tx.TextColor(t.Muted)
					}
					ui.Text(ic, kit.StatusLabel(status)).FontSize(11).TextColor(t.Muted).SingleLine()
				})
			})
			if b.Clicked() {
				r.idx = i
			}
		}
	})
}

func (r *Review) header(c *ui.Context, t *kit.Tokens) {
	n := len(r.queue)
	sub := ""
	var s backend.Session
	ok := false
	if r.idx < n {
		s, ok = r.a.Live.Session(r.queue[r.idx])
		parts := []string{itoa(r.idx+1) + " de " + itoa(n)}
		if ok {
			if h := r.a.Live.HostName(s.HostID); h != "" {
				parts = append(parts, h)
			}
			if s.Project != "" {
				parts = append(parts, s.Project)
			}
			if rel := app.RelativeTime(s.Updated, r.Now()); rel != "" {
				parts = append(parts, rel)
			}
		}
		sub = strings.Join(parts, " · ")
	}
	ui.Column(c).Shrink(0).Padding(12, 20, 10, 16).Gap(10).BorderWidth(0, 0, 1, 0).BorderColor(t.Divider).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if kit.IconButton(c.Key("close"), kit.IconClose, "Cerrar revisión (Esc)").Clicked() {
				r.leave()
			}
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, "Revisar novedades").FontSize(16).FontWeight(600).SingleLine().Level(1)
				if sub != "" {
					ui.Text(c, sub).FontSize(12).TextColor(t.Muted).SingleLine().Ellipsis("…")
				}
			})
			if ok {
				kit.StatusPill(c, s.Status)
			}
			ui.Text(c, "J/K o ←/→ · Enter abre · Esc cierra").FontSize(11).TextColor(t.Muted).SingleLine()
			if kit.Button(c.Key("prev"), kit.ButtonOpts{Variant: kit.Outline, Icon: kit.IconChevronL, Label: "Anterior", Height: 34, Round: true, FontSize: 12,
				Disabled: r.idx == 0, Tooltip: "Agente anterior (K, ←)"}).Clicked() {
				r.step(-1)
			}
			if r.idx < n {
				if ok && kit.Button(c.Key("open"), kit.ButtonOpts{Variant: kit.Surface, Label: "Abrir sesión", Height: 34, Round: true, FontSize: 12,
					Tooltip: "Abrir la sesión completa (Enter)"}).Clicked() {
					r.openSession()
				}
				if kit.Button(c.Key("next"), kit.ButtonOpts{Variant: kit.Primary, Label: "Siguiente", Height: 34, Round: true, FontSize: 12,
					Tooltip: "Agente siguiente (J, →)"}).Clicked() {
					r.step(1)
				}
			}
		})
		if n > 0 {
			ui.Row(c).Gap(3).Height(4).Children(func() {
				for i, k := range r.queue {
					col := t.Border
					switch {
					case i == r.idx:
						col = t.Accent
					case r.seen[k]:
						col = t.AccentBg
					}
					ui.Box(c.Key("seg:" + k)).Grow(1).Height(4).Radius(2).Background(col)
				}
			})
		}
	})
}

func (r *Review) body(c *ui.Context, t *kit.Tokens) {
	if r.idx >= len(r.queue) {
		r.Close()
		ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(14).Children(func() {
			title := "Al día"
			desc := "Has revisado todos los agentes con novedades."
			if len(r.queue) == 0 {
				desc = "Ningún agente tiene novedades."
			}
			kit.EmptyState(c, kit.IconCheck, title, desc).Grow(0)
			if kit.Button(c.Key("back"), kit.ButtonOpts{Variant: kit.Primary, Label: "Volver a Agentes", Height: 38, Round: true}).Clicked() {
				r.leave()
			}
		})
		return
	}
	key := r.queue[r.idx]
	r.seen[key] = true
	s, ok := r.a.Live.Session(key)
	if !ok {
		r.Close()
		kit.EmptyState(c, kit.IconError, "Esta sesión ya no está", "Puede haber terminado o haberse eliminado. Pasa a la siguiente.")
		return
	}
	if r.detail == nil || r.detail.Key() != key {
		r.Close()
		r.detail = session.New(r.a, s)
	}
	r.detail.Build(c.Key("review:"+key), s, nil)
}
