package panel

import (
	"context"
	"slices"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/egoist/mygo/ui"
)

// Team groups in the Panel (design docs/design/team-channels.md §18): the
// join requests waiting for this user as owner of a group, as cards next to
// the asks, and the group selector of the Equipo view. The statements are
// signed by the backend with the device key.

// GroupRequestItem is one join request waiting for me, with where it lives.
type GroupRequestItem struct {
	HostID  string
	Team    string
	Group   proto.TeamGroup
	Request proto.TeamGroupRequest
}

// Key identifies the request across hosts and teams (card state, dedup).
func (g GroupRequestItem) Key() string {
	return "grp:" + g.HostID + "/" + g.Team + "/" + g.Group.Name + "/" + g.Request.User
}

// GroupRequestItems lists the join requests of groups I own, oldest first
// (hostID "" = every host).
func GroupRequestItems(l *app.Live, hostID string) []GroupRequestItem {
	var out []GroupRequestItem
	for _, ht := range l.Teams {
		if hostID != "" && ht.HostID != hostID {
			continue
		}
		for _, r := range ht.GroupRequests() {
			out = append(out, GroupRequestItem{HostID: ht.HostID, Team: ht.Status.Team, Group: r.Group, Request: r.Request})
		}
	}
	slices.SortStableFunc(out, func(a, b GroupRequestItem) int {
		switch {
		case a.Request.At < b.Request.At:
			return -1
		case a.Request.At > b.Request.At:
			return 1
		}
		return 0
	})
	return out
}

// groupRequestCard is the card of one join request: Aprobar / Denegar.
func (v *View) groupRequestCard(c *ui.Context, t *kit.Tokens, it GroupRequestItem, now time.Time) {
	key := it.Key()
	label := app.GroupLabel(it.Group)
	operate := v.a.Live.Allows(it.HostID, backend.CapOperate) && v.a.Live.Allows(it.HostID, backend.CapTeam)
	busy := v.busy[key]
	at, _ := team.ParseTime(it.Request.At)
	questionBox(c, t, "Solicitud de grupo de "+it.Request.User, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "@"+it.Request.User+" quiere entrar en «"+label+"»").FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			head := it.Team + " · " + v.hostLabel(it.HostID)
			if rt := app.RelativeTime(at, now); rt != "" {
				head += " · " + rt
			}
			ui.Text(c, head).FontSize(12).TextColor(t.Muted).SingleLine()
		})
		ui.Text(c, "Solicitud de grupo · eres propietario de este grupo. Tu decisión se firma con este dispositivo.").FontSize(12.5).TextColor(t.Secondary).LineHeight(1.4)
		if !operate {
			ui.Text(c, "Solo lectura en este dispositivo").FontSize(12).TextColor(t.Muted)
			return
		}
		if msg := v.askErr[key]; msg != "" {
			ui.Text(c, msg).FontSize(12.5).TextColor(t.Danger).LineHeight(1.4).Selectable().Label("Error: " + msg)
		}
		ui.Row(c).Gap(8).Wrap().GapY(8).Children(func() {
			if kit.Button(c.Key("approve"), kit.ButtonOpts{Variant: kit.Primary, Label: "Aprobar", Height: 36, FontSize: 13, Disabled: busy,
				Aria: "Aprobar a " + it.Request.User + " en " + label}).Clicked() && !busy {
				v.groupDo(key, func(ctx context.Context) (*proto.TeamGroupStatementResult, error) {
					return v.a.Backend.TeamGroupApprove(ctx, it.HostID, it.Team, it.Group.Name, it.Request.User, true)
				}, label, it.Request.User)
			}
			if kit.Button(c.Key("deny"), kit.ButtonOpts{Variant: kit.Danger, Label: "Denegar", Height: 36, FontSize: 13, Disabled: busy,
				Aria: "Denegar a " + it.Request.User + " en " + label}).Clicked() && !busy {
				v.groupDo(key, func(ctx context.Context) (*proto.TeamGroupStatementResult, error) {
					return v.a.Backend.TeamGroupApprove(ctx, it.HostID, it.Team, it.Group.Name, it.Request.User, false)
				}, label, it.Request.User)
			}
		})
	})
}

// groupDo runs a group action off the UI thread; a failure stays inline on the
// card, a success toasts what happened (the card goes away on the next
// refresh).
func (v *View) groupDo(key string, fn func(ctx context.Context) (*proto.TeamGroupStatementResult, error), label, user string) {
	a := v.a
	v.busy[key] = true
	delete(v.askErr, key)
	a.Go(func(ctx context.Context) {
		res, err := fn(ctx)
		a.Update(func() {
			delete(v.busy, key)
			if err != nil {
				v.askErr[key] = app.GroupErrText(err)
				return
			}
			a.Toasts.Success(app.GroupResultText(res.State, label, user))
		})
	})
}

