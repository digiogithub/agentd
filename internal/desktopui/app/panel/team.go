package panel

import (
	"fmt"
	"strconv"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
)

// teamUI is the state of the Equipo view (UI thread only).
type teamUI struct {
	// team is the key (host/team) of the team shown; "" = the first.
	team string
	sub  int
	// applied is the board view last sent to the backend, by team key.
	applied map[string]string
}

// equipo is the Equipo view: the board of one linked team, in five sub-views
// (people, channels, Tablero, bottlenecks, resources). Read only: the human
// works on tasks and asks from their own sessions.
func (v *View) equipo(c *ui.Context, t *kit.Tokens, now time.Time) {
	teams := Teams(v.a.Live, v.host)
	if len(teams) == 0 {
		kit.EmptyState(c, kit.IconPanel, "Ningún equipo vinculado", "Cuando un host se una a un equipo (Ajustes > Equipos) su tablero aparece aquí.")
		return
	}
	cur := teams[0]
	for _, ht := range teams {
		if ht.Key() == v.tm.team {
			cur = ht
		}
	}
	ui.Column(c.Key("equipo")).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		c := c.Key("equipo")
		ui.Row(c).Gap(10).Padding(0, 24, 12, 24).AlignItems(ui.Center).Children(func() {
			if len(teams) > 1 {
				for _, ht := range teams {
					ht := ht
					label := ht.Status.Team
					if v.host == "" {
						label += " · " + v.hostLabel(ht.HostID)
					}
					b := ui.ButtonBase(c.Key("team:"+ht.Key())).Label("Equipo "+label).Height(32).Padding(0, 12).Radius(10).
						Border(1, t.Border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Selected(ht.Key() == cur.Key())
					if ht.Key() == cur.Key() {
						b.Background(t.Raised2)
					}
					b.Children(func() { ui.Text(c, label).FontSize(13) })
					if b.Clicked() {
						v.tm.team = ht.Key()
					}
				}
			} else {
				ui.Text(c, cur.Status.Team).FontSize(15).FontWeight(600)
				ui.Text(c, v.hostLabel(cur.HostID)).FontSize(13).TextColor(t.Muted)
			}
			ui.Box(c).Grow(1)
			for i, label := range TeamSubLabels {
				i := i
				b := ui.ButtonBase(c.Key("sub:"+strconv.Itoa(i))).Label("Vista de equipo: "+label).Height(32).Padding(0, 12).Radius(10).
					Border(1, t.Border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Selected(i == v.tm.sub)
				if i == v.tm.sub {
					b.Background(t.Raised2)
				}
				b.Children(func() { ui.Text(c, label).FontSize(13) })
				if b.Clicked() {
					v.tm.sub = i
				}
			}
		})
		view := v.boardView(cur)
		v.applyBoardView(cur, view)
		v.groupSelector(c, t, cur, view)
		switch {
		case cur.Board == nil && cur.Err != "":
			kit.EmptyState(c, kit.IconPanel, "No se pudo leer el tablero del equipo", cur.Err)
			return
		case cur.Board == nil && cur.Status.RosterVersion == 0:
			kit.EmptyState(c, kit.IconPanel, "El equipo aún no tiene roster", "Un administrador tiene que crear el roster inicial (Ajustes > Equipos).")
			return
		case cur.Board == nil:
			kit.EmptyState(c, "", "", "Cargando…")
			return
		}
		b := cur.Board
		if v.tm.sub == TeamBoardTab {
			v.teamTablero(c, t, cur, now)
			return
		}
		ui.Scroll(c.Key("body")).Grow(1).MinHeight(0).Padding(0, 24, 24, 24).Gap(12).Children(func() {
			switch v.tm.sub {
			case TeamByPerson:
				v.byPerson(c, t, cur, now)
			case TeamByChannel:
				v.byChannel(c, t, b, now)
			case TeamBottlenecks:
				v.bottlenecks(c, t, cur, now)
			case TeamResources:
				v.resources(c, t, b, now)
			}
		})
	})
}

func progressBar(c *ui.Context, t *kit.Tokens, tasks []proto.Task) {
	done, total := Progress(tasks)
	if total == 0 {
		return
	}
	ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Height(5).Grow(1).Shrink(1).Radius(3).Background(t.Raised2).Children(func() {
			if done > 0 {
				ui.Box(c).Height(5).Radius(3).Background(t.Working).WidthPercent(float32(done) * 100 / float32(total))
			}
		})
		ui.Text(c, fmt.Sprintf("%d / %d", done, total)).FontSize(12).TextColor(t.Secondary).SingleLine()
	})
}

