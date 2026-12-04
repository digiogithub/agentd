package session

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/egoist/mygo/ui"
)

// Caps of a team join, in display order, with their Spanish labels.
var (
	teamCaps      = []string{"post", "direct", "ask", "resources", "board"}
	teamCapLabels = []string{"Publicar (post)", "Mensajes directos (direct)", "Consultas (ask)", "Recursos (resources)", "Tablero (board)"}
	// Delivery and outbound segments: values and labels.
	teamDeliveries      = []string{"mentions", "digest", "all"}
	teamDeliveryLabels  = []string{"Menciones", "Resumen", "Todo"}
	teamOutbounds       = []string{"auto", "review"}
	teamOutboundLabels  = []string{"Automático", "Revisar"}
	defaultTeamCapsList = []string{"post", "board"}
)

// teamSheet is the "Equipo" sheet of the session header: which team channels
// the session is in and how (caps, delivery, outbound). UI thread only.
type teamSheet struct {
	open    bool
	loading bool
	busy    bool
	err     string
	roster  *proto.TeamRosterResult
	// channels is every channel of the team (from the roster); joined the
	// ones the session is in now.
	joined []string
	// groups is the team's groups with my part (nil: a daemon without
	// groups); group the session's chosen group ("" = sin grupo) and
	// joinedGroup the one it has now.
	groups      *proto.TeamGroupsResult
	group       string
	joinedGroup string
	selected    map[string]bool
	caps        map[string]bool
	delivery    int
	outbound    int
	// teams are the host's linked teams a session that has not joined yet
	// may pick from (more than one = a selector); team is the chosen one.
	teams []string
	team  string
}

// teamAvailable reports whether the Equipo button is offered for s: an agentd
// session on a host with a linked team, for a device that may use team ops.
func (v *View) teamAvailable(s backend.Session) bool {
	return s.Source == backend.SourceAgentd && s.Status != "exited" && v.a.Live.Allows(s.HostID, backend.CapTeam) &&
		len(v.a.Live.TeamsOf(s.HostID)) > 0
}

// teamButton is the header button.
func (v *View) teamButton(c *ui.Context, s backend.Session) {
	label := "Equipo"
	tip := "Unir la sesión a canales del equipo"
	if s.Info != nil && s.Info.Team != nil && len(s.Info.Team.Channels) > 0 {
		tip = "En el equipo " + s.Info.Team.Team + ": #" + strings.Join(s.Info.Team.Channels, " #")
	}
	if kit.Button(c.Key("team"), kit.ButtonOpts{Variant: kit.Surface, Label: label, Height: 34, Round: true, FontSize: 12,
		Tooltip: tip, Aria: "Equipo de la sesión"}).Clicked() {
		v.openTeam(s)
	}
}

func (v *View) openTeam(s backend.Session) {
	v.ts = &teamSheet{open: true, loading: true}
	for _, ht := range v.a.Live.TeamsOf(s.HostID) {
		v.ts.teams = append(v.ts.teams, ht.Status.Team)
	}
	if s.Info != nil && s.Info.Team != nil && slices.Contains(v.ts.teams, s.Info.Team.Team) {
		v.ts.team = s.Info.Team.Team
	} else if len(v.ts.teams) > 0 {
		v.ts.team = v.ts.teams[0]
	}
	v.loadTeam(s)
}

// notJoined reports the daemon's answer to team_roster for a session that
// is in no team yet (forbidden "not joined to a team").
func notJoined(err error) bool {
	return proto.CodeOf(err) == proto.CodeForbidden && strings.Contains(strings.ToLower(err.Error()), "not joined")
}

// rosterFromHead is the sheet's view of a session that has not joined team
// st yet: the daemon's team_roster answers only joined sessions, so the
// team's channels come from its roster head (team_members), with nothing
// joined.
func rosterFromHead(ctx context.Context, b backend.Backend, hostID, name string, st backend.TeamStatus) (*proto.TeamRosterResult, error) {
	res, err := b.TeamMembers(ctx, hostID, st.Team)
	if err != nil {
		return nil, err
	}
	raw, err := team.DecodeB64(res.Body)
	if err != nil {
		return nil, fmt.Errorf("el roster de %s no se pudo leer: %w", st.Team, err)
	}
	body, err := team.ParseRosterBody(raw)
	if err != nil {
		return nil, fmt.Errorf("el roster de %s no se pudo leer: %w", st.Team, err)
	}
	out := &proto.TeamRosterResult{Team: st.Team, User: st.User, Name: name, Channels: []string{}, Caps: []string{},
		Members: []proto.TeamRosterMember{}, TeamChannels: []string{}}
	for _, c := range body.Channels {
		out.TeamChannels = append(out.TeamChannels, c.Name)
		if c.Frozen {
			out.FrozenChannels = append(out.FrozenChannels, c.Name)
		}
	}
	for _, m := range body.Members {
		out.Members = append(out.Members, proto.TeamRosterMember{User: m.User, Display: m.Display, Role: m.Role, Areas: m.Areas})
	}
	return out, nil
}

