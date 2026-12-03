package session

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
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
	joined   []string
	selected map[string]bool
	caps     map[string]bool
	delivery int
	outbound int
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
	v.loadTeam(s)
}

func (v *View) loadTeam(s backend.Session) {
	a := v.a
	sh := v.ts
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		r, err := a.Backend.TeamRoster(ctx, s.HostID, s.Name)
		a.Update(func() {
			if v.ts != sh {
				return
			}
			sh.loading = false
			if err != nil {
				sh.err = app.ErrorText(err)
				return
			}
			sh.setRoster(r)
		})
	})
}

func (sh *teamSheet) setRoster(r *proto.TeamRosterResult) {
	sh.roster, sh.err = r, ""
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
				v.teamBody(c, t, sh)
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

func (v *View) teamBody(c *ui.Context, t *kit.Tokens, sh *teamSheet) {
	r := sh.roster
	if len(sh.joined) > 0 {
		ui.Text(c, "Unida a #"+strings.Join(sh.joined, " #")).FontSize(13).TextColor(t.Secondary)
	} else {
		ui.Text(c, "Esta sesión no está en ningún canal.").FontSize(13).TextColor(t.Muted)
	}
	kit.SectionLabel(c, "Canales", t.Muted)
	if len(r.TeamChannels) == 0 {
		ui.Text(c, "El roster no define canales.").FontSize(13).TextColor(t.Muted)
	}
	for _, ch := range r.TeamChannels {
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

func (sh *teamSheet) selectedChannels() []string {
	var out []string
	for _, ch := range sh.roster.TeamChannels {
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
	drop := []string{}
	for _, ch := range sh.joined {
		if !slices.Contains(want, ch) {
			drop = append(drop, ch)
		}
	}
	args := proto.TeamJoinArgs{Name: s.Name, TeamJoinSpec: proto.TeamJoinSpec{Team: sh.roster.Team, Channels: want,
		Caps: sh.capList(), Delivery: teamDeliveries[sh.delivery], Outbound: teamOutbounds[sh.outbound]}}
	sh.busy, sh.err = true, ""
	a := v.a
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		_, err := a.Backend.TeamJoin(ctx, s.HostID, args)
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
		sh.err = app.ErrorText(err)
		return
	}
	if v.ts == sh {
		v.ts = nil
	}
	v.a.Toasts.Success(ok)
}
