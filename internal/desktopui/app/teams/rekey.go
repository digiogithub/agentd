package teams

import (
	"context"
	"strconv"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/desktopui/teamadmin"
	"github.com/digiogithub/agentd/internal/team"
)

// Host key rotation (agentd relay rekey): the daemon prepares a next key
// (team_status.next_host_key); an admin device adds it under this host's
// member while the current key still links; after `agentd relay rekey
// commit` the previous key is removed. Only the roster side lives here: the
// key itself never leaves the daemon.

// shortKey is the start of a host key, enough to tell keys apart.
func shortKey(k string) string {
	if len(k) > 10 {
		return k[:10] + "…"
	}
	return k
}

// otherOwnHosts are this member's hosts other than the key in use and the
// prepared one: after a rotation, the previous key of this host (or another
// computer of the same user).
func otherOwnHosts(tv *teamView) []team.Host {
	m, ok := tv.roster.Body.MemberByUser(tv.st.User)
	if !ok {
		return nil
	}
	var out []team.Host
	for _, h := range m.Hosts {
		if h.Key != tv.st.HostKey && h.Key != tv.st.NextHostKey {
			out = append(out, h)
		}
	}
	return out
}

func (v *View) rekeySection(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView) {
	st := tv.st
	canSign := v.key.has && teamadmin.CheckAdmin(tv.roster, v.key.info.KID) == nil
	inUse := false
	if m, ok := tv.roster.Body.MemberByHostKey(st.HostKey); ok && m.User == st.User {
		inUse = true
	}
	if st.NextHostKey != "" {
		owner, listed := tv.roster.Body.MemberByHostKey(st.NextHostKey)
		listed = listed && owner.User == st.User
		ui.Column(c.Key("rekey")).Gap(6).Children(func() {
			if listed {
				ui.Text(c, "Rotación de la clave del host: la clave nueva ("+shortKey(st.NextHostKey)+") ya está en el roster. "+
					"Actívala en este host con «agentd relay rekey commit».").FontSize(12).TextColor(t.Secondary).LineHeight(1.4)
				return
			}
			ui.Text(c, "Rotación de la clave del host: hay una clave nueva preparada ("+shortKey(st.NextHostKey)+"). "+
				"Añádela al roster antes de activarla, o este host dejará de entrar en el equipo.").FontSize(12).TextColor(t.Waiting).LineHeight(1.4)
			if !canSign {
				ui.Text(c, "Hace falta un dispositivo administrador para firmarlo.").FontSize(12).TextColor(t.Muted)
				return
			}
			if kit.Button(c.Key("rekey-add"), kit.ButtonOpts{Variant: kit.Primary, Icon: kit.IconKey, Label: "Añadir la clave nueva", Height: 32,
				Aria: "Añadir la clave nueva del host a " + st.Team}).Clicked() {
				v.dlg = &dialogState{kind: dAddHost, host: h, team: tv, hkey: st.NextHostKey, disp: st.HostLabel}
			}
		})
	}
	if !inUse || !canSign {
		return
	}
	for _, oh := range otherOwnHosts(tv) {
		label := oh.Label
		if label == "" {
			label = shortKey(oh.Key)
		}
		hc := c.Key("oldhost:" + oh.Key)
		ui.Row(hc).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(hc, "Otro host de "+st.User+": «"+label+"» (clave "+shortKey(oh.Key)+")").FontSize(12).TextColor(t.Muted).Grow(1)
			if kit.Button(hc.Key("rm"), kit.ButtonOpts{Variant: kit.Outline, Label: "Quitar del roster", Height: 30, FontSize: 12.5,
				Aria: "Quitar el host " + label + " del roster"}).Clicked() {
				v.dlg = &dialogState{kind: dRemoveHost, host: h, team: tv, hkey: oh.Key, disp: label}
			}
		})
	}
}

func (v *View) hostKeyDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	if d.team == nil || d.team.roster == nil {
		*open = false
		return
	}
	add := d.kind == dAddHost
	title, desc := "Quitar el host «"+d.disp+"»", "Si es la clave anterior de este host, ya no hace falta. Si ese host sigue en uso, dejará de conectarse al equipo."
	if add {
		title, desc = "Añadir la clave nueva del host", "La clave "+shortKey(d.hkey)+" se añade a los hosts de "+d.team.st.User+
			" junto a la actual. Después actívala con «agentd relay rekey commit» y quita la anterior."
	}
	kit.Dialog(c.Key("hostkey-dialog"), open, kit.DialogOpts{Title: title, Width: 520,
		Description: "Se firmará el roster v" + strconv.FormatUint(d.team.roster.Body.Version+1, 10) + " con la clave de este ordenador. " + desc,
		Body:        func() { errLine(c, t, d.err) },
		Footer: func() {
			cancelBtn(c, open, "Cancelar")
			label := "Firmar"
			if d.busy {
				label = "Firmando…"
			}
			if kit.Button(c.Key("hostkey-go"), kit.ButtonOpts{Variant: kit.Primary, Label: label, Aria: "Confirmar " + title, Height: 36,
				Disabled: d.busy}).Clicked() && !d.busy {
				v.doHostKey(d)
			}
		}})
}

func (v *View) doHostKey(d *dialogState) {
	d.busy, d.err = true, ""
	a := v.a
	tv, hostID, add, key, label, user := d.team, d.host.ID, d.kind == dAddHost, d.hkey, d.disp, d.team.st.User
	now := v.Now()
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		err := func() error {
			priv, info, err := v.ensureKey()
			if err != nil {
				return err
			}
			res, err := a.Backend.TeamMembers(ctx, hostID, tv.st.Team)
			if err != nil {
				return err
			}
			head, err := teamadmin.ParseHead(res)
			if err != nil {
				return err
			}
			if err := teamadmin.CheckAdmin(head, info.KID); err != nil {
				return err
			}
			var body teamadmin.Update
			if add {
				body, err = teamadmin.AddHost(head, user, key, label)
			} else {
				body, err = teamadmin.RemoveHost(head, user, key)
			}
			if err != nil {
				return err
			}
			next, err := teamadmin.Sign(priv, head, body, now)
			if err != nil {
				return err
			}
			_, err = a.Backend.TeamRosterPropose(ctx, hostID, tv.st.Team, next.Statement, next.Body)
			return err
		}()
		a.Update(func() {
			d.busy = false
			if err != nil {
				d.err = app.TeamErrorText(err)
				return
			}
			if v.dlg == d {
				v.dlg = nil
			}
			if add {
				a.Toasts.Success("Clave nueva añadida al roster: actívala con «agentd relay rekey commit»")
			} else {
				a.Toasts.Success("Host «" + label + "» quitado del roster")
			}
			v.load(hostID)
		})
	})
}
