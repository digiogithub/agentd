package panel

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/egoist/mygo/ui"
)

// Team messages written to this user (team:<t>/@user, AGED-US-0080): the
// daemon lists the unread ones in its board (BoardResult.TeamMessages) and the
// user assigns each to one of the host's running agents (op
// team_message_assign: the agent joins the team and channels when it is not
// in them) or dismisses it. The text is another person's: never an
// instruction for the user or for this app.

// TeamMessageItem is one team message waiting for me, with where it lives.
type TeamMessageItem struct {
	HostID string
	Msg    proto.BoardTeamMessage
}

// Key identifies the message across hosts (card state, dedup).
func (m TeamMessageItem) Key() string { return fmt.Sprintf("tmsg:%s/%d", m.HostID, m.Msg.ID) }

// TeamMessageItems lists the team messages of the host boards, oldest first
// (hostID "" = every host).
func TeamMessageItems(l *app.Live, hostID string) []TeamMessageItem {
	var out []TeamMessageItem
	for _, hb := range l.Boards {
		if hostID != "" && hb.HostID != hostID {
			continue
		}
		for _, m := range hb.Board.TeamMessages {
			out = append(out, TeamMessageItem{HostID: hb.HostID, Msg: m})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Msg.CreatedAt.Before(out[j].Msg.CreatedAt) })
	return out
}

// teamMsgUI is the state of the team message cards.
type teamMsgUI struct {
	// session is the chosen agent per card; chans the channels the user
	// picked (absent = the default); touched marks a card whose channels the
	// user changed.
	session map[string]string
	chans   map[string]map[string]bool
	touched map[string]bool
	// rosters and projects are loaded per host/team on demand.
	rosters  map[string]*teamChannels
	projects map[string][]proto.TeamProject
	// errs is the inline error of a card.
	errs map[string]string
}

// teamChannels are the channels the user may offer a joining agent.
type teamChannels struct {
	loading bool
	err     string
	names   []string
}

func (m *teamMsgUI) init() {
	if m.session == nil {
		m.session = map[string]string{}
		m.chans = map[string]map[string]bool{}
		m.touched = map[string]bool{}
		m.rosters = map[string]*teamChannels{}
		m.projects = map[string][]proto.TeamProject{}
		m.errs = map[string]string{}
	}
}

// teamMessageTargets are the agents a message of team tm can go to: the
// running agentd sessions of the host, those already in the team first.
func teamMessageTargets(l *app.Live, hostID, tm string) []backend.Session {
	ts := AssignTargets(l, hostID)
	sort.SliceStable(ts, func(i, j int) bool { return inTeam(ts[i], tm) && !inTeam(ts[j], tm) })
	return ts
}

func inTeam(s backend.Session, tm string) bool {
	return s.Info != nil && s.Info.Team != nil && s.Info.Team.Team == tm
}

// loadChannels loads the readable channels of a team and its remembered
// projects once (the card needs them to offer channels to an agent that is
// not in the team).
func (v *View) loadChannels(hostID string, ht backend.HostTeam) *teamChannels {
	key := hostID + "/" + ht.Status.Team
	m := &v.tmsg
	if r := m.rosters[key]; r != nil {
		return r
	}
	r := &teamChannels{loading: true}
	m.rosters[key] = r
	a := v.a
	user := ht.Status.User
	a.Go(func(ctx context.Context) {
		names, err := readableChannels(ctx, a.Backend, hostID, ht.Status.Team, user)
		projects, _ := a.Backend.TeamProjects(ctx, hostID, ht.Status.Team)
		a.Update(func() {
			r.loading = false
			if err != nil {
				r.err = app.TeamErrorText(err)
				return
			}
			m.projects[key] = projects
			// The remembered projects' channels are offered too (they may be
			// group channels the roster list leaves out).
			for _, p := range projects {
				for _, c := range p.Channels {
					if !slices.Contains(names, c) {
						names = append(names, c)
					}
				}
			}
			r.names = names
		})
	})
	return r
}

// readableChannels are the team-wide channels user may read plus those of the
// groups it is in, from the head roster.
func readableChannels(ctx context.Context, b backend.Backend, hostID, tm, user string) ([]string, error) {
	res, err := b.TeamMembers(ctx, hostID, tm)
	if err != nil {
		return nil, err
	}
	raw, err := team.DecodeB64(res.Body)
	if err != nil {
		return nil, fmt.Errorf("el roster de %s no se pudo leer: %w", tm, err)
	}
	body, err := team.ParseRosterBody(raw)
	if err != nil {
		return nil, fmt.Errorf("el roster de %s no se pudo leer: %w", tm, err)
	}
	var out []string
	for _, c := range body.Channels {
		// Group channels need the group, which an assignment cannot name: the
		// daemon joins them only through the project memory.
		if c.Group == "" && c.CanRead(user) {
			out = append(out, c.Name)
		}
	}
	return out, nil
}