func (v *View) loadTeam(s backend.Session) {
	a := v.a
	sh := v.ts
	var st backend.TeamStatus
	for _, ht := range a.Live.TeamsOf(s.HostID) {
		if ht.Status.Team == sh.team {
			st = ht.Status
		}
	}
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		r, err := a.Backend.TeamRoster(ctx, s.HostID, s.Name)
		if notJoined(err) && st.Team != "" {
			r, err = rosterFromHead(ctx, a.Backend, s.HostID, s.Name, st)
		}
		var gs *proto.TeamGroupsResult
		if err == nil {
			// Best effort: a daemon without groups offers every channel.
			gs, _ = a.Backend.TeamGroups(ctx, s.HostID, r.Team)
		}
		a.Update(func() {
			if v.ts != sh {
				return
			}
			sh.loading = false
			if err != nil {
				sh.err = app.TeamErrorText(err)
				return
			}
			sh.groups = gs
			sh.setRoster(r)
		})
	})
}

// pickTeam switches the sheet of a session that has not joined yet to
// another of the host's teams.
func (v *View) pickTeam(s backend.Session, name string) {
	sh := v.ts
	if sh == nil || sh.team == name || len(sh.joined) > 0 {
		return
	}
	sh.team, sh.loading, sh.roster, sh.groups, sh.err = name, true, nil, nil, ""
	v.loadTeam(s)
}

func (sh *teamSheet) setRoster(r *proto.TeamRosterResult) {
	sh.roster, sh.err = r, ""
	sh.group, sh.joinedGroup = r.Group, r.Group
	sh.joined = slices.Clone(r.Channels)
	sh.selected = map[string]bool{}
	for _, c := range r.Channels {
		sh.selected[c] = true
	}
	caps := r.Caps
	if len(r.Channels) == 0 || len(caps) == 0 {
		caps = defaultTeamCapsList
	}
	sh.caps = map[string]bool{}
	for _, c := range caps {
		sh.caps[c] = true
	}
	sh.delivery, sh.outbound = max(0, slices.Index(teamDeliveries, r.Delivery)), max(0, slices.Index(teamOutbounds, r.Outbound))
	if len(r.Channels) == 0 {
		sh.delivery, sh.outbound = 0, 0
	}
}

// teamDialog draws the sheet (every frame while open).
func (v *View) teamDialog(c *ui.Context, t *kit.Tokens, s backend.Session) {
	sh := v.ts
	if sh == nil {
		return
	}
	open := sh.open
	title := "Equipo"
	if sh.roster != nil {
		title = "Equipo " + sh.roster.Team
	}
	kit.Dialog(c.Key("team-sheet"), &open, kit.DialogOpts{Title: title, Width: 520,
		Description: "Canales del equipo en los que participa " + s.Name + " y qué puede hacer en ellos.",
		Body: func() {
			switch {
			case sh.loading:
				ui.Text(c, "Cargando…").FontSize(13).TextColor(t.Muted)
			case sh.roster == nil:
				// load failed: the error below says why
			default:
				v.teamBody(c, t, sh, s)
			}
			if sh.err != "" {
				ui.Text(c, sh.err).FontSize(12.5).TextColor(t.Danger)
			}
		},
		Footer: func() {
			if kit.Button(c.Key("team-cancel"), kit.ButtonOpts{Variant: kit.Outline, Label: "Cerrar", Height: 36}).Clicked() {
				open = false
			}
			if sh.roster == nil {
				return
			}
			if len(sh.joined) > 0 && kit.Button(c.Key("team-leave"), kit.ButtonOpts{Variant: kit.Danger, Label: "Salir del equipo", Height: 36,
				Disabled: sh.busy, Aria: "Salir de todos los canales"}).Clicked() && !sh.busy {
				v.teamLeaveAll(s)
			}
			label := "Unirse"
			if len(sh.joined) > 0 {
				label = "Guardar"
			}
			if sh.busy {
				label = "Guardando…"
			}
			if kit.Button(c.Key("team-save"), kit.ButtonOpts{Variant: kit.Primary, Label: label, Height: 36, Disabled: sh.busy,
				Aria: "Guardar la pertenencia al equipo"}).Clicked() && !sh.busy {
				v.teamSave(s)
			}
		}})
	if !open {
		sh.open = false
		if !sh.busy {
			v.ts = nil
		}
	}
}