// sessionRow is one published session: name, status, current task, progress.
func (v *View) sessionRow(c *ui.Context, t *kit.Tokens, s proto.TeamBoardSession, now time.Time) {
	ui.Column(c).Gap(6).Padding(10, 12).Radius(10).Background(t.Bg).Border(1, t.Divider).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, s.Name).Font(kit.MonoFamily()).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			if len(s.Channels) > 0 {
				ui.Text(c, "#"+joinStr(s.Channels, " #")).FontSize(11.5).TextColor(t.Muted).SingleLine()
			}
			if s.Group != "" {
				kit.Pill(c, "grupo "+s.Group, t.Secondary, t.Raised)
			}
			kit.StatusPill(c, s.Status)
		})
		if cur, ok := CurrentTask(s.Tasks); ok {
			color := t.Text
			switch cur.Status {
			case proto.TaskBlocked:
				color = t.Danger
			case proto.TaskInProgress:
				color = t.Working
			}
			ui.Row(c).Gap(6).Children(func() {
				ui.Text(c, TaskStateLabel(cur.Status)).FontSize(11.5).FontWeight(600).TextColor(color).SingleLine()
				ui.Text(c, cur.Title).FontSize(13).LineHeight(1.4).MaxLines(2).Ellipsis("…").Shrink(1).MinWidth(0)
			})
		} else {
			ui.Text(c, "Sin tareas informadas").FontSize(12.5).TextColor(t.Muted)
		}
		progressBar(c, t, s.Tasks)
	})
}

func joinStr(ss []string, sep string) string {
	out := ""
	for i, s := range ss {
		if i > 0 {
			out += sep
		}
		out += s
	}
	return out
}

func (v *View) byPerson(c *ui.Context, t *kit.Tokens, ht backend.HostTeam, now time.Time) {
	b := ht.Board
	if len(b.Members) == 0 {
		ui.Text(c, "Nadie ha publicado sesiones en este equipo.").FontSize(13).TextColor(t.Muted)
		return
	}
	for _, m := range b.Members {
		mc := c.Key("m:" + m.User)
		name := m.Display
		if name == "" {
			name = m.User
		}
		kit.Card(mc, ui.Color{}, func() {
			ui.Row(mc).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(mc, name).FontSize(15).FontWeight(600)
				if m.User == ht.Status.User {
					ui.Text(mc, "tú").FontSize(12).TextColor(t.Muted)
				}
				ui.Box(mc).Grow(1)
				ui.Text(mc, app.Plural(len(m.Sessions), "sesión", "sesiones")).FontSize(12).TextColor(t.Muted)
			})
			if len(m.Sessions) == 0 {
				ui.Text(mc, "Sin sesiones publicadas").FontSize(12.5).TextColor(t.Muted)
			}
			for _, s := range m.Sessions {
				v.sessionRow(mc.Key("s:"+s.Name), t, s, now)
			}
		})
	}
}

func (v *View) byChannel(c *ui.Context, t *kit.Tokens, b *proto.TeamBoardResult, now time.Time) {
	groups := ByChannel(b)
	if len(groups) == 0 {
		ui.Text(c, "Ninguna sesión está publicada en un canal.").FontSize(13).TextColor(t.Muted)
		return
	}
	for _, g := range groups {
		gc := c.Key("ch:" + g.Channel)
		kit.Card(gc, ui.Color{}, func() {
			title := "#" + g.Channel
			if g.Channel == NoChannel {
				title = NoChannel
			}
			ui.Row(gc).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(gc, title).FontSize(15).FontWeight(600).Grow(1)
				ui.Text(gc, app.Plural(len(g.Sessions), "sesión", "sesiones")).FontSize(12).TextColor(t.Muted)
			})
			for _, s := range g.Sessions {
				sc := gc.Key("s:" + s.User + "/" + s.Name)
				ui.Column(sc).Gap(2).Children(func() {
					ui.Text(sc, s.Who()).FontSize(11.5).TextColor(t.Muted)
					v.sessionRow(sc, t, s.TeamBoardSession, now)
				})
			}
		})
	}
}

func (v *View) teamTablero(c *ui.Context, t *kit.Tokens, ht backend.HostTeam, now time.Time) {
	cols := TeamColumns(ht.Board, now)
	colors := []ui.Color{t.Secondary, t.Working, t.Danger, t.SuccessText}
	ui.Row(c.Key("tablero")).Grow(1).MinHeight(0).Gap(14).Padding(0, 24, 24, 24).AlignItems(ui.Stretch).Children(func() {
		for i, col := range cols {
			cc := c.Key("col:" + col.Status)
			color := colors[i]
			ui.Column(cc).Grow(1).Basis(0).MinWidth(0).MinHeight(0).Padding(12).Gap(10).Radius(12).Background(t.NavBg).
				Border(1, t.Divider).Label("Columna del equipo " + col.Title).Children(func() {
				ui.Row(cc).Padding(2, 4).AlignItems(ui.Center).Children(func() {
					ui.Text(cc, col.Title).FontSize(13).FontWeight(600).TextColor(color).Grow(1)
					ui.Text(cc, strconv.Itoa(len(col.Cards))).FontSize(12).TextColor(t.Muted)
				})
				ui.Scroll(cc.Key("cards")).Grow(1).MinHeight(0).Gap(10).Children(func() {
					if len(col.Cards) == 0 {
						ui.Text(cc, "Ninguna").FontSize(12).TextColor(t.Faint).Padding(4)
					}
					for j, cd := range col.Cards {
						kc := cc.Key("card:" + strconv.Itoa(j))
						ui.Column(kc).Gap(7).Padding(10, 12).Radius(10).Background(t.Surface).Border(1, t.Border).Children(func() {
							ui.Text(kc, cd.Task.Title).FontSize(13).LineHeight(1.4)
							if cd.Task.Note != "" {
								ui.Text(kc, cd.Task.Note).FontSize(12).LineHeight(1.4).TextColor(color)
							}
							ui.Row(kc).Gap(8).Children(func() {
								ui.Text(kc, cd.Session.Who()+" · "+cd.Session.Name).Font(kit.MonoFamily()).FontSize(11.5).TextColor(t.Secondary).
									Grow(1).Shrink(1).SingleLine().Ellipsis("…")
								if cd.Task.Status != proto.TaskPending {
									if rt := app.RelativeTime(cd.Task.UpdatedAt, now); rt != "" {
										ui.Text(kc, rt).FontSize(11.5).TextColor(t.Muted).SingleLine()
									}
								}
							})
						})
					}
				})
			})
		}
	})
}

