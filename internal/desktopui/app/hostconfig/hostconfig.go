// Package hostconfig is Ajustes > Configuración del host: the [relay], [push]
// and [team.<name>] tables of a host daemon's config.toml (ops config_get /
// config_set), edited per card, and the in-place reload that applies them
// (op upgrade, sessions kept). The push credentials file (a Google service
// account JSON) is dropped on the page or chosen with Examinar, checked here
// and sent to the host, which stores it 0600; its content is never logged or
// shown. Secrets are never read back: the daemon reports only whether they
// are set.
package hostconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
)

// Path is the route of the page.
const Path = app.ConfigPath

func init() {
	app.Register(app.Area{
		ID: "hostconfig", Path: Path, Title: "Configuración del host", Icon: kit.IconConfig, Section: app.SectionHidden, Parent: "settings",
		New: func(a *app.Context) app.View { return New(a) },
	})
}

// UnsupportedText is shown for a daemon without the config ops.
const UnsupportedText = "Este host necesita agentd 0.18 o posterior para editar su configuración desde la app."

// ApplyReloadDelay is how long after an apply the page reads the config again
// (the daemon re-executes itself meanwhile). A variable for tests.
var ApplyReloadDelay = 2 * time.Second

// Card sections (the save buttons and busy flags).
const (
	secRelay = "relay"
	secPush  = "push"
	secTeams = "teams"
	secDeliv = "delivery"
)

// hostState is the config of one host (UI thread only).
type hostState struct {
	loading bool
	loaded  bool
	err     string
	view    *proto.ConfigView
	// saved: a save went through since the last apply (banner).
	saved bool
}

// View is the page state (UI thread only).
type View struct {
	a     *app.Context
	host  string
	hosts map[string]*hostState
	// Forms, reset from the view on every load or save of the host shown.
	formHost   string
	relay      proto.ConfigRelay
	maxDevices string
	joinToken  string
	push       proto.ConfigPush
	teams      map[string]*teamForm
	// deliv is [delivery] (nil for daemons without it); spawnMax and globs
	// are its text fields.
	deliv    *proto.ConfigDelivery
	spawnMax string
	globs    string
	// cred is the checked credentials file waiting for Guardar (push).
	cred     []byte
	credName string
	credProj string
	credErr  string
	busy     map[string]bool
	applyAsk bool
	applying bool
}

type teamForm struct {
	cfg      proto.ConfigTeam
	patterns string
}

// New builds the page and registers its drop handler: files dropped anywhere
// on the window while the page is shown are taken as the credentials file.
func New(a *app.Context) *View {
	v := &View{a: a, hosts: map[string]*hostState{}, busy: map[string]bool{}}
	a.OnFileDrop(func(paths []string) bool {
		if a.Router.Path() != Path || v.cur() == nil || v.cur().view == nil {
			return false
		}
		v.takeFile(paths[0])
		return true
	})
	return v
}

// eligible are the hosts whose daemon is up and that may edit the config.
func (v *View) eligible() []backend.HostStatus {
	var out []backend.HostStatus
	for _, h := range v.a.Live.Hosts {
		if h.State != backend.HostOnline || !h.Host.Allows(backend.CapConfig) {
			continue
		}
		if h.AgentdVer == "" && (h.Capabilities == nil || !h.Capabilities.Has("agentd")) {
			continue
		}
		out = append(out, h)
	}
	return out
}

func (v *View) cur() *hostState { return v.hosts[v.host] }

func (v *View) load(hostID string) {
	st := v.hosts[hostID]
	if st == nil {
		st = &hostState{}
		v.hosts[hostID] = st
	}
	if st.loading {
		return
	}
	st.loading = true
	a := v.a
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		view, err := a.Backend.ConfigGet(ctx, hostID)
		a.Update(func() {
			st.loading, st.loaded = false, true
			if err != nil {
				st.err, st.view = errText(err), nil
				return
			}
			st.err, st.view = "", &view
			if !view.ApplyNeeded {
				st.saved = false
			}
			if v.host == hostID {
				v.resetForms(hostID)
			}
		})
	})
}