func (v *View) teamBody(c *ui.Context, t *kit.Tokens, sh *teamSheet, s backend.Session) {
	if len(sh.joined) == 0 && len(sh.teams) > 1 {
		kit.SectionLabel(c, "Equipo", t.Muted)
		sel := max(0, slices.Index(sh.teams, sh.team))
		if kit.Segmented(c.Key("team-pick"), &sel, sh.teams, nil) {
			v.pickTeam(s, sh.teams[sel])
		}
	}
	if len(sh.joined) > 0 {
		txt := "Unida a #" + strings.Join(sh.joined, " #")
		if sh.joinedGroup != "" && sh.groups != nil {
			txt += " · grupo " + app.GroupLabelOf(sh.groups.Groups, sh.joinedGroup)
		}
		ui.Text(c, txt).FontSize(13).TextColor(t.Secondary)
	} else {
		ui.Text(c, "Esta sesión no está en ningún canal.").FontSize(13).TextColor(t.Muted)
	}
	v.teamGroupPicker(c, t, sh)
	kit.SectionLabel(c, "Canales", t.Muted)
	offered := sh.offered()
	if len(offered) == 0 {
		msg := "El roster del equipo no tiene canales todavía: un administrador puede añadir uno en Ajustes > Equipos."
		if sh.groups != nil && len(sh.groups.Self.Groups) > 0 && sh.group == "" {
			msg = "No hay canales de todo el equipo: elige uno de tus grupos para usar su canal."
		}
		ui.Text(c, msg).FontSize(13).TextColor(t.Muted).LineHeight(1.4)
	}
	for _, ch := range offered {
		on := sh.selected[ch]
		ui.Row(c.Key("ch:" + ch)).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Checkbox(c.Key("ch:"+ch), &on, "#"+ch)
		})
		sh.selected[ch] = on
	}
	kit.SectionLabel(c, "Permisos", t.Muted)
	for i, cp := range teamCaps {
		on := sh.caps[cp]
		ui.Row(c.Key("cap:" + cp)).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Checkbox(c.Key("cap:"+cp), &on, teamCapLabels[i])
		})
		sh.caps[cp] = on
	}
	kit.SectionLabel(c, "Entrega", t.Muted)
	kit.Segmented(c.Key("delivery"), &sh.delivery, teamDeliveryLabels, nil)
	kit.SectionLabel(c, "Salida", t.Muted)
	kit.Segmented(c.Key("outbound"), &sh.outbound, teamOutboundLabels, nil)
	if sh.outbound == 1 {
		ui.Text(c, "Los mensajes que envíe esta sesión esperan tu aprobación en Ajustes > Equipos.").FontSize(12).TextColor(t.Muted)
	}
}

// groupChannels are the channels of group name (the implicit one plus the
// roster's).
func (sh *teamSheet) groupChannels(name string) []string {
	if sh.groups == nil {
		return nil
	}
	for _, g := range sh.groups.Groups {
		if g.Name == name {
			return g.Channels
		}
	}
	return nil
}

// offered are the channels the sheet lists: the team-wide ones (not a
// channel of any group) plus the chosen group's. Without groups (an older
// daemon) every roster channel.
func (sh *teamSheet) offered() []string {
	if sh.groups == nil {
		return sh.roster.TeamChannels
	}
	grouped := map[string]bool{}
	for _, g := range sh.groups.Groups {
		for _, c := range g.Channels {
			grouped[c] = true
		}
	}
	mine := sh.groupChannels(sh.group)
	var out []string
	for _, ch := range sh.roster.TeamChannels {
		if !grouped[ch] || slices.Contains(mine, ch) {
			out = append(out, ch)
		}
	}
	for _, ch := range mine {
		if !slices.Contains(out, ch) {
			out = append(out, ch)
		}
	}
	return out
}

// pickGroup chooses the session's group: the previous group's channels are
// unselected (a session is in one group at a time).
func (sh *teamSheet) pickGroup(g string) {
	if g == sh.group {
		return
	}
	for _, ch := range sh.groupChannels(sh.group) {
		delete(sh.selected, ch)
	}
	sh.group = g
}