// ---- group selector of the Equipo view ----

// teamViewKey is the TeamBoardViews key of a team.
func teamViewKey(ht backend.HostTeam) string { return ht.Key() }

// boardView is the saved board view of a team, dropped when it no longer fits
// (a group I left, "Todo el equipo" without being an admin).
func (v *View) boardView(ht backend.HostTeam) string {
	saved := v.a.Prefs.Get().TeamBoardViews[teamViewKey(ht)]
	scope, group := app.TeamViewParts(saved)
	switch {
	case scope == "team" && ht.Status.Role != team.RoleAdmin:
		return ""
	case group != "" && ht.Groups != nil && !slices.Contains(ht.Groups.Self.Groups, group):
		return ""
	}
	return saved
}

// applyBoardView tells the backend which board to keep for the team when it
// differs from the one it was last told (once per change).
func (v *View) applyBoardView(ht backend.HostTeam, view string) {
	key := teamViewKey(ht)
	if v.tm.applied == nil {
		v.tm.applied = map[string]string{}
	}
	if cur, ok := v.tm.applied[key]; ok && cur == view {
		return
	}
	if cur, ok := v.tm.applied[key]; !ok && view == "" && cur == "" {
		// Never asked and the default: the backend already has it.
		v.tm.applied[key] = view
		return
	}
	v.tm.applied[key] = view
	scope, group := app.TeamViewParts(view)
	a := v.a
	a.Go(func(ctx context.Context) {
		if err := a.Backend.TeamBoardView(ctx, ht.HostID, ht.Status.Team, scope, group); err != nil {
			a.Update(func() {
				delete(v.tm.applied, key)
				a.Toasts.Error("No se pudo cambiar la vista del equipo", app.GroupErrText(err))
			})
		}
	})
}

func (v *View) setBoardView(ht backend.HostTeam, view string) {
	_ = v.a.Prefs.Update(func(s *app.Settings) {
		if view == "" {
			delete(s.TeamBoardViews, teamViewKey(ht))
			return
		}
		if s.TeamBoardViews == nil {
			s.TeamBoardViews = map[string]string{}
		}
		s.TeamBoardViews[teamViewKey(ht)] = view
	})
}

// groupSelector is the row of "Mis grupos", one pill per group of mine and
// (team admins) "Todo el equipo". Nothing when the daemon has no groups.
func (v *View) groupSelector(c *ui.Context, t *kit.Tokens, ht backend.HostTeam, view string) {
	if ht.Groups == nil {
		return
	}
	mine := ht.Groups.Self.Groups
	admin := ht.Status.Role == team.RoleAdmin
	if len(mine) == 0 && !admin {
		return
	}
	pill := func(id, label, value string) {
		sel := view == value
		b := ui.ButtonBase(c.Key(id)).Label("Vista del tablero: "+label).Height(30).Padding(0, 12).Radius(999).
			Border(1, t.Border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Selected(sel)
		if sel {
			b.Background(t.Raised2)
		}
		b.Children(func() { ui.Text(c, label).FontSize(12.5) })
		if b.Clicked() && !sel {
			v.setBoardView(ht, value)
		}
	}
	ui.Row(c).Gap(8).Padding(0, 24, 10, 24).AlignItems(ui.Center).Wrap().GapY(6).Children(func() {
		ui.Text(c, "Grupo").FontSize(12).TextColor(t.Muted)
		pill("gv:mine", "Mis grupos", "")
		for _, g := range mine {
			pill("gv:g:"+g, app.GroupLabelOf(ht.Groups.Groups, g), app.TeamViewGroup(g))
		}
		if admin {
			pill("gv:team", "Todo el equipo", app.TeamViewAll)
		}
	})
	text := "Tus sesiones, las de tus grupos y las sin grupo de los canales que lees."
	scope, group := app.TeamViewParts(view)
	switch {
	case scope == "team":
		text = "Todas las sesiones del equipo (vista de admin)."
	case group != "":
		text = "Solo las sesiones del grupo " + app.GroupLabelOf(ht.Groups.Groups, group) + "."
	}
	ui.Text(c, text).FontSize(12).TextColor(t.Muted).Padding(0, 24, 10, 24).Label("Alcance del tablero: " + text)
}