// resetForms copies the host's view into the forms.
func (v *View) resetForms(hostID string) {
	st := v.hosts[hostID]
	v.formHost = hostID
	v.joinToken = ""
	v.cred, v.credName, v.credProj, v.credErr = nil, "", "", ""
	if st == nil || st.view == nil {
		return
	}
	cv := st.view
	v.relay = cv.Relay
	v.maxDevices = ""
	if cv.Relay.MaxDevices > 0 {
		v.maxDevices = strconv.Itoa(cv.Relay.MaxDevices)
	}
	v.push = cv.Push
	v.push.On = slices.Clone(cv.Push.On)
	v.deliv, v.spawnMax, v.globs = nil, "", ""
	if d := cv.Delivery; d != nil {
		dc := *d
		dc.Sessions = slices.Clone(d.Sessions)
		v.deliv = &dc
		if dc.SpawnMax > 0 {
			v.spawnMax = strconv.Itoa(dc.SpawnMax)
		}
		v.globs = strings.Join(dc.Sessions, "\n")
	}
	v.teams = map[string]*teamForm{}
	for name, t := range cv.Teams {
		t.SecretPatterns = slices.Clone(t.SecretPatterns)
		v.teams[name] = &teamForm{cfg: t, patterns: strings.Join(t.SecretPatterns, "\n")}
	}
}

// Build shows the page.
func (v *View) Build(c *ui.Context, r *ui.Route) {
	t := kit.Current()
	hosts := v.eligible()
	if q := r.Query("host"); q != "" && v.host == "" {
		v.host = q
	}
	if !slices.ContainsFunc(hosts, func(h backend.HostStatus) bool { return h.Host.ID == v.host }) {
		v.host = ""
		if len(hosts) > 0 {
			v.host = hosts[0].Host.ID
		}
	}
	if v.host != "" {
		if st := v.cur(); st == nil {
			v.load(v.host)
		} else if v.formHost != v.host && st.view != nil {
			v.resetForms(v.host)
		}
	}
	ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		if kit.RouteHeader(c, "Configuración del host", "Relay, notificaciones push, entrega de mensajes y equipos de config.toml", func() {
			if v.host != "" && kit.Button(c.Key("refresh"), kit.ButtonOpts{Variant: kit.Outline, Icon: kit.IconRefresh, Label: "Actualizar", Height: 32}).Clicked() {
				v.load(v.host)
			}
		}) {
			v.a.Navigate("/settings")
		}
		ui.Scroll(c.Key("body")).Grow(1).MinHeight(0).Padding(12, 24, 24, 24).Children(func() {
			ui.Column(c).Gap(12).MaxWidth(820).FillWidth().Children(func() {
				if len(hosts) == 0 {
					ui.Text(c, "Ningún host con agentd conectado que este dispositivo pueda configurar.").FontSize(13).TextColor(t.Muted).Padding(14)
					return
				}
				ui.Row(c).Gap(8).Wrap().GapY(8).Children(func() {
					for _, h := range hosts {
						id := h.Host.ID
						if kit.Chip(c.Key("host:"+id), h.Host.Name, id == v.host, false).Clicked() && id != v.host {
							v.host = id
							v.applyAsk = false
						}
					}
				})
				v.body(c, t)
			})
		})
	})
	v.applyDialog(c, t)
}

func (v *View) body(c *ui.Context, t *kit.Tokens) {
	st := v.cur()
	switch {
	case st == nil || st.loading && st.view == nil:
		ui.Text(c, "Cargando…").FontSize(13).TextColor(t.Muted).Padding(14)
		return
	case st.err != "":
		card(c, t, func() {
			ui.Text(c, st.err).FontSize(13).TextColor(t.Secondary).LineHeight(1.4).Selectable()
		})
		return
	case st.view == nil:
		return
	}
	cv := st.view
	ui.Text(c, "Fichero: "+cv.Path).FontSize(12).Font(kit.MonoFamily()).TextColor(t.Muted).Selectable()
	if cv.ApplyNeeded || st.saved {
		v.banner(c, t, cv)
	}
	v.relayCard(c.Key("relay"), t, cv)
	v.pushCard(c.Key("push"), t, cv)
	v.deliveryCard(c.Key("delivery"), t, cv)
	v.teamsCard(c.Key("teams"), t, cv)
}

func card(c *ui.Context, t *kit.Tokens, fn func()) {
	ui.Column(c).Gap(12).Padding(16).Radius(14).Background(t.Surface).Border(1, t.Border).Children(fn)
}