// teamGroupPicker is the "Grupo" selector: sin grupo or one of my groups.
func (v *View) teamGroupPicker(c *ui.Context, t *kit.Tokens, sh *teamSheet) {
	if sh.groups == nil {
		return
	}
	mine := slices.Clone(sh.groups.Self.Groups)
	if sh.group != "" && !slices.Contains(mine, sh.group) {
		mine = append(mine, sh.group)
	}
	if len(mine) == 0 {
		return
	}
	kit.SectionLabel(c, "Grupo", t.Muted)
	ui.Text(c, "Una sesión entra en un solo grupo: con él vienen sus canales y su tablero. «Sin grupo» deja solo los canales de todo el equipo.").
		FontSize(12).TextColor(t.Muted).LineHeight(1.4)
	ui.Row(c).Gap(8).Wrap().GapY(6).Children(func() {
		pill := func(id, label, value string) {
			sel := sh.group == value
			b := ui.ButtonBase(c.Key(id)).Label("Grupo de la sesión: "+label).Height(30).Padding(0, 12).Radius(999).
				Border(1, t.Border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Selected(sel)
			if sel {
				b.Background(t.Raised2)
			}
			b.Children(func() { ui.Text(c, label).FontSize(12.5) })
			if b.Clicked() {
				sh.pickGroup(value)
			}
		}
		pill("grp:none", "Sin grupo", "")
		for _, g := range mine {
			pill("grp:"+g, app.GroupLabelOf(sh.groups.Groups, g), g)
		}
	})
	if sh.group != "" {
		if chs := sh.groupChannels(sh.group); len(chs) > 0 {
			ui.Text(c, "Canales del grupo: #"+strings.Join(chs, " #")).FontSize(12).TextColor(t.Secondary)
		}
	}
}

func (sh *teamSheet) selectedChannels() []string {
	var out []string
	for _, ch := range sh.offered() {
		if sh.selected[ch] {
			out = append(out, ch)
		}
	}
	return out
}

func (sh *teamSheet) capList() []string {
	var out []string
	for _, cp := range teamCaps {
		if sh.caps[cp] {
			out = append(out, cp)
		}
	}
	return out
}

// teamSave joins the selected channels with the chosen caps, delivery and
// outbound, and leaves the ones that were unchecked.
func (v *View) teamSave(s backend.Session) {
	sh := v.ts
	want := sh.selectedChannels()
	if len(want) == 0 && len(sh.joined) == 0 {
		sh.err = "Elige al menos un canal."
		return
	}
	if len(want) == 0 {
		v.teamLeaveAll(s)
		return
	}
	// Leaving the group first (sin grupo) takes its channels with it.
	leaveGroup := ""
	gone := []string{}
	if sh.joinedGroup != "" && sh.group == "" {
		leaveGroup = sh.joinedGroup
		gone = sh.groupChannels(leaveGroup)
	} else if sh.joinedGroup != "" && sh.group != sh.joinedGroup {
		// The daemon replaces the group and drops the old one's channels.
		gone = sh.groupChannels(sh.joinedGroup)
	}
	drop := []string{}
	for _, ch := range sh.joined {
		if !slices.Contains(want, ch) && !slices.Contains(gone, ch) {
			drop = append(drop, ch)
		}
	}
	args := proto.TeamJoinArgs{Name: s.Name, TeamJoinSpec: proto.TeamJoinSpec{Team: sh.roster.Team, Channels: want,
		Caps: sh.capList(), Delivery: teamDeliveries[sh.delivery], Outbound: teamOutbounds[sh.outbound], Group: sh.group}}
	sh.busy, sh.err = true, ""
	a := v.a
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		var err error
		if leaveGroup != "" {
			_, err = a.Backend.TeamLeaveGroup(ctx, s.HostID, s.Name, args.Team, leaveGroup)
		}
		if err == nil {
			_, err = a.Backend.TeamJoin(ctx, s.HostID, args)
		}
		if err == nil && len(drop) > 0 {
			_, err = a.Backend.TeamLeave(ctx, s.HostID, s.Name, args.Team, drop)
		}
		a.Update(func() { v.teamDone(sh, err, "Pertenencia al equipo guardada") })
	})
}

func (v *View) teamLeaveAll(s backend.Session) {
	sh := v.ts
	sh.busy, sh.err = true, ""
	a := v.a
	team := sh.roster.Team
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		_, err := a.Backend.TeamLeave(ctx, s.HostID, s.Name, team, nil)
		a.Update(func() { v.teamDone(sh, err, "La sesión salió del equipo") })
	})
}

func (v *View) teamDone(sh *teamSheet, err error, ok string) {
	sh.busy = false
	if err != nil {
		sh.err = app.TeamErrorText(err)
		return
	}
	if v.ts == sh {
		v.ts = nil
	}
	v.a.Toasts.Success(ok)
}
