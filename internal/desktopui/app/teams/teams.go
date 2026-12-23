// Package teams is the Equipo area (sidebar entry above Ajustes while some
// host has a linked team; Ajustes > Equipos before that, to create or join
// one): the team channels of every host whose
// daemon is up (design docs/design/team-channels.md): state, role and roster
// of each team, joining with an invite link, registering this computer's
// device key, inviting (admins), pausing, and the admin work of approving
// pending members and devices by signing the next roster with this computer's
// device key (internal/desktopui/teamadmin). Client only: the daemon never
// holds a signing key.
package teams

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/devicekey"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/desktopui/teamadmin"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/egoist/mygo/ui"
)

// Path is the route of the Equipo area; SettingsPath the same page opened
// from Ajustes (to create or join a first team), which keeps Ajustes
// highlighted and a back button to it.
const (
	Path         = app.TeamPath
	SettingsPath = "/settings/teams"
)

func init() {
	app.Register(app.Area{
		ID: "teams", Path: Path, Patterns: []string{Path, SettingsPath}, Title: "Equipo", Icon: kit.IconTeam,
		Section: app.SectionBottom, Order: -1,
		Visible: func(a *app.Context) bool { return a.Live.HasTeams() },
		Badge:   func(a *app.Context) int { return app.TeamAttention(a.Live) },
		New:     func(a *app.Context) app.View { return New(a) },
	})
}

// teamView is what one linked team shows (UI thread only).
type teamView struct {
	st         proto.TeamStatus
	hostKey    string // the daemon's own roster host entry
	hostLabel  string
	roster     *team.Roster
	rosterErr  string
	pending    *proto.TeamPendingResult
	pendingErr string
	// outbox are the outbound messages held for review ("Salida pendiente").
	outbox    []proto.TeamOutboxItem
	outboxErr string
	// reviewing marks the item ids being reviewed.
	reviewing map[int64]bool
	// groups are the team's groups and my part (nil: a daemon without them).
	groups *proto.TeamGroupsResult
	// projects are the remembered project directories of the team;
	// projectsOK is false for a daemon without the op.
	projects   []proto.TeamProject
	projectsOK bool
}

// hostTeams is the team list of one host.
type hostTeams struct {
	loading, loaded bool
	// at is when the last load finished; seen the fingerprint of the
	// host's live teams (backend.WatchTeams) it answered.
	at    time.Time
	seen  string
	err   string
	teams []*teamView
}

// dialog kinds.
const (
	dJoin = iota + 1
	dInvite
	dApproveMember
	dApproveDevice
	dGenesis
	dChannel
	dGroup
	dPromote
	dUnlink
	dForget
	dAddHost
	dRemoveHost
)

// dialogState is the one open dialog.
type dialogState struct {
	kind   int
	host   backend.Host
	team   *teamView
	member proto.TeamPendingMember
	device proto.TeamPendingDevice
	role   int // index into roles
	ttl    string
	link   string // join: the pasted link; invite: the created link
	user   string
	disp   string
	expiry string
	chName string // dChannel: the new channel's name
	areas  string // dApproveMember: the member's areas (comma or space separated)
	kid    string // dPromote: the device to make an admin device
	hkey   string // dAddHost / dRemoveHost: the host key
	force  bool   // dUnlink: the daemon refused once, the next click forces it
	busy   bool
	err    string
}

// roles of the role picker: label and team role.
var (
	roleLabels = []string{"Miembro", "Observador", "Invitado", "Administrador"}
	roles      = []string{team.RoleMember, team.RoleObserver, team.RoleGuest, team.RoleAdmin}
)

// View is the page state (UI thread only).
type View struct {
	a     *app.Context
	hosts map[string]*hostTeams
	dlg   *dialogState
	// groupBusy marks the group actions being signed (by team/group[/user]).
	groupBusy map[string]bool
	key       keyState
	// pollArmed: a timer will wake the page for the next periodic reload.
	pollArmed bool
	// focus is the team the route asks for ("host/team", from a request
	// card or a notification): listed first and outlined.
	focus string
	// Now is the signing clock (tests).
	Now func() time.Time
}

type keyState struct {
	loaded bool
	info   devicekey.Info
	has    bool
	err    string
}

// New builds the page.
func New(a *app.Context) *View {
	return &View{a: a, Now: time.Now, hosts: map[string]*hostTeams{}}
}

// agentdHosts are the live hosts whose daemon is up.
func (v *View) agentdHosts() []backend.HostStatus {
	var out []backend.HostStatus
	for _, h := range v.a.Live.Hosts {
		if h.State != backend.HostOnline {
			continue
		}
		if h.AgentdVer == "" && (h.Capabilities == nil || !h.Capabilities.Has("agentd")) {
			continue
		}
		out = append(out, h)
	}
	return out
}

func (v *View) loadKey() {
	v.key.loaded = true
	if v.a.DeviceKey == nil {
		v.key.err = "Este equipo no tiene almacén de claves."
		return
	}
	_, info, err := v.a.DeviceKey.Load()
	switch {
	case err == nil:
		v.key.info, v.key.has, v.key.err = info, true, ""
	case errors.Is(err, devicekey.ErrNoKey):
		v.key.has, v.key.err = false, ""
	default:
		v.key.has, v.key.err = false, err.Error()
	}
}

// ensureKey creates the device key when there is none.
func (v *View) ensureKey() (*ecdsa.PrivateKey, devicekey.Info, error) {
	if v.a.DeviceKey == nil {
		return nil, devicekey.Info{}, errors.New("este equipo no tiene almacén de claves")
	}
	k, info, err := v.a.DeviceKey.Load()
	if errors.Is(err, devicekey.ErrNoKey) {
		k, info, err = v.a.DeviceKey.Create(v.a.DeviceName())
	}
	return k, info, err
}