func cardTitle(c *ui.Context, t *kit.Tokens, title, sub string) {
	ui.Column(c).Gap(3).Children(func() {
		ui.Text(c, title).FontSize(16).FontWeight(600).Level(2)
		if sub != "" {
			ui.Text(c, sub).FontSize(12.5).TextColor(t.Muted).LineHeight(1.4)
		}
	})
}

func toggleRow(c *ui.Context, t *kit.Tokens, key, label, sub string, on *bool) {
	cc := c.Key(key)
	ui.Row(cc).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Column(cc).Grow(1).Shrink(1).Gap(2).Children(func() {
			if ui.Text(cc, label).FontSize(14).Cursor(ui.CursorPointer).Clicked() {
				*on = !*on
			}
			if sub != "" {
				ui.Text(cc, sub).FontSize(12).TextColor(t.Muted)
			}
		})
		kit.Toggle(cc.Key("sw"), on, label)
	})
}

func textField(c *ui.Context, key, label, placeholder string, value *string, mono bool) {
	cc := c.Key(key)
	kit.Field(cc, label, func() { kit.Input(cc.Key("in"), value, placeholder, mono).Label(label) })
}

// choice is a segmented control over values with labels; it keeps *value.
func choice(c *ui.Context, key, label string, values []string, labels func(string) string, value *string) {
	if len(values) == 0 {
		return
	}
	cc := c.Key(key)
	kit.Field(cc, label, func() {
		sel := slices.Index(values, *value)
		names := make([]string, len(values))
		for i, x := range values {
			names[i] = labels(x)
		}
		if kit.Segmented(cc.Key("seg"), &sel, names, nil) && sel >= 0 {
			*value = values[sel]
		}
	})
}

func saveButton(c *ui.Context, key, aria string, busy bool) bool {
	return kit.Button(c.Key(key), kit.ButtonOpts{Variant: kit.Primary, Label: "Guardar", Height: 36, Disabled: busy, Aria: aria}).Clicked() && !busy
}

// ---- banner and apply ----

func (v *View) banner(c *ui.Context, t *kit.Tokens, cv *proto.ConfigView) {
	ui.Column(c.Key("banner")).Gap(8).Padding(12, 14).Radius(12).Background(t.Raised).Border(1, t.Waiting).
		Label("Hay cambios sin aplicar").Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			kit.Icon(c, kit.IconWarning).FontSize(16).TextColor(t.Waiting)
			ui.Text(c, "Hay cambios sin aplicar").FontSize(14).FontWeight(600).Grow(1)
			if cv.CanApply && kit.Button(c.Key("apply"), kit.ButtonOpts{Variant: kit.Primary, Label: "Aplicar ahora", Height: 34,
				Disabled: v.applying}).Clicked() && !v.applying {
				v.applyAsk = true
			}
		})
		if cv.CanApply {
			ui.Text(c, "config.toml ya está guardado; el daemon lo leerá al recargarse en el sitio. Las sesiones siguen abiertas.").
				FontSize(12.5).TextColor(t.Secondary).LineHeight(1.4)
		} else {
			ui.Text(c, "Aplica con `agentd daemon upgrade` en el host (desde aquí no se puede recargar el daemon).").
				FontSize(12.5).TextColor(t.Secondary).LineHeight(1.4).Selectable()
		}
	})
}

func (v *View) applyDialog(c *ui.Context, t *kit.Tokens) {
	if !v.applyAsk {
		return
	}
	open := true
	host := v.host
	kit.Dialog(c.Key("apply-dlg"), &open, kit.DialogOpts{Title: "¿Aplicar la configuración?", Width: 480,
		Description: "El daemon de " + v.a.Live.HostName(host) + " se recarga en el sitio (como `agentd daemon upgrade`): " +
			"las sesiones siguen abiertas y la app se reconecta en unos segundos.",
		Footer: func() {
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if kit.Button(c.Key("apply-cancel"), kit.ButtonOpts{Variant: kit.Outline, Label: "Cancelar", Height: 36}).Clicked() {
					open = false
				}
				if kit.Button(c.Key("apply-ok"), kit.ButtonOpts{Variant: kit.Primary, Label: "Aplicar", Height: 36,
					Aria: "Confirmar aplicar"}).Clicked() {
					open = false
					v.apply(host)
				}
			})
		}})
	if !open {
		v.applyAsk = false
	}
}

