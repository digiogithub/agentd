package teams

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/egoist/mygo/ui"
)

// Grupos of a team (design docs/design/team-channels.md §18): the groups the
// daemon folds from the roster and the hub ledger, with Unirse / Solicitar /
// Salir, Crear grupo and, for owners and admins, the pending requests with
// Aprobar / Denegar. Every action signs a group statement with this
// computer's device key (backend) and the page reloads.

// joinModes are the join modes of the create dialog, in label order.
var (
	joinLabels = []string{"Abierto", "Aprobación", "Cerrado"}
	joinModes  = []string{proto.TeamGroupJoinOpen, proto.TeamGroupJoinApproval, proto.TeamGroupJoinClosed}
	joinHelp   = []string{
		"Cualquier miembro del equipo se une directamente.",
		"Cada solicitud la aprueba un propietario (o un admin).",
		"Nadie se une desde la app: solo un admin en el roster.",
	}
)

// groupsSection lists the groups of a team under its channels.
func (v *View) groupsSection(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView) {
	gs := tv.groups
	if gs == nil {
		return
	}
	operate := h.Allows(backend.CapOperate) && h.Allows(backend.CapTeam)
	ui.Row(c).Padding(8, 14, 4, 14).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "GRUPOS").FontSize(11).FontWeight(600).TextColor(t.Muted).Grow(1)
		if operate && gs.CanCreate && kit.Button(c.Key("addgroup"), kit.ButtonOpts{Variant: kit.Outline, Icon: kit.IconPlus, Label: "Crear grupo", Height: 32,
			Aria: "Crear grupo en " + tv.st.Team}).Clicked() {
			v.dlg = &dialogState{kind: dGroup, host: h, team: tv}
		}
	})
	if operate && !gs.CanCreate {
		ui.Text(c, "En este equipo solo los admins crean grupos.").FontSize(12).TextColor(t.Muted).Padding(0, 14, 4, 14)
	}
	if len(gs.Groups) == 0 {
		ui.Text(c, "Aún no hay grupos.").FontSize(12).TextColor(t.Muted).Padding(0, 14, 8, 14)
		return
	}
	for _, g := range gs.Groups {
		v.groupRow(c.Key("grp:"+tv.st.Team+"/"+g.Name), t, h, tv, g, operate)
	}
}

