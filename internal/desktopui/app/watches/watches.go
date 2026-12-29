// Package watches is the Suscripciones area: the sources agentd-watch reads
// on each host, the proposals waiting for the user's approval and the agents
// subscribed (contract docs/design/api/watch.md). Client only.
package watches

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
)

// Path is the area's route.
const Path = "/watch"

// Refresh is how often the counters are read again while the page is open
// (states arrive by event).
const Refresh = 10 * time.Second

func init() {
	app.Register(app.Area{
		ID: "watch", Path: Path, Title: "Suscripciones", Icon: kit.IconWatch, Section: app.SectionMain, Order: 3,
		Visible: func(a *app.Context) bool { return len(Hosts(a.Live)) > 0 },
		Badge:   func(a *app.Context) int { return Pending(a.Live) },
		New:     func(a *app.Context) app.View { return New(a) },
	})
}

// Hosts are the boards of the hosts whose daemon serves subscriptions.
func Hosts(l *app.Live) []backend.HostBoard {
	var out []backend.HostBoard
	for _, b := range l.Boards {
		if b.Watch != nil {
			out = append(out, b)
		}
	}
	return out
}

// Pending counts the proposals waiting for the user on every host.
func Pending(l *app.Live) int {
	n := 0
	for _, b := range l.Boards {
		n += len(b.Watch.Pending())
	}
	return n
}

// View is the area state (UI thread only).
type View struct {
	a         *app.Context
	hostID    string
	refreshed map[string]time.Time
	busy      map[string]bool
	review    reviewDialog
	subscribe subscribeDialog
	confirm   confirmDialog
	create    createDialog
	// Now is the clock of relative times (tests).
	Now func() time.Time
}

// New returns the area.
func New(a *app.Context) *View {
	return &View{a: a, refreshed: map[string]time.Time{}, busy: map[string]bool{}, Now: time.Now}
}

// errText explains an error of op watch.
func errText(err error) string {
	switch proto.CodeOf(err) {
	case proto.CodeConflict, proto.CodeInvalid, proto.CodeNotFound, proto.CodeNotReady, proto.CodeBusy, proto.CodeExists, proto.CodeInternal:
		return strings.TrimPrefix(err.Error(), "watch: ")
	}
	return app.ErrorText(err)
}

// call runs an action in the background; done gets its result on the UI
// thread, after key is free again.
func (v *View) call(key string, args proto.WatchArgs, done func(proto.WatchResult, error)) {
	if v.busy[key] {
		return
	}
	v.busy[key] = true
	a, host := v.a, v.hostID
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		r, err := a.Backend.Watch(ctx, host, args)
		a.Update(func() {
			delete(v.busy, key)
			done(r, err)
		})
	})
}

// act is call with toasts.
func (v *View) act(key string, args proto.WatchArgs, ok, failed string) {
	v.call(key, args, func(_ proto.WatchResult, err error) {
		if err != nil {
			v.a.Toasts.Error(failed, errText(err))
			return
		}
		v.a.Toasts.Success(ok)
	})
}