func (v *View) apply(hostID string) {
	a := v.a
	v.applying = true
	a.Go(func(ctx context.Context) {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := a.Backend.ApplyConfig(cctx, hostID)
		cancel()
		a.Update(func() {
			v.applying = false
			if err != nil {
				a.Toasts.Error("No se pudo aplicar la configuración", errText(err))
				return
			}
			if st := v.hosts[hostID]; st != nil {
				st.saved = false
			}
			a.Toasts.Success("Configuración aplicada: el daemon se está recargando")
		})
		if err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(ApplyReloadDelay):
		}
		a.Update(func() { v.load(hostID) })
	})
}

// ---- save ----

func (v *View) save(section string, args proto.ConfigSetArgs, done string) {
	hostID := v.host
	a := v.a
	v.busy[section] = true
	a.Go(func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		res, err := a.Backend.ConfigSet(ctx, hostID, args)
		a.Update(func() {
			delete(v.busy, section)
			if err != nil {
				a.Toasts.Error("No se pudo guardar", errText(err))
				return
			}
			st := v.hosts[hostID]
			if st == nil {
				st = &hostState{loaded: true}
				v.hosts[hostID] = st
			}
			view := res.View
			st.view, st.err, st.saved = &view, "", true
			if v.host == hostID {
				v.resetForms(hostID)
			}
			a.Toasts.Success(done)
		})
	})
}

// ---- relay ----

func (v *View) relayCard(c *ui.Context, t *kit.Tokens, cv *proto.ConfigView) {
	card(c, t, func() {
		cardTitle(c, t, "Relay", "Acceso desde la app móvil y otros equipos a través de agentd-relay ([relay]).")
		if !cv.CanRelay {
			ui.Text(c, "Este dispositivo no puede cambiar el relay: un ajuste erróneo cortaría su propia conexión. "+
				"Cámbialo desde el propio host o por SSH.").FontSize(12.5).TextColor(t.Waiting).LineHeight(1.4)
			ro := func(k, val string) {
				if val == "" {
					val = "—"
				}
				ui.Row(c.Key("ro:" + k)).Gap(8).Children(func() {
					ui.Text(c, k).FontSize(13).TextColor(t.Muted).Width(160)
					ui.Text(c, val).FontSize(13).Font(kit.MonoFamily()).Selectable()
				})
			}
			on := "no"
			if cv.Relay.Enabled {
				on = "sí"
			}
			ro("Activado", on)
			ro("URL", cv.Relay.URL)
			ro("Etiqueta", cv.Relay.Label)
			ro("Alcance máximo", app.ScopeLabel(cv.Relay.MaxScope))
			ro("Token de unión", joinTokenState(cv.Relay))
			return
		}
		toggleRow(c, t, "enabled", "Activado", "El daemon mantiene un enlace saliente con el relay", &v.relay.Enabled)
		textField(c, "url", "URL del relay", "wss://relay.ejemplo.net", &v.relay.URL, true)
		textField(c, "label", "Etiqueta", "nombre que ven los dispositivos", &v.relay.Label, false)
		choice(c, "scope", "Alcance máximo de las invitaciones", cv.Options.RelayScopes, app.ScopeLabel, &v.relay.MaxScope)
		textField(c, "maxdev", "Máximo de dispositivos", "16", &v.maxDevices, false)
		tc := c.Key("token")
		kit.Field(tc, "Token de unión", func() {
			kit.Input(tc.Key("in"), &v.joinToken, "Pega el token para cambiarlo", true).Password().Label("Token de unión")
		})
		ui.Text(c, joinTokenState(cv.Relay)).FontSize(12).TextColor(t.Muted).LineHeight(1.4)
		if cv.Relay.JoinTokenEnv != "" {
			ui.Text(c, "Variable de entorno: "+cv.Relay.JoinTokenEnv+" (tiene prioridad si está definida en el entorno del daemon)").
				FontSize(12).TextColor(t.Muted).Font(kit.MonoFamily())
		}
		ui.Row(c).Justify(ui.End).Children(func() {
			if saveButton(c, "save", "Guardar relay", v.busy[secRelay]) {
				v.saveRelay()
			}
		})
	})
}