// load fetches the teams of one host: status, then roster and (admins and
// bootstrap members) the pending lists of each team.
func (v *View) load(hostID string) {
	d := v.hosts[hostID]
	if d == nil {
		d = &hostTeams{}
		v.hosts[hostID] = d
	}
	if d.loading {
		return
	}
	d.loading = true
	d.seen = teamsFingerprint(v.a.Live.TeamsOf(hostID))
	a := v.a
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		sts, err := a.Backend.TeamStatus(ctx, hostID)
		var list []*teamView
		for _, ts := range sts {
			st := ts
			tv := &teamView{st: st.TeamStatus, hostKey: st.HostKey, hostLabel: st.HostLabel}
			if res, e := a.Backend.TeamMembers(ctx, hostID, st.Team); e != nil {
				tv.rosterErr = app.TeamErrorText(e)
			} else if head, e := teamadmin.ParseHead(res); e != nil {
				tv.rosterErr = e.Error()
			} else {
				tv.roster = head
			}
			if st.Role == team.RoleAdmin || tv.roster == nil {
				if p, e := a.Backend.TeamPending(ctx, hostID, st.Team); e != nil {
					tv.pendingErr = app.TeamErrorText(e)
				} else {
					tv.pending = p
				}
			}
			if ob, e := a.Backend.TeamOutbox(ctx, hostID, st.Team); e != nil {
				tv.outboxErr = app.TeamErrorText(e)
			} else {
				tv.outbox = ob.Items
			}
			// Groups: best effort, an older daemon (or a device without access) has none.
			if gr, e := a.Backend.TeamGroups(ctx, hostID, st.Team); e == nil {
				tv.groups = gr
			}
			// Remembered projects: best effort too.
			if ps, e := a.Backend.TeamProjects(ctx, hostID, st.Team); e == nil {
				tv.projects, tv.projectsOK = ps, true
			}
			tv.reviewing = map[int64]bool{}
			list = append(list, tv)
		}
		a.Update(func() {
			d.loading, d.loaded, d.at = false, true, time.Now()
			if err != nil {
				d.err, d.teams = app.TeamErrorText(err), nil
				return
			}
			d.err, d.teams = "", list
		})
	})
}

func (v *View) refresh() {
	v.loadKey()
	for _, h := range v.agentdHosts() {
		v.load(h.Host.ID)
	}
}

// Build shows the page.
func (v *View) Build(c *ui.Context, r *ui.Route) {
	t := kit.Current()
	if !v.key.loaded {
		v.loadKey()
	}
	hosts := v.agentdHosts()
	v.autoRefresh(hosts)
	v.focus = r.Query("team")
	ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		refresh := func() {
			if kit.Button(c.Key("refresh"), kit.ButtonOpts{Variant: kit.Outline, Icon: kit.IconRefresh, Label: "Actualizar", Height: 32}).Clicked() {
				v.refresh()
			}
		}
		if r.Path() == SettingsPath {
			if kit.RouteHeader(c, "Equipos", "Crea un equipo o únete con un enlace de invitación", refresh) {
				v.a.Navigate("/settings")
			}
		} else {
			kit.ScreenHeader(c, "Canales, grupos y aprobaciones entre personas y agentes", "Equipo", refresh, nil)
		}
		ui.Scroll(c.Key("body")).Grow(1).MinHeight(0).Padding(12, 24, 24, 24).Children(func() {
			ui.Column(c).Gap(10).MaxWidth(820).FillWidth().Children(func() {
				v.keySection(c, t)
				if len(hosts) == 0 {
					ui.Text(c, "Ningún host con agentd conectado").FontSize(12).TextColor(t.Muted).Padding(14)
				}
				for _, hs := range hosts {
					v.hostSection(c.Key("h:"+hs.Host.ID), t, hs.Host)
				}
			})
		})
	})
	v.dialogs(c, t)
}

// PollInterval is how often the page reloads while it is shown, besides
// the reloads on team events (older daemons publish no team.pending).
var PollInterval = 15 * time.Second

// autoRefresh loads hosts never loaded, and reloads a host when its live
// teams changed (a team.pending, team.roster or team.group event refreshed
// them: new pending members or devices, group requests) or PollInterval
// passed since its last load.
func (v *View) autoRefresh(hosts []backend.HostStatus) {
	now := time.Now()
	for _, h := range hosts {
		d := v.hosts[h.Host.ID]
		switch {
		case d == nil:
			v.load(h.Host.ID)
		case d.loading || !d.loaded:
		case d.seen != teamsFingerprint(v.a.Live.TeamsOf(h.Host.ID)) || now.Sub(d.at) >= PollInterval:
			v.load(h.Host.ID)
		}
	}
	if !v.pollArmed && len(hosts) > 0 {
		v.pollArmed = true
		a := v.a
		time.AfterFunc(PollInterval, func() {
			a.Update(func() { v.pollArmed = false })
		})
	}
}

// teamsFingerprint sums up what the page shows of a host's live teams.
func teamsFingerprint(ts []backend.HostTeam) string {
	var b strings.Builder
	for _, ht := range ts {
		st := ht.Status
		b.WriteString(st.Team + "|" + st.State + "|" + st.Role + "|" + strconv.FormatUint(st.RosterVersion, 10) + "|")
		if p := ht.Pending; p != nil {
			for _, m := range p.Members {
				b.WriteString("m:" + m.User + ",")
			}
			for _, d := range p.Devices {
				b.WriteString("d:" + d.KID + ",")
			}
		}
		if g := ht.Groups; g != nil {
			for _, gr := range g.Groups {
				b.WriteString("g:" + gr.Name + "=" + strings.Join(gr.Members, ","))
				for _, r := range gr.Pending {
					b.WriteString("?" + r.User)
				}
				b.WriteString(";")
			}
		}
		b.WriteString("\n")
	}
	return b.String()
}

func group(c *ui.Context, t *kit.Tokens, fn func()) {
	ui.Column(c).Radius(14).Background(t.Surface).Border(1, t.Border).Dividers(1, t.Divider).Children(fn)
}

func (v *View) keySection(c *ui.Context, t *kit.Tokens) {
	kit.SectionLabel(c, "Clave de este equipo", t.Muted)
	group(c, t, func() {
		ui.Row(c).MinHeight(56).Padding(8, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			kit.Icon(c, kit.IconKey).FontSize(18).TextColor(t.Muted)
			ui.Column(c).Grow(1).Shrink(1).Gap(3).Children(func() {
				switch {
				case v.key.err != "":
					ui.Text(c, "No se pudo leer la clave: "+v.key.err).FontSize(13).TextColor(t.Danger)
				case v.key.has:
					ui.Text(c, "Clave de dispositivo: "+v.key.info.KID).FontSize(14).Font(kit.MonoFamily())
					lvl := v.key.info.Level
					if lvl == "" {
						lvl = "software"
					}
					ui.Text(c, "Nivel "+lvl+" · firma los cambios del equipo en este ordenador").FontSize(12).TextColor(t.Muted)
					ui.Text(c, v.keyWhere()).FontSize(12).TextColor(t.Muted)
				default:
					ui.Text(c, "Este equipo aún no tiene clave de dispositivo").FontSize(14)
					ui.Text(c, "Se crea al registrar el equipo; la clave privada no sale de este ordenador.").FontSize(12).TextColor(t.Muted)
				}
			})
		})
	})
}

// keyWhere says where the device key lives (Located stores only).
func (v *View) keyWhere() string {
	l, ok := v.a.DeviceKey.(devicekey.Located)
	if !ok {
		return ""
	}
	if kind, _ := l.Backend(); kind == devicekey.BackendKeychain {
		return "Guardada en el llavero del sistema"
	}
	return "Clave del dispositivo guardada en un fichero (no hay llavero del sistema disponible)"
}