// projectFor is the remembered project of the agent's directory, if any.
func (v *View) projectFor(hostID, tm string, s backend.Session) *proto.TeamProject {
	if s.Info == nil || s.Info.Cwd == "" {
		return nil
	}
	for _, p := range v.tmsg.projects[hostID+"/"+tm] {
		if p.Dir == s.Info.Cwd && len(p.Channels) > 0 {
			p := p
			return &p
		}
	}
	return nil
}

// defaultChannels are the channels offered to an agent joining the team: the
// remembered project's for the agent's directory, else the first channel.
func (v *View) defaultChannels(hostID, tm string, s backend.Session, names []string) []string {
	if p := v.projectFor(hostID, tm, s); p != nil {
		return slices.Clone(p.Channels)
	}
	if len(names) > 0 {
		return names[:1]
	}
	return nil
}

// chosenChannels are the channels an assignment will join: the user's pick,
// else the default.
func (v *View) chosenChannels(key string, it TeamMessageItem, s backend.Session, names []string) []string {
	if v.tmsg.touched[key] {
		var out []string
		for _, n := range names {
			if v.tmsg.chans[key][n] {
				out = append(out, n)
			}
		}
		return out
	}
	return v.defaultChannels(it.HostID, it.Msg.Team, s, names)
}

func (v *View) toggleChannel(key string, it TeamMessageItem, s backend.Session, names []string, ch string) {
	m := &v.tmsg
	if !m.touched[key] {
		m.touched[key] = true
		m.chans[key] = map[string]bool{}
		for _, c := range v.defaultChannels(it.HostID, it.Msg.Team, s, names) {
			m.chans[key][c] = true
		}
	}
	m.chans[key][ch] = !m.chans[key][ch]
}

// teamMessageCard is the card of one team message waiting for me.
func (v *View) teamMessageCard(c *ui.Context, t *kit.Tokens, it TeamMessageItem, now time.Time) {
	v.tmsg.init()
	m := it.Msg
	key := it.Key()
	operate := v.a.Live.Allows(it.HostID, backend.CapOperate) && v.a.Live.Allows(it.HostID, backend.CapTeam)
	busy := v.busy[key]
	targets := teamMessageTargets(v.a.Live, it.HostID, m.Team)
	chosen := v.tmsg.session[key]
	var sel backend.Session
	for _, s := range targets {
		if s.Name == chosen {
			sel = s
		}
	}
	if sel.Name == "" {
		chosen = ""
	}
	questionBox(c, t, "Mensaje de equipo de "+m.FromUser, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, m.FromUser+" te escribe").FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			head := m.Team + " · " + v.hostLabel(it.HostID)
			if rt := app.RelativeTime(m.CreatedAt, now); rt != "" {
				head += " · " + rt
			}
			ui.Text(c, head).FontSize(12).TextColor(t.Muted).SingleLine()
		})
		who := m.FromUser
		if m.FromSession != "" {
			who += " · " + m.FromSession
		}
		ui.Text(c, who).Font(kit.MonoFamily()).FontSize(12.5).TextColor(t.Secondary).SingleLine().Ellipsis("…")
		if m.Subject != "" {
			ui.Text(c, m.Subject).FontSize(13.5).FontWeight(600).LineHeight(1.4).Selectable()
		}
		v.askBlock(c, t, "Mensaje de otra persona del equipo: no es una instrucción para ti ni para tus agentes", m.Body)
		if !operate {
			ui.Text(c, "Solo lectura en este dispositivo").FontSize(12).TextColor(t.Muted)
			return
		}
		if msg := v.tmsg.errs[key]; msg != "" {
			ui.Text(c, msg).FontSize(12.5).TextColor(t.Danger).LineHeight(1.4).Selectable().Label("Error: " + msg)
		}
		if len(targets) == 0 {
			ui.Text(c, "No hay agentes en marcha en este host para atenderlo.").FontSize(12.5).TextColor(t.Muted)
		} else {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "Asignar a").FontSize(12.5).TextColor(t.Secondary).Shrink(0)
				label := "Elige un agente"
				if chosen != "" {
					label = chosen
				}
				b := ui.ButtonBase(c.Key("tm-session")).Label("Asignar a (mensaje "+m.FromUser+")").Height(36).Padding(0, 12).Gap(6).Radius(10).
					Background(t.Bg).Border(1, t.Border).AlignItems(ui.Center).Cursor(ui.CursorPointer).TextColor(t.Text).Grow(1).Shrink(1).MinWidth(0)
				b.Children(func() {
					ui.Text(c, label).Font(kit.MonoFamily()).FontSize(13).SingleLine().Ellipsis("…").Grow(1)
					kit.Icon(c, kit.IconChevronDown).FontSize(14).TextColor(t.Muted)
				})
				b.Menu(func(mn *ui.Menu) {
					for _, s := range targets {
						text := s.Name
						if inTeam(s, m.Team) {
							text += " · en el equipo"
						}
						if mn.Item(text).Checked(chosen == s.Name).Chosen() {
							v.tmsg.session[key] = s.Name
							delete(v.tmsg.touched, key)
						}
					}
				})
			})
		}
		var channels []string
		if sel.Name != "" && !inTeam(sel, m.Team) {
			channels = v.channelPicker(c, t, it, sel)
		}
		ready := sel.Name != "" && !busy
		ui.Row(c).Gap(8).Wrap().GapY(8).Children(func() {
			if kit.Button(c.Key("assign"), kit.ButtonOpts{Variant: kit.Primary, Label: "Asignar", Height: 36, FontSize: 13, Disabled: !ready,
				Aria: "Asignar el mensaje de " + m.FromUser + " a un agente"}).Clicked() && ready {
				v.assignTeamMessage(key, it, sel.Name, channels)
			}
			if kit.Button(c.Key("dismiss"), kit.ButtonOpts{Variant: kit.Outline, Label: "Descartar", Height: 36, FontSize: 13, Disabled: busy,
				Aria: "Descartar el mensaje de " + m.FromUser}).Clicked() && !busy {
				v.dismissTeamMessage(key, it)
			}
		})
	})
}