func joinTokenState(r proto.ConfigRelay) string {
	var parts []string
	switch {
	case r.JoinTokenFile != "" && r.JoinTokenFileOK:
		parts = append(parts, "Token guardado en "+r.JoinTokenFile)
	case r.JoinTokenFile != "":
		parts = append(parts, "El fichero "+r.JoinTokenFile+" no existe o tiene permisos abiertos")
	}
	if r.JoinTokenSet {
		parts = append(parts, "hay un token en config.toml (al guardar uno nuevo pasa a un fichero 0600)")
	}
	if len(parts) == 0 {
		return "Sin token de unión"
	}
	return strings.Join(parts, " · ")
}

func (v *View) saveRelay() {
	r := v.relay
	r.URL = strings.TrimSpace(r.URL)
	r.Label = strings.TrimSpace(r.Label)
	r.MaxDevices = 0
	if s := strings.TrimSpace(v.maxDevices); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			v.a.Toasts.Error("No se pudo guardar", "El máximo de dispositivos debe ser un número entero")
			return
		}
		r.MaxDevices = n
	}
	args := proto.ConfigSetArgs{Relay: &r}
	if tok := strings.TrimSpace(v.joinToken); tok != "" {
		args.JoinToken = &tok
		args.ClearInlineJoinToken = r.JoinTokenSet
	}
	v.save(secRelay, args, "Relay guardado")
}

// ---- push ----

// pushReasonLabels name the push reasons (Options.PushReasons).
var pushReasonLabels = map[string]string{
	"question":           "Preguntas de un agente",
	"permission":         "Permisos (menú en el terminal)",
	"waiting":            "Un agente espera respuesta",
	"blocked":            "Tarea bloqueada",
	"exited":             "Sesión terminada",
	"turn_done":          "Turno terminado",
	"team_ask":           "Consulta de equipo para revisar",
	"team_confirm":       "Respuesta de equipo para confirmar",
	"team_group_request": "Solicitud de grupo",
	"team_lease":         "Recurso compartido escalado",
	"team_direct":        "Mensaje directo de equipo",
	"approval":           "Aprobación pendiente",
}

// PushReasonLabel names a push reason in the UI.
func PushReasonLabel(r string) string {
	if l, ok := pushReasonLabels[r]; ok {
		return l
	}
	return r
}

func androidModeLabel(m string) string {
	switch m {
	case "notification":
		return "Notificación"
	case "data":
		return "Datos (la app dibuja el aviso)"
	}
	return m
}

func (v *View) pushCard(c *ui.Context, t *kit.Tokens, cv *proto.ConfigView) {
	card(c, t, func() {
		cardTitle(c, t, "Notificaciones push", "Avisos a los móviles emparejados por Firebase Cloud Messaging ([push]).")
		toggleRow(c, t, "enabled", "Activadas", "El daemon envía los avisos directamente a FCM", &v.push.Enabled)
		kit.Field(c.Key("reasons"), "Avisar de", func() {
			ui.Column(c).Gap(6).Children(func() {
				for _, r := range cv.Options.PushReasons {
					on := slices.Contains(v.push.On, r)
					if kit.SelectTile(c.Key("on:"+r), PushReasonLabel(r), on, false, func() {
						ui.Text(c, PushReasonLabel(r)).FontSize(13.5)
					}).MinHeight(38).Clicked() {
						if on {
							v.push.On = slices.DeleteFunc(v.push.On, func(x string) bool { return x == r })
						} else {
							v.push.On = append(v.push.On, r)
						}
					}
				}
			})
		})
		toggleRow(c, t, "preview", "Incluir el texto", "La pregunta o el diálogo pasan por Google; si no, solo el nombre de la sesión", &v.push.IncludePreview)
		textField(c, "debounce", "Intervalo mínimo por sesión", "30s", &v.push.Debounce, true)
		textField(c, "hostlabel", "Nombre del host en los avisos", "", &v.push.HostLabel, false)
		choice(c, "android", "Modo en Android", cv.Options.AndroidModes, androidModeLabel, &v.push.AndroidMode)
		v.credentials(c.Key("cred"), t, cv)
		ui.Row(c).Justify(ui.End).Children(func() {
			if saveButton(c, "save", "Guardar push", v.busy[secPush]) {
				v.savePush()
			}
		})
	})
}