func (v *View) hostSection(c *ui.Context, t *kit.Tokens, h backend.Host) {
	d := v.hosts[h.ID]
	allowed := h.Allows(backend.CapTeam)
	ui.Row(c).AlignItems(ui.Center).Gap(8).Margin(12, 0, 0, 0).Children(func() {
		kit.SectionLabel(c, h.Name, t.Muted).Grow(1)
		if allowed && kit.Button(c.Key("join"), kit.ButtonOpts{Variant: kit.Outline, Icon: kit.IconPlus, Label: "Unirse con enlace", Height: 32,
			Aria: "Unirse con enlace en " + h.Name}).Clicked() {
			v.dlg = &dialogState{kind: dJoin, host: h}
		}
	})
	if !allowed {
		group(c, t, func() {
			ui.Text(c, "Este dispositivo no puede gestionar equipos en "+h.Name+" (hace falta un dispositivo propio con permiso de operar).").
				FontSize(12).TextColor(t.Muted).Padding(14)
		})
		return
	}
	switch {
	case d == nil || (d.loading && !d.loaded):
		group(c, t, func() { ui.Text(c, "Cargando…").FontSize(12).TextColor(t.Muted).Padding(14) })
	case d.err != "":
		group(c, t, func() { ui.Text(c, "No se pudo leer: "+d.err).FontSize(12).TextColor(t.Muted).Padding(14) })
	case len(d.teams) == 0:
		group(c, t, func() { ui.Text(c, "Sin equipos enlazados").FontSize(12).TextColor(t.Muted).Padding(14) })
	default:
		teams := d.teams
		if i := slices.IndexFunc(teams, func(tv *teamView) bool { return h.ID+"/"+tv.st.Team == v.focus }); i > 0 {
			teams = append([]*teamView{teams[i]}, append(slices.Clone(teams[:i]), teams[i+1:]...)...)
		}
		for _, tv := range teams {
			v.teamCard(c.Key("t:"+tv.st.Team), t, h, tv)
		}
	}
}

func stateLabel(s string) string {
	switch s {
	case proto.TeamOnline:
		return "en línea"
	case proto.TeamOffline:
		return "sin conexión"
	case proto.TeamConnecting:
		return "conectando"
	case proto.TeamPaused:
		return "en pausa"
	case proto.TeamPending:
		return "pendiente"
	}
	return s
}

func roleLabel(r string) string {
	switch r {
	case team.RoleAdmin:
		return "administrador"
	case team.RoleMember:
		return "miembro"
	case team.RoleObserver:
		return "observador"
	case team.RoleGuest:
		return "invitado"
	}
	return r
}

// teamCard shows one team: its header, then what needs a decision
// (Solicitudes pendientes, Salida pendiente), the people (Miembros), the
// groups and channels, and last the device key and team settings.
func (v *View) teamCard(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView) {
	st := tv.st
	isAdmin := st.Role == team.RoleAdmin
	border := t.Border
	if h.ID+"/"+st.Team == v.focus {
		border = t.Accent
	}
	ui.Column(c).Radius(14).Background(t.Surface).Border(1, border).Dividers(1, t.Divider).Children(func() {
		ui.Column(c).Padding(12, 14).Gap(8).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
				ui.Text(c, st.Team).FontSize(15).FontWeight(600)
				kit.Pill(c, stateLabel(st.State), t.Secondary, t.Raised)
				if st.Role != "" {
					kit.Pill(c, roleLabel(st.Role), t.Secondary, t.Raised)
				}
				if st.RosterVersion > 0 {
					kit.Pill(c, "roster v"+strconv.FormatUint(st.RosterVersion, 10), t.Secondary, t.Raised)
				}
			})
			ui.Text(c, "Usuario "+st.User+" · hub "+hubLabel(st)).FontSize(12).TextColor(t.Muted)
			if st.LastError != "" {
				ui.Text(c, st.LastError).FontSize(12).TextColor(t.Danger)
			}
		})
		if tv.pending != nil && (len(tv.pending.Members) > 0 || len(tv.pending.Devices) > 0) {
			v.pendingSection(c, t, h, tv)
		} else if tv.pendingErr != "" && isAdmin {
			ui.Text(c, "No se pudo leer lo pendiente: "+tv.pendingErr).FontSize(12).TextColor(t.Muted).Padding(4, 14, 12, 14)
		}
		if len(tv.outbox) > 0 {
			v.outboxSection(c, t, h, tv)
		}
		if tv.roster != nil {
			ui.Text(c, "MIEMBROS").FontSize(11).FontWeight(600).TextColor(t.Muted).Padding(10, 14, 4, 14)
			v.membersTable(c, t, h, tv)
			v.groupsSection(c, t, h, tv)
			v.channelsSection(c, t, h, tv, isAdmin)
			v.projectsSection(c, t, h, tv)
		} else if tv.rosterErr != "" {
			ui.Text(c, "Sin roster: "+tv.rosterErr).FontSize(12).TextColor(t.Muted).Padding(4, 14, 12, 14)
		}
		ui.Column(c).Padding(10, 14, 12, 14).Gap(8).Children(func() {
			ui.Text(c, "ESTE DISPOSITIVO Y AJUSTES").FontSize(11).FontWeight(600).TextColor(t.Muted)
			if tv.roster != nil {
				txt, warn := keyStateText(v.keyState(tv))
				col := t.Secondary
				if warn {
					col = t.Waiting
				}
				ui.Text(c, txt).FontSize(12).TextColor(col).LineHeight(1.4).Label("Clave de este ordenador: " + txt)
				v.rekeySection(c, t, h, tv)
			}
			ui.Row(c).Gap(8).Wrap().Children(func() {
				v.teamButtons(c, h, tv, isAdmin)
			})
		})
	})
}