func (v *View) bottlenecks(c *ui.Context, t *kit.Tokens, ht backend.HostTeam, now time.Time) {
	var mine []AskItem
	for _, it := range AskItems(v.a.Live, ht.HostID) {
		if it.Team == ht.Status.Team {
			mine = append(mine, it)
		}
	}
	var reqs []GroupRequestItem
	for _, it := range GroupRequestItems(v.a.Live, ht.HostID) {
		if it.Team == ht.Status.Team {
			reqs = append(reqs, it)
		}
	}
	var access []app.AccessRequest
	for _, r := range app.AccessRequests(v.a.Live, ht.HostID) {
		if r.Team == ht.Status.Team {
			access = append(access, r)
		}
	}
	if len(mine) > 0 || len(reqs) > 0 || len(access) > 0 {
		kit.SectionLabel(c, "Esperan tu decisión", t.Muted)
		for _, it := range mine {
			v.askCard(c.Key(it.Key()), t, it, now)
		}
		for _, it := range reqs {
			v.groupRequestCard(c.Key(it.Key()), t, it, now)
		}
		for _, r := range access {
			v.accessRequestCard(c.Key(r.Key()), t, r, now)
		}
	}
	if ht.AsksErr != "" && len(mine) == 0 {
		ui.Text(c, "No se pudieron leer tus consultas: "+ht.AsksErr).FontSize(12).TextColor(t.Muted)
	}
	asks := Asks(ht.Board)
	if len(asks) == 0 {
		if len(mine) == 0 {
			ui.Text(c, "Sin consultas abiertas").FontSize(13).TextColor(t.Muted)
		}
		return
	}
	if len(mine) > 0 {
		kit.SectionLabel(c, "Consultas abiertas del equipo", t.Muted)
	}
	for _, a := range asks {
		ac := c.Key("ask:" + a.Ask)
		kit.Card(ac, ui.Color{}, func() {
			ui.Row(ac).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(ac, a.From).Font(kit.MonoFamily()).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…")
				kit.Icon(ac, kit.IconChevronR).FontSize(14).TextColor(t.Muted)
				ui.Text(ac, a.To).Font(kit.MonoFamily()).FontSize(13).FontWeight(500).SingleLine().Ellipsis("…").Grow(1).Shrink(1)
				kit.Pill(ac, askState(a.State), t.Waiting, t.WaitingBg)
			})
			ui.Text(ac, "Abierta desde hace "+AskAge(a.Age)).FontSize(12).TextColor(t.Muted)
		})
	}
}

func askState(s string) string {
	switch s {
	case "open":
		return "abierta"
	case "answered":
		return "respondida"
	case "pending":
		return "pendiente"
	}
	return s
}

func (v *View) resources(c *ui.Context, t *kit.Tokens, b *proto.TeamBoardResult, now time.Time) {
	if len(b.Leases) == 0 {
		ui.Text(c, "Sin recursos en uso").FontSize(13).TextColor(t.Muted)
		return
	}
	for _, l := range b.Leases {
		lc := c.Key("lease:" + l.Resource)
		kit.Card(lc, ui.Color{}, func() {
			ui.Row(lc).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(lc, l.Resource).FontSize(14).FontWeight(600).Grow(1)
				if l.Expires != "" {
					if at, err := time.Parse(time.RFC3339, l.Expires); err == nil {
						ui.Text(lc, "caduca en "+ShortAge(max(0, at.Sub(now)))).FontSize(12).TextColor(t.Muted)
					}
				}
			})
			if l.Holder != nil {
				ui.Text(lc, "En uso: "+l.Holder.User+"/"+l.Holder.Session).Font(kit.MonoFamily()).FontSize(12.5).TextColor(t.Secondary)
			} else {
				ui.Text(lc, "Libre").FontSize(12.5).TextColor(t.Muted)
			}
			if len(l.Queue) > 0 {
				ui.Text(lc, app.Plural(len(l.Queue), "en espera", "en espera")).FontSize(12).TextColor(t.Muted)
			}
		})
	}
}