// credentials is the credentials file block: path, state, the drop zone and
// Examinar.
func (v *View) credentials(c *ui.Context, t *kit.Tokens, cv *proto.ConfigView) {
	textField(c, "file", "Fichero de credenciales en el host", "~/.config/agentd/fcm-service-account.json", &v.push.CredentialsFile, true)
	state, col := "", t.Muted
	switch {
	case cv.Push.CredentialsOK:
		state, col = "Credenciales válidas · proyecto "+cv.Push.CredentialsProject, t.SuccessText
	case cv.Push.CredentialsErr != "":
		state, col = "Credenciales no válidas: "+cv.Push.CredentialsErr, t.Waiting
	default:
		state = "Sin credenciales"
	}
	ui.Text(c, state).FontSize(12.5).TextColor(col).LineHeight(1.4).Selectable()
	zone := ui.Column(c.Key("drop")).Gap(8).Padding(16).Radius(12).Border(1, t.Border).Background(t.Bg).AlignItems(ui.Center).
		Label("Arrastra aquí el JSON de la cuenta de servicio")
	if files := zone.DroppedFiles(); len(files) > 0 {
		v.takeFile(files[0])
	}
	if zone.FileDragOver() {
		zone.Border(2, t.Accent).Background(t.AccentBg)
	}
	zone.Children(func() {
		kit.Icon(c, kit.IconFile).FontSize(20).TextColor(t.Muted)
		ui.Text(c, "Arrastra aquí el JSON de la cuenta de servicio").FontSize(13.5).TextAlign(ui.Center)
		ui.Text(c, "o").FontSize(12).TextColor(t.Muted)
		if kit.Button(c.Key("browse"), kit.ButtonOpts{Variant: kit.Outline, Icon: kit.IconFolder, Label: "Examinar…", Height: 34,
			Disabled: v.a.PickFile == nil}).Clicked() {
			v.browse()
		}
	})
	switch {
	case v.credErr != "":
		ui.Text(c, v.credErr).FontSize(12.5).TextColor(t.Danger).LineHeight(1.4).Label("Error: " + v.credErr)
	case v.cred != nil:
		ui.Text(c, "Listo para enviar: "+v.credName+" · proyecto "+v.credProj+". Pulsa «Guardar» para guardarlo en el host (0600).").
			FontSize(12.5).TextColor(t.Secondary).LineHeight(1.4)
	}
}

func (v *View) browse() {
	a := v.a
	pick := a.PickFile
	if pick == nil {
		return
	}
	a.Go(func(ctx context.Context) {
		p, ok := pick("Credenciales de la cuenta de servicio", []string{"json"})
		if !ok {
			return
		}
		a.Update(func() { v.takeFile(p) })
	})
}

// takeFile reads and checks a credentials file off the UI thread.
func (v *View) takeFile(path string) {
	a := v.a
	host := v.host
	a.Go(func(ctx context.Context) {
		data, proj, err := ReadCredentials(path)
		a.Update(func() {
			if v.host != host {
				return
			}
			if err != nil {
				v.cred, v.credName, v.credProj, v.credErr = nil, "", "", err.Error()
				return
			}
			v.cred, v.credName, v.credProj, v.credErr = data, filepath.Base(path), proj, ""
		})
	})
}

// ReadCredentials reads a push credentials file (at most
// proto.MaxPushCredentialsBytes) and checks it with CheckCredentials.
func ReadCredentials(path string) ([]byte, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, "", fmt.Errorf("No se pudo leer %s", filepath.Base(path))
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil && !fi.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%s no es un fichero", filepath.Base(path))
	}
	data, err := io.ReadAll(io.LimitReader(f, proto.MaxPushCredentialsBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("No se pudo leer %s", filepath.Base(path))
	}
	proj, err := CheckCredentials(data)
	if err != nil {
		return nil, "", err
	}
	return data, proj, nil
}

// CheckCredentials checks that data is a Google service account JSON (what
// FCM needs) and returns its project id. The errors never quote the content.
func CheckCredentials(data []byte) (string, error) {
	if len(data) > proto.MaxPushCredentialsBytes {
		return "", fmt.Errorf("El fichero es demasiado grande (máximo %d KiB): no parece una cuenta de servicio", proto.MaxPushCredentialsBytes>>10)
	}
	var sa struct {
		Type        string `json:"type"`
		ProjectID   string `json:"project_id"`
		ClientEmail string `json:"client_email"`
		PrivateKey  string `json:"private_key"`
	}
	if err := json.Unmarshal(data, &sa); err != nil {
		return "", errors.New("El fichero no es JSON válido")
	}
	if sa.Type != "service_account" {
		return "", errors.New("No es el JSON de una cuenta de servicio de Google (falta \"type\": \"service_account\")")
	}
	if sa.ProjectID == "" || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return "", errors.New("A la cuenta de servicio le faltan project_id, client_email o private_key")
	}
	return sa.ProjectID, nil
}