func (v *View) teamButtons(c *ui.Context, h backend.Host, tv *teamView, isAdmin bool) {
	st := tv.st
	name := st.Team
	state := v.keyState(tv)
	if (state == teamadmin.KeyNone || state == teamadmin.KeyUnlisted) && kit.Button(c.Key("reg"), kit.ButtonOpts{Variant: kit.Outline, Icon: kit.IconKey, Label: "Registrar este equipo", Height: 32,
		Aria: "Registrar este equipo en " + name}).Clicked() {
		v.registerDevice(h, tv)
	}
	if isAdmin && kit.Button(c.Key("invite"), kit.ButtonOpts{Variant: kit.Outline, Icon: kit.IconPlus, Label: "Invitar", Height: 32,
		Aria: "Invitar a " + name}).Clicked() {
		v.dlg = &dialogState{kind: dInvite, host: h, team: tv, ttl: "10m"}
	}
	if tv.roster == nil && st.Role == "" {
		if kit.Button(c.Key("genesis"), kit.ButtonOpts{Variant: kit.Primary, Label: "Crear equipo", Height: 32,
			Aria: "Crear equipo " + name}).Clicked() {
			v.dlg = &dialogState{kind: dGenesis, host: h, team: tv, user: st.User, disp: st.User}
		}
	}
	if st.State == proto.TeamPaused {
		if kit.Button(c.Key("resume"), kit.ButtonOpts{Variant: kit.Outline, Label: "Reanudar", Height: 32,
			Aria: "Reanudar " + name}).Clicked() {
			v.pause(h, tv, false)
		}
	} else if kit.Button(c.Key("pause"), kit.ButtonOpts{Variant: kit.Outline, Label: "Pausar", Height: 32,
		Aria: "Pausar " + name}).Clicked() {
		v.pause(h, tv, true)
	}
	// relay_url came with team_unlink: a daemon without it has no such op.
	if st.RelayURL != "" && kit.Button(c.Key("unlink"), kit.ButtonOpts{Variant: kit.Danger, Label: "Desvincular", Height: 32,
		Aria: "Desvincular " + name}).Clicked() {
		v.dlg = &dialogState{kind: dUnlink, host: h, team: tv}
	}
}

// hubLabel names the hub of a team: the relay it is reached through and the
// start of its route, so that teams on different hubs can be told apart.
func hubLabel(st proto.TeamStatus) string {
	u, err := url.Parse(st.RelayURL)
	if err != nil || u.Host == "" {
		return st.HubRoute
	}
	route := st.HubRoute
	if len(route) > 8 {
		route = route[:8] + "…"
	}
	return route + " en " + u.Host
}

// keyState is where this computer's device key stands in tv.
func (v *View) keyState(tv *teamView) string {
	kid := ""
	if v.key.has {
		kid = v.key.info.KID
	}
	return teamadmin.KeyState(tv.roster, kid, tv.pending)
}

// keyStateText explains a key state and says what to do (warn = this
// computer cannot sign roster changes yet).
func keyStateText(state string) (string, bool) {
	switch state {
	case teamadmin.KeyAdmin:
		return "Este ordenador es un dispositivo administrador: puede firmar altas y cambios del equipo.", false
	case teamadmin.KeyMember:
		return "Este ordenador está en el roster sin permiso de administrador: firma grupos y consultas, pero no altas. " +
			"Para aprobar miembros usa un dispositivo administrador (la app móvil) o que otro administrador de escritorio pulse «Hacer administrador».", true
	case teamadmin.KeyPending:
		return "Este ordenador está registrado y pendiente: un administrador tiene que aprobar el dispositivo (p. ej. desde la app móvil).", true
	}
	return "Este ordenador aún no está registrado en el equipo: pulsa «Registrar este equipo» y pide a un administrador que lo apruebe.", true
}

func (v *View) membersTable(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView) {
	r := tv.roster
	canPromote := v.key.has && teamadmin.CheckAdmin(r, v.key.info.KID) == nil
	for _, m := range r.Body.Members {
		cc := c.Key("m:" + m.User)
		ui.Row(cc).MinHeight(52).Padding(8, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(cc).Grow(1).Shrink(1).Gap(3).Children(func() {
				ui.Row(cc).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
					ui.Text(cc, m.User).FontSize(14).Font(kit.MonoFamily())
					if m.Display != "" && m.Display != m.User {
						ui.Text(cc, m.Display).FontSize(14)
					}
					kit.Pill(cc, roleLabel(m.Role), t.Secondary, t.Raised)
				})
				ui.Text(cc, memberDetail(m)).FontSize(12).TextColor(t.Muted)
			})
		})
		if !canPromote || m.Role != team.RoleAdmin {
			continue
		}
		for _, d := range m.Devices {
			if d.Admin {
				continue
			}
			d := d
			name := d.Name
			if name == "" {
				name = d.KID
			}
			dc := cc.Key("pr:" + d.KID)
			ui.Row(dc).Padding(0, 14, 8, 14).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(dc, "Dispositivo «"+name+"» sin permiso de administrador").FontSize(12).TextColor(t.Muted).Grow(1)
				if kit.Button(dc.Key("promote"), kit.ButtonOpts{Variant: kit.Outline, Label: "Hacer administrador", Height: 30, FontSize: 12.5,
					Aria: "Hacer administrador el dispositivo " + name}).Clicked() {
					v.dlg = &dialogState{kind: dPromote, host: h, team: tv, kid: d.KID, disp: name}
				}
			})
		}
	}
}

func memberDetail(m team.Member) string {
	var parts []string
	var devs []string
	for _, d := range m.Devices {
		s := d.Name
		if s == "" {
			s = d.KID
		}
		if d.Admin {
			s += " (admin)"
		}
		devs = append(devs, s)
	}
	if len(devs) > 0 {
		parts = append(parts, "Dispositivos: "+strings.Join(devs, ", "))
	} else {
		parts = append(parts, "Sin dispositivos")
	}
	var hosts []string
	for _, h := range m.Hosts {
		if h.Label != "" {
			hosts = append(hosts, h.Label)
		} else {
			hosts = append(hosts, h.Key[:8])
		}
	}
	if len(hosts) > 0 {
		parts = append(parts, "Hosts: "+strings.Join(hosts, ", "))
	}
	if len(m.Areas) > 0 {
		parts = append(parts, "Áreas: "+strings.Join(m.Areas, ", "))
	}
	return strings.Join(parts, " · ")
}