func (v *View) groupRow(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView, g proto.TeamGroup, operate bool) {
	gs := tv.groups
	me := gs.Self.User
	member := slices.Contains(g.Members, me)
	owner := slices.Contains(g.Owners, me)
	requested := !member && slices.ContainsFunc(g.Pending, func(r proto.TeamGroupRequest) bool { return r.User == me })
	pinned := member && slices.Contains(g.Pinned, me)
	label := app.GroupLabel(g)
	key := tv.st.Team + "/" + g.Name
	busy := v.groupBusy[key]
	members := strconv.Itoa(len(g.Members)) + " miembros"
	if len(g.Members) == 1 {
		members = "1 miembro"
	}
	// Admins decide any request; owners those of their groups.
	decide := operate && (owner || tv.st.Role == team.RoleAdmin)
	ui.Column(c).Padding(8, 14).Gap(6).Children(func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
			ui.Text(c, label).FontSize(14).FontWeight(500)
			if g.Display != "" && g.Display != g.Name {
				ui.Text(c, g.Name).FontSize(12).Font(kit.MonoFamily()).TextColor(t.Muted)
			}
			kit.Pill(c, app.GroupJoinLabel(g.Join), t.Secondary, t.Raised)
			if g.Source == team.GroupSourceRoster {
				kit.Pill(c, "del roster", t.Secondary, t.Raised)
			}
			switch {
			case owner:
				kit.Pill(c, "tú: propietario", t.Secondary, t.Raised)
			case member:
				kit.Pill(c, "tú: miembro", t.Secondary, t.Raised)
			case requested:
				kit.Pill(c, "tú: solicitado", t.Secondary, t.Raised)
			}
		})
		detail := members
		if len(g.Owners) > 0 {
			detail += " · propietarios: " + strings.Join(g.Owners, ", ")
		}
		ui.Text(c, detail).FontSize(12).TextColor(t.Muted)
		if len(g.Members) > 0 {
			ui.Text(c, "Miembros: "+strings.Join(g.Members, ", ")).FontSize(12).TextColor(t.Muted).LineHeight(1.4)
		}
		if len(g.Pinned) > 0 {
			ui.Text(c, "Fijados por el roster: "+strings.Join(g.Pinned, ", ")).FontSize(12).TextColor(t.Muted)
		}
		if len(g.Channels) > 0 {
			ui.Text(c, "#"+strings.Join(g.Channels, " #")).FontSize(12).Font(kit.MonoFamily()).TextColor(t.Secondary)
		}
		if operate {
			btn := func(id string, variant kit.Variant, text, aria string) bool {
				if busy {
					text = "Firmando…"
				}
				return kit.Button(c.Key(id), kit.ButtonOpts{Variant: variant, Label: text, Height: 32, FontSize: 13, Disabled: busy, Aria: aria}).Clicked() && !busy
			}
			ui.Row(c).Gap(8).Wrap().GapY(6).Children(func() {
				switch {
				case pinned:
					ui.Text(c, "El roster te fija en este grupo: solo un admin puede sacarte.").FontSize(12).TextColor(t.Muted)
				case member:
					if btn("leave", kit.Outline, "Salir", "Salir del grupo "+label) {
						v.groupAct(h, tv, key, label, "", func(ctx context.Context) (*proto.TeamGroupStatementResult, error) {
							return v.a.Backend.TeamGroupLeave(ctx, h.ID, tv.st.Team, g.Name)
						})
					}
				case requested:
					if btn("withdraw", kit.Outline, "Retirar solicitud", "Retirar la solicitud para "+label) {
						v.groupAct(h, tv, key, label, "", func(ctx context.Context) (*proto.TeamGroupStatementResult, error) {
							return v.a.Backend.TeamGroupLeave(ctx, h.ID, tv.st.Team, g.Name)
						})
					}
				case g.Join == proto.TeamGroupJoinClosed:
					ui.Text(c, "Grupo cerrado: solo un admin puede añadirte en el roster.").FontSize(12).TextColor(t.Muted)
				default:
					text, aria := "Unirme", "Unirme al grupo "+label
					if g.Join == proto.TeamGroupJoinApproval {
						text, aria = "Solicitar unirme", "Solicitar unirme al grupo "+label
					}
					if btn("join", kit.Primary, text, aria) {
						v.groupAct(h, tv, key, label, "", func(ctx context.Context) (*proto.TeamGroupStatementResult, error) {
							return v.a.Backend.TeamGroupJoin(ctx, h.ID, tv.st.Team, g.Name)
						})
					}
				}
			})
		}
		if decide {
			for _, r := range g.Pending {
				if r.User == me {
					continue
				}
				r := r
				rc := c.Key("req:" + r.User)
				ui.Row(rc).Gap(8).AlignItems(ui.Center).Wrap().Padding(4, 0).Children(func() {
					ui.Text(rc, "@"+r.User+" pide entrar").FontSize(13).Grow(1)
					rkey := key + "/" + r.User
					rb := v.groupBusy[rkey]
					if kit.Button(rc.Key("ok"), kit.ButtonOpts{Variant: kit.Primary, Label: "Aprobar", Height: 32, FontSize: 13, Disabled: rb,
						Aria: "Aprobar a " + r.User + " en " + label}).Clicked() && !rb {
						v.groupAct(h, tv, rkey, label, r.User, func(ctx context.Context) (*proto.TeamGroupStatementResult, error) {
							return v.a.Backend.TeamGroupApprove(ctx, h.ID, tv.st.Team, g.Name, r.User, true)
						})
					}
					if kit.Button(rc.Key("no"), kit.ButtonOpts{Variant: kit.Danger, Label: "Denegar", Height: 32, FontSize: 13, Disabled: rb,
						Aria: "Denegar a " + r.User + " en " + label}).Clicked() && !rb {
						v.groupAct(h, tv, rkey, label, r.User, func(ctx context.Context) (*proto.TeamGroupStatementResult, error) {
							return v.a.Backend.TeamGroupApprove(ctx, h.ID, tv.st.Team, g.Name, r.User, false)
						})
					}
				})
			}
		}
	})
}