func (v *View) savePush() {
	p := v.push
	p.On = slices.Clone(v.push.On)
	p.Debounce = strings.TrimSpace(p.Debounce)
	p.HostLabel = strings.TrimSpace(p.HostLabel)
	p.CredentialsFile = strings.TrimSpace(p.CredentialsFile)
	if p.Debounce != "" {
		if _, err := time.ParseDuration(p.Debounce); err != nil {
			v.a.Toasts.Error("No se pudo guardar", "El intervalo debe ser una duración como 30s o 2m")
			return
		}
	}
	args := proto.ConfigSetArgs{Push: &p}
	done := "Push guardado"
	if v.cred != nil {
		args.PushCredentials = v.cred
		done = "Push y credenciales guardados"
	}
	v.save(secPush, args, done)
}

// ---- delivery ----

// DeliveryModeLabel and OnMessageLabel name the [delivery] values in the UI.
func DeliveryModeLabel(m string) string {
	switch m {
	case "idle":
		return "Esperar a que esté libre"
	case "immediate":
		return "Inyectar sin esperar"
	}
	return m
}

func OnMessageLabel(o string) string {
	switch o {
	case "deliver":
		return "El agente en marcha"
	case "spawn":
		return "Lanzar un agente nuevo"
	case "spawn_if_busy":
		return "Agente nuevo si está ocupado"
	}
	return o
}

func (v *View) deliveryCard(c *ui.Context, t *kit.Tokens, cv *proto.ConfigView) {
	if v.deliv == nil {
		return // daemon older than the [delivery] options
	}
	card(c, t, func() {
		cardTitle(c, t, "Entrega de mensajes", "Cómo llegan los mensajes del buzón a los agentes ([delivery]). Por defecto se espera a que el agente esté libre y lo atiende el agente en marcha.")
		choice(c, "mode", "Cuándo inyectar", cv.Options.DeliveryModes, DeliveryModeLabel, &v.deliv.Mode)
		ui.Text(c, "Sin esperar: el aviso se escribe aunque el agente esté trabajando, como un prompt del usuario (la mayoría lo encolan para el final del turno). Un menú o diálogo en pantalla, un borrador o una tecla reciente lo siguen reteniendo.").
			FontSize(12).TextColor(t.Muted).LineHeight(1.4)
		choice(c, "onmsg", "Quién atiende un mensaje nuevo", cv.Options.OnMessage, OnMessageLabel, &v.deliv.OnMessage)
		ui.Text(c, "Agente nuevo: se lanza otro agente en el mismo proyecto (mismo comando sin reanudar la conversación) y recibe el mensaje. Las respuestas, mensajes de equipo, avisos y colas siguen yendo al agente original.").
			FontSize(12).TextColor(t.Muted).LineHeight(1.4)
		if v.deliv.OnMessage == "spawn" || v.deliv.OnMessage == "spawn_if_busy" {
			textField(c, "spawnmax", "Agentes lanzados a la vez por sesión", "3", &v.spawnMax, true)
		}
		pc := c.Key("globs")
		kit.Field(pc, "Sesiones a las que se aplica (una por línea, vacío = todas)", func() {
			ui.TextArea(pc.Key("in"), &v.globs).Lines(2, 5).Placeholder("claude@*").Font(kit.MonoFamily()).
				Label("Sesiones de la entrega de mensajes")
		})
		ui.Row(c).Justify(ui.End).Children(func() {
			if saveButton(c, "save", "Guardar entrega de mensajes", v.busy[secDeliv]) {
				v.saveDelivery()
			}
		})
	})
}

// DeliveryArgs builds the [delivery] section from the form values, or an
// error text for the user.
func DeliveryArgs(d proto.ConfigDelivery, spawnMax, globs string) (proto.ConfigDelivery, string) {
	out := proto.ConfigDelivery{Mode: d.Mode, OnMessage: d.OnMessage}
	if sm := strings.TrimSpace(spawnMax); sm != "" {
		n, err := strconv.Atoi(sm)
		if err != nil || n < 1 || n > 32 {
			return out, "Los agentes a la vez deben ser un número entre 1 y 32"
		}
		out.SpawnMax = n
	}
	for _, l := range strings.Split(globs, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			if _, err := path.Match(l, ""); err != nil {
				return out, "Patrón de sesión no válido: " + l
			}
			out.Sessions = append(out.Sessions, l)
		}
	}
	return out, ""
}