func (v *View) pendingSection(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView) {
	ui.Column(c).Padding(10, 14, 4, 14).Gap(2).Children(func() {
		kit.SectionLabel(c, "Solicitudes pendientes", t.Waiting)
		if tv.roster != nil {
			if err := teamadmin.CheckAdminPending(tv.roster, v.keyKID(), tv.pending); err != nil {
				ui.Text(c, err.Error()).FontSize(12).TextColor(t.Waiting).LineHeight(1.4)
			}
		}
	})
	for _, m := range tv.pending.Members {
		m := m
		cc := c.Key("pm:" + m.User)
		ui.Row(cc).MinHeight(52).Padding(8, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(cc).Grow(1).Shrink(1).Gap(3).Children(func() {
				ui.Text(cc, "Miembro pendiente: "+m.User).FontSize(14)
				ui.Text(cc, strings.TrimSpace(m.Display+" · host "+m.HostLabel)).FontSize(12).TextColor(t.Muted)
			})
			if tv.roster != nil && kit.Button(cc.Key("ok"), kit.ButtonOpts{Variant: kit.Primary, Label: "Aprobar", Height: 34,
				Aria: "Aprobar a " + m.User}).Clicked() {
				v.dlg = &dialogState{kind: dApproveMember, host: h, team: tv, member: m}
			}
		})
	}
	for _, d := range tv.pending.Devices {
		d := d
		cc := c.Key("pd:" + d.KID)
		ui.Row(cc).MinHeight(52).Padding(8, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(cc).Grow(1).Shrink(1).Gap(3).Children(func() {
				ui.Text(cc, "Dispositivo pendiente de "+d.User+": "+d.Name).FontSize(14)
				lvl := d.Level
				if lvl == "" {
					lvl = "software"
				}
				ui.Text(cc, d.KID+" · nivel "+lvl).FontSize(12).Font(kit.MonoFamily()).TextColor(t.Muted)
			})
			if tv.roster != nil && kit.Button(cc.Key("ok"), kit.ButtonOpts{Variant: kit.Primary, Label: "Aprobar", Height: 34,
				Aria: "Aprobar dispositivo " + d.KID}).Clicked() {
				v.dlg = &dialogState{kind: dApproveDevice, host: h, team: tv, device: d}
			}
		})
	}
}

// outboxSection is "Salida pendiente": the messages of sessions whose outbound
// mode is "Revisar", held until the owner approves or drops them.
func (v *View) outboxSection(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView) {
	oc := c.Key("outbox:" + tv.st.Team)
	ui.Column(oc).Padding(10, 14, 4, 14).Gap(2).Children(func() {
		kit.SectionLabel(oc, "Salida pendiente", t.Muted)
		ui.Text(oc, "Mensajes de tus sesiones al equipo que esperan tu aprobación antes de salir.").FontSize(12).TextColor(t.Muted)
	})
	for _, it := range tv.outbox {
		it := it
		ic := oc.Key("ob:" + strconv.FormatInt(it.ID, 10))
		ui.Row(ic).MinHeight(52).Padding(8, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Column(ic).Grow(1).Shrink(1).Gap(3).Children(func() {
				head := it.Name + " → " + it.To
				ui.Text(ic, head).FontSize(14).Font(kit.MonoFamily()).SingleLine().Ellipsis("…")
				if it.Subject != "" {
					ui.Text(ic, it.Subject).FontSize(13).FontWeight(500)
				}
				ui.Text(ic, it.Body).FontSize(12.5).TextColor(t.Secondary).LineHeight(1.4).MaxLines(4).Ellipsis("…")
			})
			busy := tv.reviewing[it.ID]
			id := strconv.FormatInt(it.ID, 10)
			if kit.Button(ic.Key("drop"), kit.ButtonOpts{Variant: kit.Outline, Label: "Descartar", Height: 34, Disabled: busy,
				Aria: "Descartar mensaje " + id}).Clicked() && !busy {
				v.reviewOutbox(h, tv, it, proto.TeamReviewDrop)
			}
			if kit.Button(ic.Key("ok"), kit.ButtonOpts{Variant: kit.Primary, Label: "Aprobar", Height: 34, Disabled: busy,
				Aria: "Aprobar mensaje " + id}).Clicked() && !busy {
				v.reviewOutbox(h, tv, it, proto.TeamReviewApprove)
			}
		})
	}
}

func (v *View) reviewOutbox(h backend.Host, tv *teamView, it proto.TeamOutboxItem, action string) {
	a := v.a
	tv.reviewing[it.ID] = true
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		_, err := a.Backend.TeamOutboxReview(ctx, h.ID, it.ID, action)
		a.Update(func() {
			delete(tv.reviewing, it.ID)
			if err != nil {
				v.fail("No se pudo revisar el mensaje", err)
				return
			}
			if action == proto.TeamReviewApprove {
				a.Toasts.Success("Mensaje aprobado: sale al equipo")
			} else {
				a.Toasts.Success("Mensaje descartado")
			}
			v.load(h.ID)
		})
	})
}

// --- actions ---

func (v *View) fail(title string, err error) {
	v.a.Toasts.Error(title, app.TeamErrorText(err))
}

func (v *View) registerDevice(h backend.Host, tv *teamView) {
	a := v.a
	name := tv.st.Team
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		_, info, err := v.ensureKey()
		var res *proto.TeamDeviceAddResult
		if err == nil {
			res, err = a.Backend.TeamDeviceAdd(ctx, h.ID, name, info.Pub(), a.DeviceName(), info.HW, info.Level)
		}
		a.Update(func() {
			v.loadKey()
			if err != nil {
				v.fail("No se pudo registrar este equipo", err)
				return
			}
			a.Toasts.Success("Equipo registrado (" + res.KID + "): " + res.State)
			v.load(h.ID)
		})
	})
}

func (v *View) pause(h backend.Host, tv *teamView, pause bool) {
	a := v.a
	name := tv.st.Team
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		var err error
		if pause {
			_, err = a.Backend.TeamPause(ctx, h.ID, name)
		} else {
			_, err = a.Backend.TeamResume(ctx, h.ID, name)
		}
		a.Update(func() {
			if err != nil {
				v.fail("No se pudo cambiar el estado del equipo", err)
				return
			}
			v.load(h.ID)
		})
	})
}

// --- dialogs ---

func (v *View) dialogs(c *ui.Context, t *kit.Tokens) {
	d := v.dlg
	if d == nil {
		return
	}
	open := true
	switch d.kind {
	case dJoin:
		v.joinDialog(c, t, d, &open)
	case dInvite:
		v.inviteDialog(c, t, d, &open)
	case dApproveMember, dApproveDevice:
		v.approveDialog(c, t, d, &open)
	case dGenesis:
		v.genesisDialog(c, t, d, &open)
	case dChannel:
		v.channelDialog(c, t, d, &open)
	case dGroup:
		v.groupDialog(c, t, d, &open)
	case dPromote:
		v.promoteDialog(c, t, d, &open)
	case dUnlink:
		v.unlinkDialog(c, t, d, &open)
	case dForget:
		v.forgetDialog(c, t, d, &open)
	case dAddHost, dRemoveHost:
		v.hostKeyDialog(c, t, d, &open)
	}
	if !open && !d.busy {
		v.dlg = nil
	}
}

func cancelBtn(c *ui.Context, open *bool, label string) {
	if kit.Button(c.Key("dlg-cancel"), kit.ButtonOpts{Variant: kit.Outline, Label: label, Height: 36}).Clicked() {
		*open = false
	}
}

func errLine(c *ui.Context, t *kit.Tokens, s string) {
	if s != "" {
		ui.Text(c, s).FontSize(12.5).TextColor(t.Danger)
	}
}