// Build shows the page.
func (v *View) Build(c *ui.Context, _ *ui.Route) {
	t := kit.Current()
	hosts := Hosts(v.a.Live)
	i := slices.IndexFunc(hosts, func(b backend.HostBoard) bool { return b.HostID == v.hostID })
	if i < 0 && len(hosts) > 0 {
		i = 0
		for j, b := range hosts { // a host with something to decide first
			if len(b.Watch.Pending()) > 0 {
				i = j
				break
			}
		}
		v.hostID = hosts[i].HostID
	}
	name := v.a.Live.HostName(v.hostID)
	var w *backend.HostWatch
	if i >= 0 {
		w = hosts[i].Watch
		if time.Since(v.refreshed[v.hostID]) > Refresh {
			v.refreshed[v.hostID] = time.Now()
			v.a.Backend.WatchRefresh(v.hostID)
		}
		c.After(Refresh)
	}
	ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		kit.ScreenHeader(c, "", "Suscripciones", func() {
			if w != nil && w.Linked && v.a.Live.Allows(v.hostID, backend.CapShell) &&
				kit.Button(c.Key("new"), kit.ButtonOpts{Variant: kit.Primary, Icon: kit.IconPlus, Label: "Nueva fuente", Height: 36, Round: true}).Clicked() {
				v.openCreate()
			}
		}, func() {
			if w == nil {
				return
			}
			over := ui.ButtonBase(c.Key("hostpick")).Label("Host de las suscripciones: "+name).Gap(4).AlignItems(ui.Center).
				Cursor(ui.CursorPointer).Margin(-8, 0, 0, 0).AlignSelf(ui.Start)
			over.Children(func() {
				ui.Text(c, "Avisan a tus agentes sin que tengan que preguntar · "+name).FontSize(13).TextColor(t.Muted)
				if len(hosts) > 1 {
					kit.Icon(c, kit.IconChevronDown).FontSize(14).TextColor(t.Muted)
				}
			})
			if len(hosts) > 1 {
				over.Menu(func(m *ui.Menu) {
					for _, h := range hosts {
						label := v.a.Live.HostName(h.HostID)
						if n := len(h.Watch.Pending()); n > 0 {
							label += fmt.Sprintf(" · %d por aprobar", n)
						}
						if m.Item(label).Checked(h.HostID == v.hostID).Chosen() {
							v.hostID = h.HostID
						}
					}
				})
			}
		})
		switch {
		case w == nil:
			kit.EmptyState(c, kit.IconWatch, "", "Ningún host en línea tiene suscripciones. Necesitan agentd con el servicio agentd-watch.")
			return
		case !w.Linked:
			ui.Column(c).Padding(24).Gap(12).MaxWidth(820).Children(func() {
				ui.Text(c, "El servicio agentd-watch no está en marcha en "+name+". Para arrancarlo:").FontSize(14).LineHeight(1.45)
				kit.CodeBox(c, "systemctl --user enable --now agentd-watch")
			})
			return
		}
		ui.Scroll(c.Key("list:"+v.hostID)).Grow(1).MinHeight(0).Padding(4, 24, 24, 24).Children(func() {
			ui.Column(c).Gap(10).MaxWidth(860).FillWidth().Children(func() {
				if w.Err != "" {
					ui.Text(c, "Sin actualizar: "+w.Err).FontSize(12.5).TextColor(t.Danger)
				}
				v.pending(c, t, w)
				v.subs(c, t, w)
				v.sources(c, t, w)
			})
		})
	})
	v.reviewDialog(c, t)
	v.subscribeDialog(c, t)
	v.confirmDialog(c)
	v.createDialog(c, t)
}

func who(id string) string {
	if strings.HasPrefix(id, "human:") {
		return "tú"
	}
	return id
}

func (v *View) pending(c *ui.Context, t *kit.Tokens, w *backend.HostWatch) {
	list := w.Pending()
	if len(list) == 0 {
		return
	}
	kit.SectionLabel(c, fmt.Sprintf("Por aprobar · %d", len(list)), t.Waiting)
	for _, s := range list {
		cc := c.Key("p:" + s.Name)
		kit.Card(cc, t.Waiting, func() {
			ui.Row(cc).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(cc).Gap(3).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(cc, s.Name).Font(kit.MonoFamily()).FontSize(14).FontWeight(600).SingleLine().Ellipsis("…")
					text := who(s.ProposedBy) + " quiere crear esta fuente"
					if s.Update {
						text = "Cambió desde que la aprobaste"
					}
					ui.Text(cc, text).FontSize(12.5).TextColor(t.Muted)
				})
				if kit.Button(cc.Key("review"), kit.ButtonOpts{Variant: kit.Primary, Label: "Revisar", Height: 36, Aria: "Revisar la fuente " + s.Name}).Clicked() {
					v.openReview(s.Name)
				}
			})
		})
	}
}