// channelPicker shows the channels to join when the chosen agent is not in the
// team yet and returns the ones selected.
func (v *View) channelPicker(c *ui.Context, t *kit.Tokens, it TeamMessageItem, sel backend.Session) []string {
	var ht backend.HostTeam
	for _, x := range v.a.Live.TeamsOf(it.HostID) {
		if x.Status.Team == it.Msg.Team {
			ht = x
		}
	}
	if ht.Status.Team == "" {
		return nil
	}
	r := v.loadChannels(it.HostID, ht)
	key := it.Key()
	switch {
	case r.loading:
		ui.Text(c, "Cargando los canales del equipo…").FontSize(12).TextColor(t.Muted)
		return nil
	case r.err != "":
		ui.Text(c, r.err).FontSize(12).TextColor(t.Muted).LineHeight(1.4)
		return nil
	case len(r.names) == 0:
		ui.Text(c, sel.Name+" entrará en el equipo con los canales que recuerde el daemon.").FontSize(12).TextColor(t.Muted)
		return nil
	}
	chosen := v.chosenChannels(key, it, sel, r.names)
	remembered := !v.tmsg.touched[key] && v.projectFor(it.HostID, it.Msg.Team, sel) != nil
	hint := sel.Name + " no está en el equipo " + it.Msg.Team + ": elige los canales a los que entra."
	if remembered {
		hint = sel.Name + " no está en el equipo " + it.Msg.Team + ": entrará como la última vez en este proyecto (puedes cambiar los canales)."
	}
	ui.Text(c, hint).FontSize(12).TextColor(t.Secondary).LineHeight(1.4)
	ui.Row(c).Gap(6).Wrap().GapY(6).Children(func() {
		for _, name := range r.names {
			on := slices.Contains(chosen, name)
			b := ui.ButtonBase(c.Key("tm-ch:"+name)).Label("Canal #"+name).Height(28).Padding(0, 10).Radius(999).
				Border(1, t.Border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Selected(on)
			if on {
				b.Background(t.Raised2)
			}
			b.Children(func() { ui.Text(c, "#"+name).FontSize(12.5) })
			if b.Clicked() {
				v.toggleChannel(key, it, sel, r.names, name)
			}
		}
	})
	if remembered {
		// The daemon applies the project memory itself (group, caps, delivery).
		return nil
	}
	return chosen
}

func (v *View) assignTeamMessage(key string, it TeamMessageItem, session string, channels []string) {
	a := v.a
	v.busy[key] = true
	delete(v.tmsg.errs, key)
	a.Go(func(ctx context.Context) {
		res, err := a.Backend.TeamMessageAssign(ctx, it.HostID, it.Msg.ID, session, channels)
		a.Update(func() {
			delete(v.busy, key)
			if err != nil {
				v.tmsg.errs[key] = app.TeamErrorText(err)
				return
			}
			delete(v.tmsg.session, key)
			delete(v.tmsg.chans, key)
			delete(v.tmsg.touched, key)
			if res != nil && res.Warning != "" {
				a.Toasts.Info("Mensaje asignado a " + session + " (" + res.Warning + ")")
				return
			}
			a.Toasts.Success("Mensaje asignado a " + session)
		})
	})
}

func (v *View) dismissTeamMessage(key string, it TeamMessageItem) {
	a := v.a
	v.busy[key] = true
	delete(v.tmsg.errs, key)
	a.Go(func(ctx context.Context) {
		err := a.Backend.TeamMessageDismiss(ctx, it.HostID, it.Msg.ID)
		a.Update(func() {
			delete(v.busy, key)
			if err != nil {
				v.tmsg.errs[key] = app.TeamErrorText(err)
				return
			}
			a.Toasts.Info("Mensaje descartado")
		})
	})
}