func (v *View) joinDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	kit.Dialog(c.Key("join-dialog"), open, kit.DialogOpts{Title: "Unirse a un equipo", Width: 520,
		Description: "Pega el enlace agentd://team?… que generó un administrador. Quedarás pendiente hasta que firme tu alta.",
		Body: func() {
			kit.Field(c, "Enlace de invitación", func() {
				kit.Input(c.Key("join-link"), &d.link, "agentd://team?v=1&…", true).Label("Enlace de invitación").AutoFocus()
			})
			kit.Field(c, "Usuario (opcional)", func() { kit.Input(c.Key("join-user"), &d.user, "", false).Label("Usuario (opcional)") })
			kit.Field(c, "Nombre visible (opcional)", func() { kit.Input(c.Key("join-disp"), &d.disp, "", false).Label("Nombre visible (opcional)") })
			errLine(c, t, d.err)
		},
		Footer: func() {
			cancelBtn(c, open, "Cancelar")
			label := "Unirse"
			if d.busy {
				label = "Uniéndose…"
			}
			if kit.Button(c.Key("join-go"), kit.ButtonOpts{Variant: kit.Primary, Label: label, Aria: "Confirmar unirse", Height: 36,
				Disabled: d.busy || strings.TrimSpace(d.link) == ""}).Clicked() && !d.busy {
				v.doJoin(d)
			}
		}})
}

func (v *View) doJoin(d *dialogState) {
	d.busy, d.err = true, ""
	a := v.a
	link, user, disp, host := strings.TrimSpace(d.link), strings.TrimSpace(d.user), strings.TrimSpace(d.disp), d.host
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		res, err := a.Backend.TeamJoinLink(ctx, host.ID, link, user, disp)
		a.Update(func() {
			d.busy = false
			if err != nil {
				d.err = app.TeamErrorText(err)
				return
			}
			if v.dlg == d {
				v.dlg = nil
			}
			a.Toasts.Success("Enlazado con " + res.Team + ": pendiente de aprobación")
			v.load(host.ID)
		})
	})
}

func (v *View) inviteDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	kit.Dialog(c.Key("invite-dialog"), open, kit.DialogOpts{Title: "Invitar a " + d.team.st.Team, Width: 520,
		Description: "El enlace es de un solo uso y lleva un código secreto: compártelo solo con la persona invitada.",
		Body: func() {
			if d.link != "" {
				kit.CodeBox(c, d.link)
				ui.Text(c, "Caduca: "+d.expiry).FontSize(12).TextColor(t.Muted)
				return
			}
			kit.Field(c, "Rol", func() {
				kit.Segmented(c.Key("invite-role"), &d.role, roleLabels, nil)
			})
			kit.Field(c, "Validez (p. ej. 10m, 2h, 1d)", func() { kit.Input(c.Key("invite-ttl"), &d.ttl, "10m", true).Label("Validez") })
			errLine(c, t, d.err)
		},
		Footer: func() {
			if d.link != "" {
				if kit.Button(c.Key("invite-copy"), kit.ButtonOpts{Variant: kit.Primary, Icon: kit.IconCopy, Label: "Copiar enlace", Height: 36}).Clicked() {
					c.WriteClipboard(d.link)
					v.a.Toasts.Success("Enlace copiado")
				}
				cancelBtn(c, open, "Cerrar")
				return
			}
			cancelBtn(c, open, "Cancelar")
			label := "Crear invitación"
			if d.busy {
				label = "Creando…"
			}
			if kit.Button(c.Key("invite-go"), kit.ButtonOpts{Variant: kit.Primary, Label: label, Height: 36, Disabled: d.busy}).Clicked() && !d.busy {
				v.doInvite(d)
			}
		}})
}

func (v *View) doInvite(d *dialogState) {
	d.busy, d.err = true, ""
	a := v.a
	host, name, role, ttl := d.host, d.team.st.Team, roles[d.role], strings.TrimSpace(d.ttl)
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		res, err := a.Backend.TeamInvite(ctx, host.ID, name, role, ttl)
		a.Update(func() {
			d.busy = false
			if err != nil {
				d.err = app.TeamErrorText(err)
				return
			}
			d.link, d.expiry = res.Link, res.Expires
		})
	})
}

func (v *View) approveDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	member := d.kind == dApproveMember
	title := "Aprobar dispositivo " + d.device.KID
	if member {
		title = "Aprobar a " + d.member.User
	}
	notAdmin := teamadmin.CheckAdminPending(d.team.roster, v.keyKID(), d.team.pending)
	kit.Dialog(c.Key("approve-dialog"), open, kit.DialogOpts{Title: title, Width: 520,
		Description: "Se firmará el roster v" + strconv.FormatUint(d.team.roster.Body.Version+1, 10) +
			" con la clave de este equipo; los demás daemons lo verifican antes de aceptarlo.",
		Body: func() {
			if notAdmin != nil {
				ui.Text(c, notAdmin.Error()).FontSize(13).TextColor(t.Danger)
				return
			}
			if member {
				ui.Text(c, strings.TrimSpace(d.member.User+" · "+d.member.Display)+" · host "+d.member.HostLabel).FontSize(13)
				kit.Field(c, "Rol", func() { kit.Segmented(c.Key("approve-role"), &d.role, roleLabels, nil) })
				kit.Field(c, "Áreas (opcional, p. ej. db, infra/*)", func() {
					kit.Input(c.Key("approve-areas"), &d.areas, "db, infra/*", false).Label("Áreas")
				})
			} else {
				ui.Text(c, "Dispositivo "+d.device.Name+" de "+d.device.User).FontSize(13)
			}
			errLine(c, t, d.err)
		},
		Footer: func() {
			cancelBtn(c, open, "Cancelar")
			label := "Firmar y aprobar"
			if d.busy {
				label = "Firmando…"
			}
			if kit.Button(c.Key("approve-go"), kit.ButtonOpts{Variant: kit.Primary, Label: label, Aria: "Confirmar firmar y aprobar", Height: 36,
				Disabled: d.busy || notAdmin != nil}).Clicked() && !d.busy && notAdmin == nil {
				v.doApprove(d)
			}
		}})
}