// filterText describes what a subscription keeps.
func filterText(s proto.WatchSubInfo) string {
	var p []string
	if s.Match != "" {
		p = append(p, "contiene "+s.Match)
	}
	if s.Exclude != "" {
		p = append(p, "sin "+s.Exclude)
	}
	keys := make([]string, 0, len(s.Where))
	for k := range s.Where {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p = append(p, k+"="+s.Where[k])
	}
	if s.Once {
		p = append(p, "una sola vez")
	}
	if len(p) == 0 {
		return "todo"
	}
	return strings.Join(p, " · ")
}

func (v *View) subs(c *ui.Context, t *kit.Tokens, w *backend.HostWatch) {
	kit.SectionLabel(c, fmt.Sprintf("Agentes suscritos · %d", len(w.Subs)), t.Muted)
	if len(w.Subs) == 0 {
		ui.Text(c, "Ningún agente suscrito. Pídeselo a un agente o suscríbelo desde una fuente.").FontSize(13).TextColor(t.Muted)
	}
	for _, s := range w.Subs {
		cc := c.Key("s:" + s.ID)
		busy := v.busy["s:"+s.ID]
		kit.Card(cc, ui.Color{}, func() {
			ui.Row(cc).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(cc, s.Session).Font(kit.MonoFamily()).FontSize(13).TextColor(t.AccentLight).SingleLine()
				kit.Icon(cc, kit.IconChevronL).FontSize(14).TextColor(t.Faint)
				ui.Text(cc, s.Source).Font(kit.MonoFamily()).FontSize(13).TextColor(t.Secondary).SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
				if s.State == "paused" {
					kit.Pill(cc, "En pausa", t.Waiting, t.WaitingBg)
				} else {
					kit.Pill(cc, "Activa", t.Working, t.WorkingBg)
				}
			})
			ui.Text(cc, "Filtro: "+filterText(s)).FontSize(13).LineHeight(1.4)
			info := fmt.Sprintf("%s · caduca el %s", app.Plural(int(s.Matched), "coincidencia", "coincidencias"), s.ExpiresAt.Local().Format("02/01 15:04"))
			if s.Unread > 0 {
				info += " · " + app.Plural(s.Unread, "sin leer", "sin leer")
				if rt := app.RelativeTime(s.Oldest, v.Now()); rt != "" {
					info += " (" + rt + ")"
				}
			}
			if s.State == "paused" && s.Reason != "" {
				info += " · " + reasonText(s.Reason)
			}
			ui.Text(cc, info).FontSize(12).TextColor(t.Muted)
			ui.Row(cc).Gap(6).Wrap().GapY(6).Children(func() {
				btn := func(id, label, action, ok string) {
					if kit.Button(cc.Key(id), kit.ButtonOpts{Variant: kit.Outline, Label: label, Height: 30, FontSize: 12.5, Disabled: busy,
						Aria: label + " " + s.ID}).Clicked() && !busy {
						v.act("s:"+s.ID, proto.WatchArgs{Action: action, ID: s.ID}, ok, "No se pudo cambiar la suscripción")
					}
				}
				if s.State == "paused" {
					btn("resume", "Reanudar", proto.WatchResume, "Suscripción reanudada")
				} else {
					btn("pause", "Pausar", proto.WatchPause, "Suscripción en pausa")
				}
				btn("renew", "Renovar", proto.WatchRenew, "Suscripción renovada")
				if kit.Button(cc.Key("rm"), kit.ButtonOpts{Variant: kit.Outline, Label: "Cancelar", Height: 30, FontSize: 12.5, Disabled: busy,
					Aria: "Cancelar " + s.ID}).Clicked() && !busy {
					v.confirm = confirmDialog{open: true, title: "¿Cancelar la suscripción?", button: "Cancelar suscripción",
						text: s.Session + " dejará de recibir avisos de " + s.Source + ".", ok: "Suscripción cancelada",
						args: proto.WatchArgs{Action: proto.WatchRm, ID: s.ID}}
				}
			})
		})
	}
}

func reasonText(r string) string {
	if r == "by the user" {
		return "pausada por ti"
	}
	return r
}

func everyText(sec int) string {
	switch {
	case sec%3600 == 0:
		return fmt.Sprintf("%d h", sec/3600)
	case sec%60 == 0:
		return fmt.Sprintf("%d min", sec/60)
	}
	return fmt.Sprintf("%d s", sec)
}