func (v *View) saveDelivery() {
	d, msg := DeliveryArgs(*v.deliv, v.spawnMax, v.globs)
	if msg != "" {
		v.a.Toasts.Error("No se pudo guardar", msg)
		return
	}
	v.save(secDeliv, proto.ConfigSetArgs{Delivery: &d}, "Entrega de mensajes guardada")
}

// ---- teams ----

func deliveryLabel(d string) string {
	switch d {
	case "mentions":
		return "Menciones"
	case "digest":
		return "Resumen"
	case "all":
		return "Todo"
	}
	return d
}

func outboundLabel(o string) string {
	switch o {
	case "auto":
		return "Automática"
	case "review":
		return "Revisar"
	}
	return o
}

func (v *View) teamsCard(c *ui.Context, t *kit.Tokens, cv *proto.ConfigView) {
	card(c, t, func() {
		cardTitle(c, t, "Equipos", "Valores por defecto de cada equipo enlazado en este host ([team.<nombre>]).")
		names := make([]string, 0, len(v.teams))
		for n := range v.teams {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) == 0 {
			ui.Text(c, "Este host no tiene equipos enlazados.").FontSize(13).TextColor(t.Muted)
			return
		}
		for _, name := range names {
			f := v.teams[name]
			tc := c.Key("team:" + name)
			ui.Column(tc).Gap(10).Padding(12).Radius(12).Border(1, t.Divider).Children(func() {
				ui.Text(tc, name).FontSize(14.5).FontWeight(600).Font(kit.MonoFamily())
				toggleRow(tc, t, "enabled", "Enlace activo", "Desactivado, el daemon no conecta con el hub de este equipo", &f.cfg.Enabled)
				choice(tc, "delivery", "Entrega por defecto", cv.Options.Delivery, deliveryLabel, &f.cfg.Delivery)
				choice(tc, "outbound", "Salida por defecto", cv.Options.Outbound, outboundLabel, &f.cfg.Outbound)
				textField(tc, "digest", "Intervalo del resumen", "15m", &f.cfg.DigestInterval, true)
				pc := tc.Key("patterns")
				kit.Field(pc, "Patrones de secretos (uno por línea)", func() {
					ui.TextArea(pc.Key("in"), &f.patterns).Lines(2, 6).Placeholder("expresión regular").Font(kit.MonoFamily()).
						Label("Patrones de secretos de " + name)
				})
			})
		}
		ui.Row(c).Justify(ui.End).Children(func() {
			if saveButton(c, "save", "Guardar equipos", v.busy[secTeams]) {
				v.saveTeams()
			}
		})
	})
}

func (v *View) saveTeams() {
	out := map[string]proto.ConfigTeam{}
	for name, f := range v.teams {
		cfg := f.cfg
		cfg.DigestInterval = strings.TrimSpace(cfg.DigestInterval)
		if cfg.DigestInterval != "" {
			if _, err := time.ParseDuration(cfg.DigestInterval); err != nil {
				v.a.Toasts.Error("No se pudo guardar", "El intervalo del resumen de "+name+" debe ser una duración como 15m")
				return
			}
		}
		cfg.SecretPatterns = nil
		for _, l := range strings.Split(f.patterns, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				cfg.SecretPatterns = append(cfg.SecretPatterns, l)
			}
		}
		out[name] = cfg
	}
	v.save(secTeams, proto.ConfigSetArgs{Teams: out}, "Equipos guardados")
}

// errText explains a config error in Spanish.
func errText(err error) string {
	switch {
	case errors.Is(err, backend.ErrConfigUnsupported):
		return UnsupportedText
	case errors.Is(err, backend.ErrNeedsSSH):
		return "Aplicar necesita acceso al socket del host (local o SSH): ejecuta `agentd daemon upgrade` en el host."
	case proto.CodeOf(err) == proto.CodeInvalid:
		var re *proto.RemoteError
		if errors.As(err, &re) && re.Msg != "" {
			return "El host rechazó la configuración: " + re.Msg
		}
	}
	return app.ErrorText(err)
}