func (v *View) doApprove(d *dialogState) {
	d.busy, d.err = true, ""
	a := v.a
	host, tv := d.host, d.team
	member, mem, dev, role := d.kind == dApproveMember, d.member, d.device, roles[d.role]
	areas := splitAreas(d.areas)
	now := v.Now()
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		err := func() error {
			priv, info, err := v.ensureKey()
			if err != nil {
				return err
			}
			// Fresh head and pending list: sign against what the daemon has now.
			res, err := a.Backend.TeamMembers(ctx, host.ID, tv.st.Team)
			if err != nil {
				return err
			}
			head, err := teamadmin.ParseHead(res)
			if err != nil {
				return err
			}
			pend, err := a.Backend.TeamPending(ctx, host.ID, tv.st.Team)
			if err != nil {
				return err
			}
			if err := teamadmin.CheckAdminPending(head, info.KID, pend); err != nil {
				return err
			}
			var body teamadmin.Update
			if member {
				body, err = teamadmin.AddMember(head, mem, pend.Devices, role, areas...)
				if err != nil {
					return err
				}
			} else if body, err = teamadmin.AddDevice(head, dev); err != nil {
				return err
			}
			next, err := teamadmin.Sign(priv, head, body, now)
			if err != nil {
				return err
			}
			_, err = a.Backend.TeamRosterPropose(ctx, host.ID, tv.st.Team, next.Statement, next.Body)
			return err
		}()
		a.Update(func() {
			d.busy = false
			if err != nil {
				d.err = app.TeamErrorText(err)
				var na *teamadmin.NotAdminError
				if errors.As(err, &na) {
					d.err = na.Reason
				}
				return
			}
			if v.dlg == d {
				v.dlg = nil
			}
			a.Toasts.Success("Roster firmado y enviado")
			v.load(host.ID)
		})
	})
}

func (v *View) genesisDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	kit.Dialog(c.Key("genesis-dialog"), open, kit.DialogOpts{Title: "Crear equipo " + d.team.st.Team, Width: 520,
		Description: "Se firma el roster inicial (v1): tú como administrador, este daemon como host y este equipo como dispositivo de administrador.",
		Body: func() {
			kit.Field(c, "Nombre visible", func() { kit.Input(c.Key("genesis-disp"), &d.disp, d.user, false).Label("Nombre visible") })
			errLine(c, t, d.err)
		},
		Footer: func() {
			cancelBtn(c, open, "Cancelar")
			label := "Firmar y crear"
			if d.busy {
				label = "Firmando…"
			}
			if kit.Button(c.Key("genesis-go"), kit.ButtonOpts{Variant: kit.Primary, Label: label, Aria: "Confirmar firmar y crear", Height: 36,
				Disabled: d.busy}).Clicked() && !d.busy {
				v.doGenesis(d)
			}
		}})
}

func (v *View) doGenesis(d *dialogState) {
	d.busy, d.err = true, ""
	a := v.a
	host, tv := d.host, d.team
	user, disp := d.user, strings.TrimSpace(d.disp)
	if disp == "" {
		disp = user
	}
	now := v.Now()
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		err := func() error {
			priv, info, err := v.ensureKey()
			if err != nil {
				return err
			}
			hostKey, label := tv.hostKey, tv.hostLabel
			body, err := teamadmin.GenesisBody(tv.st.Team, user, disp, hostKey, label, info, a.DeviceName())
			if err != nil {
				return err
			}
			next, err := teamadmin.Sign(priv, nil, teamadmin.FromBody(body), now)
			if err != nil {
				return err
			}
			_, err = a.Backend.TeamRosterPropose(ctx, host.ID, tv.st.Team, next.Statement, next.Body)
			return err
		}()
		a.Update(func() {
			d.busy = false
			v.loadKey()
			if err != nil {
				d.err = app.TeamErrorText(err)
				return
			}
			if v.dlg == d {
				v.dlg = nil
			}
			a.Toasts.Success("Equipo creado: roster v1 firmado")
			v.load(host.ID)
		})
	})
}

// channelDetail describes who a channel is for.
func channelDetail(ch team.Channel) string {
	who := "todo el equipo"
	if !(len(ch.Members) == 0 || (len(ch.Members) == 1 && ch.Members[0] == "*")) {
		who = "Miembros: " + strings.Join(ch.Members, ", ")
	}
	if ch.Group != "" {
		who += " · grupo " + ch.Group
	}
	if ch.Frozen {
		who += " · congelado"
	}
	return who
}

// channelsSection lists the roster channels; admins can add one.
func (v *View) channelsSection(c *ui.Context, t *kit.Tokens, h backend.Host, tv *teamView, isAdmin bool) {
	ui.Row(c).Padding(8, 14, 4, 14).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "CANALES").FontSize(11).FontWeight(600).TextColor(t.Muted).Grow(1)
		if isAdmin && kit.Button(c.Key("addchan"), kit.ButtonOpts{Variant: kit.Outline, Icon: kit.IconPlus, Label: "Añadir canal", Height: 32,
			Aria: "Añadir canal a " + tv.st.Team}).Clicked() {
			v.dlg = &dialogState{kind: dChannel, host: h, team: tv}
		}
	})
	gch := groupChannelRows(tv)
	if len(tv.roster.Body.Channels) == 0 && len(gch) == 0 {
		ui.Text(c, "Sin canales: los agentes no pueden unirse a ninguno todavía. Añade uno, o crea un grupo (cada grupo trae su canal).").
			FontSize(12).TextColor(t.Muted).Padding(0, 14, 8, 14)
		return
	}
	for _, ch := range tv.roster.Body.Channels {
		if ch.Group != "" {
			continue // listed with its group below
		}
		cc := c.Key("ch:" + ch.Name)
		ui.Row(cc).MinHeight(40).Padding(6, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(cc, "#"+ch.Name).FontSize(14).Font(kit.MonoFamily())
			ui.Text(cc, channelDetail(ch)).FontSize(12).TextColor(t.Muted)
		})
	}
	for _, r := range gch {
		cc := c.Key("gch:" + r.name)
		ui.Row(cc).MinHeight(40).Padding(6, 14).Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(cc, "#"+r.name).FontSize(14).Font(kit.MonoFamily())
			ui.Text(cc, r.detail).FontSize(12).TextColor(t.Muted)
		})
	}
}

type groupChannelRow struct{ name, detail string }

// groupChannelRows are the channels of the team's groups: each group's
// implicit #<group> (created with the group, as in the mobile app: design
// §18.6) and the roster channels placed in a group. Without groups (an
// older daemon) the roster's group channels.
func groupChannelRows(tv *teamView) []groupChannelRow {
	var out []groupChannelRow
	seen := map[string]bool{}
	if tv.groups != nil {
		for _, g := range tv.groups.Groups {
			for _, ch := range g.Channels {
				if seen[ch] {
					continue
				}
				seen[ch] = true
				d := "canal del grupo " + app.GroupLabel(g)
				if ch == g.Name {
					d += " (creado con el grupo; solo sus miembros)"
				}
				out = append(out, groupChannelRow{ch, d})
			}
		}
	}
	if tv.roster != nil {
		for _, ch := range tv.roster.Body.Channels {
			if ch.Group != "" && !seen[ch.Name] {
				seen[ch.Name] = true
				out = append(out, groupChannelRow{ch.Name, channelDetail(ch)})
			}
		}
	}
	return out
}