// typeText says what a source reads.
func typeText(d proto.WatchSourceDef) string {
	every := ""
	if d.EverySec > 0 && !d.Stream {
		every = " · cada " + everyText(d.EverySec)
	}
	switch d.Type {
	case "agentd":
		return "Sesiones de agentd: estado, fin, bloqueos, silencio"
	case proto.WatchTypeExec:
		if d.Stream {
			every = " · continuo"
		}
		return "Comando: " + strings.Join(d.Cmd, " ") + every
	case proto.WatchTypeHTTP:
		return "HTTP: " + d.URL + every
	case proto.WatchTypePrometheus:
		return "Prometheus: " + d.Query + every
	case proto.WatchTypeWebhook:
		return "Webhook"
	case proto.WatchTypeLua:
		return "Script Lua" + every
	case proto.WatchTypeExt:
		return "Extensión " + d.Ext + every
	}
	return d.Type + every
}

func (v *View) sources(c *ui.Context, t *kit.Tokens, w *backend.HostWatch) {
	kit.SectionLabel(c, fmt.Sprintf("Fuentes · %d", len(w.Sources)), t.Muted)
	for _, s := range w.Sources {
		if s.State == "pending" {
			continue
		}
		cc := c.Key("f:" + s.Name)
		kit.Card(cc, ui.Color{}, func() {
			ui.Row(cc).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(cc, s.Name).Font(kit.MonoFamily()).FontSize(14).FontWeight(600).SingleLine().Grow(1).Shrink(1).MinWidth(0).Ellipsis("…")
				switch {
				case s.State == "rejected":
					kit.Pill(cc, "Rechazada", t.Muted, t.Raised)
				case s.Down:
					kit.Pill(cc, "Con fallos", t.Danger, t.Raised)
				case s.Running:
					kit.Pill(cc, "Leyendo", t.Working, t.WorkingBg)
				default:
					kit.Pill(cc, "En espera", t.Secondary, t.Raised)
				}
			})
			if s.State == "rejected" {
				ui.Text(cc, "La propuso "+who(s.ProposedBy)).FontSize(12.5).TextColor(t.Muted)
			} else {
				ui.Text(cc, typeText(s.Def)).FontSize(12.5).TextColor(t.Secondary).MaxLines(2).Ellipsis("…")
				info := app.Plural(s.Subs, "agente suscrito", "agentes suscritos")
				if rt := app.RelativeTime(s.LastRun, v.Now()); rt != "" {
					info += " · última lectura " + rt
				}
				ui.Text(cc, info).FontSize(12).TextColor(t.Muted)
			}
			if s.LastError != "" {
				ui.Text(cc, s.LastError).Font(kit.MonoFamily()).FontSize(12).TextColor(t.Danger).MaxLines(3).Ellipsis("…")
			}
			ui.Row(cc).Gap(6).Wrap().GapY(6).Children(func() {
				small := func(id, label string) bool {
					return kit.Button(cc.Key(id), kit.ButtonOpts{Variant: kit.Outline, Label: label, Height: 30, FontSize: 12.5, Aria: label + " " + s.Name}).Clicked()
				}
				if s.State == "approved" && small("sub", "Suscribir agente") {
					v.subscribe = subscribeDialog{open: true, source: s.Name}
				}
				if s.Name == "agentd" {
					return
				}
				if s.State == "approved" && small("show", "Detalle") {
					v.openReview(s.Name)
				}
				if small("rm", "Quitar") {
					text := "agentd-watch dejará de leer " + s.Name + "."
					if s.Subs > 0 {
						text += " También se cancelan sus suscripciones: " + app.Plural(s.Subs, "agente", "agentes") + "."
					}
					v.confirm = confirmDialog{open: true, title: "¿Quitar la fuente?", button: "Quitar fuente", text: text, ok: "Fuente quitada",
						args: proto.WatchArgs{Action: proto.WatchSourceRm, Source: s.Name}}
				}
			})
		})
	}
}
