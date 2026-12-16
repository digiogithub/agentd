package teams

import (
	"context"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
)

// Proyectos recordados of a team (AGED-US-0079): the project directories whose
// new agents the daemon offers the team (and group, channels) they had before.
// "Recordar" makes the join automatic (no question), "Olvidar" drops the memory.
// A daemon without the ops (or a device without access) shows no section.

// projectsSection lists the remembered projects of a team.
func (v *View) projectsSection(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView) {
	if !tv.projectsOK {
		return
	}
	operate := h.Allows(backend.CapOperate) && h.Allows(backend.CapTeam)
	ui.Text(c, "PROYECTOS RECORDADOS").FontSize(11).FontWeight(600).TextColor(t.Muted).Padding(10, 14, 4, 14)
	if len(tv.projects) == 0 {
		ui.Text(c, "Ningún proyecto recordado").FontSize(12).TextColor(t.Muted).Padding(0, 14, 8, 14)
		return
	}
	for _, p := range tv.projects {
		v.projectRow(c.Key("prj:"+tv.st.Team+"/"+p.Dir), t, h, tv, p, operate)
	}
}

func (v *View) projectRow(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView, p proto.TeamProject, operate bool) {
	key := h.ID + "/" + tv.st.Team + "/" + p.Dir
	busy := v.groupBusy[key]
	ui.Column(c).Padding(8, 14).Gap(4).Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Gap(2).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, p.Dir).Font(kit.MonoFamily()).FontSize(13).SingleLine().Ellipsis("…")
				detail := "#" + strings.Join(p.Channels, " #")
				if len(p.Channels) == 0 {
					detail = "sin canales"
				}
				if p.Group != "" {
					detail = "grupo " + p.Group + " · " + detail
				}
				ui.Text(c, detail).FontSize(12).TextColor(t.Muted).LineHeight(1.4)
				if p.LastSession != "" {
					ui.Text(c, "Último agente: "+p.LastSession).FontSize(12).TextColor(t.Muted)
				}
			})
			if !operate {
				return
			}
			on := p.Remember
			ui.Text(c, "Recordar").FontSize(12.5).TextColor(t.Secondary).Shrink(0)
			if kit.Toggle(c.Key("remember"), &on, "Recordar "+p.Dir+": unirse sin preguntar") && !busy {
				v.projectSet(h, tv, key, p.Dir, on)
			}
			if kit.Button(c.Key("forget"), kit.ButtonOpts{Variant: kit.Outline, Label: "Olvidar", Height: 32, FontSize: 13, Disabled: busy,
				Aria: "Olvidar el proyecto " + p.Dir}).Clicked() && !busy {
				v.dlg = &dialogState{kind: dForget, host: h, team: tv, user: p.Dir}
			}
		})
		if operate {
			text := "Los agentes nuevos de este proyecto preguntan si se unen al equipo."
			if p.Remember {
				text = "Los agentes nuevos de este proyecto se unen al equipo sin preguntar."
			}
			ui.Text(c, text).FontSize(11.5).TextColor(t.Muted)
		}
	})
}

func (v *View) projectSet(h backend.Host, tv *teamView, key, dir string, remember bool) {
	a := v.a
	if v.groupBusy == nil {
		v.groupBusy = map[string]bool{}
	}
	v.groupBusy[key] = true
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		_, err := a.Backend.TeamProjectSet(ctx, h.ID, dir, remember)
		a.Update(func() {
			delete(v.groupBusy, key)
			if err != nil {
				a.Toasts.Error("No se pudo cambiar el proyecto", app.TeamErrorText(err))
			}
			v.load(h.ID)
		})
	})
}

// forgetDialog confirms dropping the memory of a project (d.user = its dir).
func (v *View) forgetDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	kit.Dialog(c.Key("forget-dialog"), open, kit.DialogOpts{Title: "Olvidar el proyecto", Width: 480,
		Description: d.user + ": el daemon dejará de recordar el equipo, el grupo y los canales de este proyecto. Sus agentes actuales no cambian.",
		Body:        func() { errLine(c, t, d.err) },
		Footer: func() {
			cancelBtn(c, open, "Cancelar")
			label := "Olvidar"
			if d.busy {
				label = "Olvidando…"
			}
			if kit.Button(c.Key("forget-go"), kit.ButtonOpts{Variant: kit.Danger, Label: label, Aria: "Confirmar olvidar el proyecto", Height: 36,
				Disabled: d.busy}).Clicked() && !d.busy {
				v.doForget(d)
			}
		}})
}

func (v *View) doForget(d *dialogState) {
	d.busy, d.err = true, ""
	a := v.a
	hostID, dir := d.host.ID, d.user
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		err := a.Backend.TeamProjectForget(ctx, hostID, dir)
		a.Update(func() {
			d.busy = false
			if err != nil {
				d.err = app.TeamErrorText(err)
				return
			}
			if v.dlg == d {
				v.dlg = nil
			}
			a.Toasts.Success("Proyecto olvidado")
			v.load(hostID)
		})
	})
}