func (v *View) channelDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	notAdmin := teamadmin.CheckAdminPending(d.team.roster, v.keyKID(), d.team.pending)
	kit.Dialog(c.Key("channel-dialog"), open, kit.DialogOpts{Title: "Añadir canal a " + d.team.st.Team, Width: 520,
		Description: "Se firmará el roster v" + strconv.FormatUint(d.team.roster.Body.Version+1, 10) +
			" con la clave de este equipo. El canal es de todo el equipo.",
		Body: func() {
			if notAdmin != nil {
				ui.Text(c, notAdmin.Error()).FontSize(13).TextColor(t.Danger)
				return
			}
			kit.Field(c, "Nombre del canal (a-z, 0-9, . _ -)", func() {
				kit.Input(c.Key("channel-name"), &d.chName, "general", true).Label("Nombre del canal")
			})
			errLine(c, t, d.err)
		},
		Footer: func() {
			cancelBtn(c, open, "Cancelar")
			label := "Firmar y añadir"
			if d.busy {
				label = "Firmando…"
			}
			if kit.Button(c.Key("channel-go"), kit.ButtonOpts{Variant: kit.Primary, Label: label, Aria: "Confirmar firmar y añadir canal", Height: 36,
				Disabled: d.busy || notAdmin != nil}).Clicked() && !d.busy && notAdmin == nil {
				v.doChannel(d)
			}
		}})
}

func (v *View) doChannel(d *dialogState) {
	d.busy, d.err = true, ""
	a := v.a
	host, tv, name := d.host, d.team, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(d.chName), "#"))
	now := v.Now()
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		err := func() error {
			priv, info, err := v.ensureKey()
			if err != nil {
				return err
			}
			res, err := a.Backend.TeamMembers(ctx, host.ID, tv.st.Team)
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
			body, err := teamadmin.AddChannel(head, name)
			if err != nil {
				return err
			}
			next, err := teamadmin.Sign(priv, head, body, now)
			if err != nil {
				return err
			}
			_, err = a.Backend.TeamRosterPropose(ctx, host.ID, tv.st.Team, next.Statement, next.Body)
			return err
		}()
		a.Update(func() {
			d.busy = false
			if err != nil {
				d.err = app.TeamErrorText(err)
				var na *teamadmin.NotAdminError
				if errors.As(err, &na) {
					d.err = na.Reason
				}
				a.Toasts.Error("No se pudo añadir el canal", d.err)
				return
			}
			if v.dlg == d {
				v.dlg = nil
			}
			a.Toasts.Success("Canal #" + name + " añadido: roster firmado y enviado")
			v.load(host.ID)
		})
	})
}

// keyKID is this computer's device key id ("" = none).
func (v *View) keyKID() string {
	if v.key.has {
		return v.key.info.KID
	}
	return ""
}

// splitAreas parses the areas field (comma or space separated).
func splitAreas(s string) []string {
	var out []string
	for _, a := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if a = strings.TrimSpace(a); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// unlinkDialog confirms "Desvincular": this host leaves the team.
func (v *View) unlinkDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	name := d.team.st.Team
	kit.Dialog(c.Key("unlink-dialog"), open, kit.DialogOpts{Title: "Desvincular «" + name + "»", Width: 520,
		Description: "Este host sale del equipo: sus sesiones dejan los canales, los mensajes sin enviar se descartan y las consultas " +
			"abiertas se cancelan. Los mensajes recibidos se conservan. Para volver hará falta otra invitación.",
		Body: func() {
			if d.force {
				ui.Text(c, "Este es el único host administrador del equipo. Si lo desvinculas, nadie podrá invitar ni aprobar miembros.").
					FontSize(12.5).TextColor(t.Danger).LineHeight(1.4)
			}
			errLine(c, t, d.err)
		},
		Footer: func() {
			cancelBtn(c, open, "Cancelar")
			label := "Desvincular"
			switch {
			case d.busy:
				label = "Desvinculando…"
			case d.force:
				label = "Desvincular de todos modos"
			}
			if kit.Button(c.Key("unlink-go"), kit.ButtonOpts{Variant: kit.Danger, Label: label, Aria: "Confirmar desvincular", Height: 36,
				Disabled: d.busy}).Clicked() && !d.busy {
				v.doUnlink(d)
			}
		}})
}

func (v *View) doUnlink(d *dialogState) {
	d.busy, d.err = true, ""
	a := v.a
	hostID, name, force := d.host.ID, d.team.st.Team, d.force
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		res, err := a.Backend.TeamUnlink(ctx, hostID, name, force)
		a.Update(func() {
			d.busy = false
			if proto.CodeOf(err) == proto.CodeConflict && !force {
				d.force = true
				return
			}
			if err != nil {
				d.err = app.TeamErrorText(err)
				return
			}
			if v.dlg == d {
				v.dlg = nil
			}
			msg := "Host desvinculado de " + name
			if res.InRoster {
				msg += ": pide a un administrador que lo quite del roster"
			}
			a.Toasts.Success(msg)
			v.load(hostID)
		})
	})
}

// promoteDialog is "Hacer administrador": roster N+1 marks a non-admin
// device of an admin member as an admin device.
func (v *View) promoteDialog(c *ui.Context, t *kit.Tokens, d *dialogState, open *bool) {
	if d.team == nil || d.team.roster == nil {
		*open = false
		return
	}
	kit.Dialog(c.Key("promote-dialog"), open, kit.DialogOpts{Title: "Hacer administrador «" + d.disp + "»", Width: 520,
		Description: "Se firmará el roster v" + strconv.FormatUint(d.team.roster.Body.Version+1, 10) +
			" con la clave de este ordenador: el dispositivo podrá firmar altas y cambios del equipo.",
		Body: func() { errLine(c, t, d.err) },
		Footer: func() {
			cancelBtn(c, open, "Cancelar")
			label := "Firmar"
			if d.busy {
				label = "Firmando…"
			}
			if kit.Button(c.Key("promote-go"), kit.ButtonOpts{Variant: kit.Primary, Label: label, Aria: "Confirmar hacer administrador", Height: 36,
				Disabled: d.busy}).Clicked() && !d.busy {
				v.doPromote(d)
			}
		}})
}

func (v *View) doPromote(d *dialogState) {
	d.busy, d.err = true, ""
	a := v.a
	tv, kid, hostID := d.team, d.kid, d.host.ID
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
			body, err := teamadmin.PromoteDevice(head, kid)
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
			a.Toasts.Success("Dispositivo «" + d.disp + "» ahora es administrador: roster firmado y enviado")
			v.load(hostID)
		})
	})
}