// groupAct runs a signed group action off the UI thread; the result is a
// toast, the page reloads afterwards.
func (v *View) groupAct(h backend.Host, tv *teamView, key, label, user string,
	fn func(ctx context.Context) (*proto.TeamGroupStatementResult, error)) {
	a := v.a
	if v.groupBusy == nil {
		v.groupBusy = map[string]bool{}
	}
	v.groupBusy[key] = true
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		res, err := fn(ctx)
		a.Update(func() {
			delete(v.groupBusy, key)
			if err != nil {
				a.Toasts.Error("No se pudo firmar el cambio de grupo", app.GroupErrText(err))
				return
			}
			a.Toasts.Success(app.GroupResultText(res.State, label, user))
			v.load(h.ID)
		})
	})
}

// groupDialog is "Crear grupo": name (a-z, 0-9, . _ -, not taken), optional
// display name and join mode.
func (v *View) groupDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(d.chName), "#"))
	taken := false
	if d.team.groups != nil {
		for _, g := range d.team.groups.Groups {
			taken = taken || g.Name == name
		}
	}
	if d.team.roster != nil {
		for _, ch := range d.team.roster.Body.Channels {
			taken = taken || ch.Name == name
		}
	}
	problem := ""
	switch {
	case name != "" && !team.ValidName(name):
		problem = "El nombre usa a-z, 0-9, punto, guion y guion bajo (hasta 64)."
	case taken:
		problem = "Ya hay un grupo o canal con ese nombre."
	case !team.ValidGroupDisplay(d.disp):
		problem = "El nombre visible no es válido."
	}
	ok := name != "" && problem == "" && !d.busy
	kit.Dialog(c.Key("group-dialog"), open, kit.DialogOpts{Title: "Crear grupo en " + d.team.st.Team, Width: 520,
		Description: "Se firma con este dispositivo; quedas como propietario y el grupo tiene su canal #" + func() string {
			if name == "" {
				return "nombre"
			}
			return name
		}() + ".",
		Body: func() {
			kit.Field(c, "Nombre (a-z, 0-9, . _ -)", func() {
				kit.Input(c.Key("group-name"), &d.chName, "backend, ops-db", true).Label("Nombre del grupo")
			})
			kit.Field(c, "Nombre visible (opcional)", func() {
				kit.Input(c.Key("group-display"), &d.disp, "Backend", false).Label("Nombre visible del grupo")
			})
			kit.Field(c, "Quién entra", func() {
				kit.Segmented(c.Key("group-join"), &d.role, joinLabels, nil)
			})
			ui.Text(c, joinHelp[d.role]).FontSize(12).TextColor(t.Muted)
			errLine(c, t, problem)
			errLine(c, t, d.err)
		},
		Footer: func() {
			cancelBtn(c, open, "Cancelar")
			label := "Firmar y crear"
			if d.busy {
				label = "Firmando…"
			}
			if kit.Button(c.Key("group-go"), kit.ButtonOpts{Variant: kit.Primary, Label: label, Aria: "Confirmar firmar y crear grupo", Height: 36,
				Disabled: !ok}).Clicked() && ok {
				v.doGroup(d, name)
			}
		}})
}

func (v *View) doGroup(d *dialogState, name string) {
	d.busy, d.err = true, ""
	a := v.a
	host, tv, display, join := d.host, d.team, strings.TrimSpace(d.disp), joinModes[d.role]
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		res, err := a.Backend.TeamGroupCreate(ctx, host.ID, tv.st.Team, name, display, join)
		a.Update(func() {
			d.busy = false
			if err != nil {
				d.err = app.GroupErrText(err)
				a.Toasts.Error("No se pudo crear el grupo", d.err)
				return
			}
			if v.dlg == d {
				v.dlg = nil
			}
			label := display
			if label == "" {
				label = name
			}
			a.Toasts.Success(app.GroupResultText(res.State, label, ""))
			v.load(host.ID)
		})
	})
}
