package watches

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
)

// reviewDialog shows what a source does; for a proposal, the decision. The
// hash sent is the one of the text on screen.
type reviewDialog struct {
	open   bool
	source string
	info   *proto.WatchSourceInfo // nil while loading
	err    string
	notice string
}

func (v *View) openReview(source string) {
	v.review = reviewDialog{open: true, source: source}
	v.loadReview("")
}

func (v *View) loadReview(notice string) {
	d := &v.review
	source := d.source
	d.info, d.err = nil, ""
	v.call("show:"+source, proto.WatchArgs{Action: proto.WatchSourceShow, Source: source}, func(r proto.WatchResult, err error) {
		if !d.open || d.source != source {
			return
		}
		d.notice = notice
		if err != nil {
			d.err = errText(err)
		} else if len(r.Sources) > 0 {
			d.info = &r.Sources[0]
		}
	})
}

func isProposal(s *proto.WatchSourceInfo) bool { return s.State == "pending" || s.Update }

func (v *View) decide(approve bool) {
	d := &v.review
	args := proto.WatchArgs{Action: proto.WatchSourceReject, Source: d.source, Hash: d.info.Hash}
	ok := "Fuente rechazada"
	if approve {
		args.Action, ok = proto.WatchSourceApprove, "Fuente aprobada"
	}
	v.call("decide", args, func(_ proto.WatchResult, err error) {
		switch {
		case err == nil:
			v.a.Toasts.Success(ok)
			d.open = false
		case proto.CodeOf(err) == proto.CodeConflict:
			v.loadReview("La propuesta cambió o ya se decidió: esto es lo que hay ahora.")
		default:
			d.err = errText(err)
		}
	})
}

func (v *View) reviewDialog(c *ui.Context, t *kit.Tokens) {
	d := &v.review
	if !d.open {
		return
	}
	proposal := d.info != nil && isProposal(d.info)
	title := "Fuente " + d.source
	if proposal {
		title = "Aprobar la fuente " + d.source
	}
	open := true
	kit.Dialog(c.Key("review"), &open, kit.DialogOpts{Title: title, Width: 680,
		Body: func() {
			if d.notice != "" {
				ui.Text(c, d.notice).FontSize(13).TextColor(t.Waiting)
			}
			if d.info == nil && d.err == "" {
				ui.Text(c, "Cargando…").FontSize(13).TextColor(t.Muted)
			}
			if d.info != nil {
				text := d.info.Review
				if !proposal { // without the "X wants to create it" sentence
					if _, rest, ok := strings.Cut(text, "\n\n"); ok {
						text = rest
					}
				}
				ui.Scroll(c.Key("review-text")).MaxHeight(420).Children(func() { kit.CodeBox(c, text) })
				if d.info.HookURL != "" || d.info.HookToken != "" {
					kit.Field(c, "Dirección y secreto del webhook", func() { kit.CodeBox(c, d.info.HookURL+"\n"+d.info.HookToken) })
				}
			}
			if d.err != "" {
				ui.Text(c, d.err).FontSize(13).TextColor(t.Danger)
			}
		},
		Footer: func() {
			busy := v.busy["decide"]
			if !proposal {
				if kit.Button(c.Key("close"), kit.ButtonOpts{Variant: kit.Outline, Label: "Cerrar", Height: 36}).Clicked() {
					open = false
				}
				return
			}
			if kit.Button(c.Key("later"), kit.ButtonOpts{Variant: kit.Outline, Label: "Decidir luego", Height: 36}).Clicked() {
				open = false
			}
			if kit.Button(c.Key("reject"), kit.ButtonOpts{Variant: kit.Danger, Label: "Rechazar", Height: 36, Disabled: busy}).Clicked() && !busy {
				v.decide(false)
			}
			if kit.Button(c.Key("approve"), kit.ButtonOpts{Variant: kit.Primary, Label: "Aprobar", Height: 36, Disabled: busy}).Clicked() && !busy {
				v.decide(true)
			}
		}})
	if !open {
		d.open = false
	}
}

// subscribeDialog subscribes a running agent to a source.
type subscribeDialog struct {
	open    bool
	source  string
	session string
	match   string
	once    bool
	test    *proto.WatchResult
	err     string
}

func (v *View) targets() []string {
	var out []string
	for _, s := range v.a.Live.Sessions {
		if s.HostID == v.hostID && s.Source == backend.SourceAgentd && s.Status != "exited" && s.Status != "starting" {
			out = append(out, s.Name)
		}
	}
	slices.Sort(out)
	return out
}

func (v *View) subscribeDialog(c *ui.Context, t *kit.Tokens) {
	d := &v.subscribe
	if !d.open {
		return
	}
	open := true
	kit.Dialog(c.Key("subscribe"), &open, kit.DialogOpts{Title: "Suscribir a " + d.source, Width: 540,
		Description: "El agente recibe un aviso en su buzón cuando haya novedades. Caduca en 7 días.",
		Body: func() {
			kit.Field(c, "Agente", func() {
				label := d.session
				if label == "" {
					label = "Elige un agente"
				}
				picker(c.Key("sub-session"), t, "Agente que recibe los avisos", label, v.targets(), d.session, func(s string) { d.session = s })
			})
			kit.Field(c, "Solo si contiene (expresión regular, opcional)", func() {
				kit.Input(c.Key("sub-match"), &d.match, "ERROR|panic", true).Label("Filtro del aviso")
			})
			ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
				kit.Toggle(c.Key("sub-once"), &d.once, "Una sola vez")
				ui.Text(c, "Solo el primer aviso").FontSize(13).Grow(1)
				busy := v.busy["test"]
				label := "Probar filtro"
				if busy {
					label = "Probando…"
				}
				if kit.Button(c.Key("sub-test"), kit.ButtonOpts{Variant: kit.Outline, Label: label, Height: 32, FontSize: 13, Disabled: busy}).Clicked() && !busy {
					d.test, d.err = nil, ""
					v.call("test", proto.WatchArgs{Action: proto.WatchTest, Source: d.source, Match: d.match}, func(r proto.WatchResult, err error) {
						if err != nil {
							d.err = errText(err)
							return
						}
						d.test = &r
					})
				}
			})
			if d.test != nil {
				ui.Text(c, fmt.Sprintf("Coinciden %d de %d. Texto externo:", d.test.Matched, d.test.Seen)).FontSize(13).TextColor(t.Muted)
				if len(d.test.Samples) > 0 {
					ui.Scroll(c.Key("sub-samples")).MaxHeight(180).Children(func() { kit.CodeBox(c, strings.Join(d.test.Samples, "\n")) })
				}
			}
			if d.err != "" {
				ui.Text(c, d.err).FontSize(13).TextColor(t.Danger)
			}
		},
		Footer: func() {
			if kit.Button(c.Key("sub-cancel"), kit.ButtonOpts{Variant: kit.Outline, Label: "Cancelar", Height: 36}).Clicked() {
				open = false
			}
			ok := d.session != "" && !v.busy["subscribe"]
			if kit.Button(c.Key("sub-go"), kit.ButtonOpts{Variant: kit.Primary, Label: "Suscribir", Height: 36, Disabled: !ok}).Clicked() && ok {
				session := d.session
				v.call("subscribe", proto.WatchArgs{Action: proto.WatchAdd, Source: d.source, Session: session, Match: d.match, Once: d.once}, func(_ proto.WatchResult, err error) {
					if err != nil {
						d.err = errText(err)
						return
					}
					d.open = false
					v.a.Toasts.Success(session + " suscrito")
				})
			}
		}})
	if !open {
		d.open = false
	}
}

// picker is a button with a menu of values.
func picker(c *ui.Context, t *kit.Tokens, aria, label string, values []string, current string, pick func(string)) {
	b := ui.ButtonBase(c).Label(aria).Height(40).Padding(0, 12).Gap(6).Radius(12).Background(t.Bg).
		Border(1, t.Border).AlignItems(ui.Center).Cursor(ui.CursorPointer).TextColor(t.Text)
	b.Children(func() {
		ui.Text(c, label).Font(kit.MonoFamily()).FontSize(13).SingleLine().Grow(1)
		kit.Icon(c, kit.IconChevronDown).FontSize(14).TextColor(t.Muted)
	})
	b.Menu(func(m *ui.Menu) {
		for _, s := range values {
			if m.Item(s).Checked(s == current).Chosen() {
				pick(s)
			}
		}
	})
}

// confirmDialog asks before removing something.
type confirmDialog struct {
	open                    bool
	title, text, button, ok string
	args                    proto.WatchArgs
}

func (v *View) confirmDialog(c *ui.Context) {
	d := &v.confirm
	if !d.open {
		return
	}
	open := true
	kit.Dialog(c.Key("confirm"), &open, kit.DialogOpts{Title: d.title, Description: d.text, Width: 460,
		Footer: func() {
			if kit.Button(c.Key("no"), kit.ButtonOpts{Variant: kit.Outline, Label: "Volver", Height: 36}).Clicked() {
				open = false
			}
			if kit.Button(c.Key("yes"), kit.ButtonOpts{Variant: kit.Danger, Label: d.button, Height: 36}).Clicked() {
				v.act("s:"+d.args.ID+d.args.Source, d.args, d.ok, "No se pudo quitar")
				open = false
			}
		}})
	if !open {
		d.open = false
	}
}

// createDialog makes a source: an extension, a command or an HTTP address.
// The rest of the types are for the CLI.
type createDialog struct {
	open    bool
	kind    int
	name    string
	every   string
	exts    []proto.WatchExtInfo
	ext     string
	options map[string]*string
	command string
	cwd     string
	url     string
	emit    int
	err     string
}

const (
	kindExt = iota
	kindCommand
	kindHTTP
)

var httpEmits = []string{proto.WatchEmitChange, proto.WatchEmitStatus, proto.WatchEmitJSON}

func (v *View) openCreate() {
	v.create = createDialog{open: true, every: "1m", options: map[string]*string{}}
	d := &v.create
	v.call("exts", proto.WatchArgs{Action: proto.WatchExts}, func(r proto.WatchResult, err error) {
		if err != nil {
			d.err = errText(err)
			return
		}
		d.exts = r.Exts
	})
}

// def builds the definition of the form.
func (d *createDialog) def() (*proto.WatchSourceDef, error) {
	every, err := time.ParseDuration(strings.TrimSpace(d.every))
	if err != nil || every < 5*time.Second {
		return nil, fmt.Errorf("La frecuencia debe ser como 30s, 1m o 1h (mínimo 5s)")
	}
	def := &proto.WatchSourceDef{EverySec: int(every / time.Second)}
	switch d.kind {
	case kindExt:
		i := slices.IndexFunc(d.exts, func(x proto.WatchExtInfo) bool { return x.Name == d.ext })
		if i < 0 {
			return nil, fmt.Errorf("Elige una extensión")
		}
		def.Type, def.Ext, def.Options = proto.WatchTypeExt, d.ext, map[string]string{}
		for _, o := range d.exts[i].Options {
			val := ""
			if p := d.options[d.ext+"/"+o.Name]; p != nil {
				val = strings.TrimSpace(*p)
			}
			if val != "" {
				def.Options[o.Name] = val
			} else if o.Required {
				return nil, fmt.Errorf("Falta %s", o.Name)
			}
		}
	case kindCommand:
		if strings.TrimSpace(d.command) == "" {
			return nil, fmt.Errorf("Falta el comando")
		}
		if !strings.HasPrefix(strings.TrimSpace(d.cwd), "/") {
			return nil, fmt.Errorf("El directorio debe ser una ruta absoluta")
		}
		def.Type, def.Cmd, def.Cwd = proto.WatchTypeExec, []string{"sh", "-c", d.command}, strings.TrimSpace(d.cwd)
	case kindHTTP:
		if strings.TrimSpace(d.url) == "" {
			return nil, fmt.Errorf("Falta la dirección")
		}
		def.Type, def.URL, def.Emit = proto.WatchTypeHTTP, strings.TrimSpace(d.url), httpEmits[d.emit]
	}
	return def, nil
}

func (v *View) createDialog(c *ui.Context, t *kit.Tokens) {
	d := &v.create
	if !d.open {
		return
	}
	open := true
	kit.Dialog(c.Key("create"), &open, kit.DialogOpts{Title: "Nueva fuente", Width: 600,
		Description: "La creas tú, así que queda aprobada. Se lee cuando haya un agente suscrito.",
		Body: func() {
			kit.Segmented(c.Key("new-kind"), &d.kind, []string{"Extensión", "Comando", "HTTP"}, nil)
			ui.Scroll(c.Key("new-form")).MaxHeight(440).Children(func() {
				ui.Column(c).Gap(12).Children(func() {
					kit.Field(c, "Nombre", func() { kit.Input(c.Key("new-name"), &d.name, "correo-soporte", true).Label("Nombre de la fuente") })
					switch d.kind {
					case kindExt:
						v.extForm(c, t, d)
					case kindCommand:
						kit.Field(c, "Comando (sh). Cada línea nueva que imprima es una novedad", func() {
							ui.TextArea(c.Key("new-cmd"), &d.command).Lines(2, 6).Placeholder("./scripts/estado.sh").Label("Comando").Font(kit.MonoFamily()).
								Padding(10, 12).Background(t.Bg).Border(1, t.Border).Radius(12).FontSize(13)
						})
						kit.Field(c, "Directorio", func() { kit.Input(c.Key("new-cwd"), &d.cwd, "/ruta/del/proyecto", true).Label("Directorio") })
					case kindHTTP:
						kit.Field(c, "Dirección", func() { kit.Input(c.Key("new-url"), &d.url, "https://example.com/estado", true).Label("Dirección") })
						kit.Field(c, "Avisar de", func() {
							kit.Segmented(c.Key("new-emit"), &d.emit, []string{"Cambios", "Estado HTTP", "Elementos JSON"}, nil)
						})
					}
					kit.Field(c, "Frecuencia", func() { kit.Input(c.Key("new-every"), &d.every, "1m", true).Label("Frecuencia") })
				})
			})
			if d.err != "" {
				ui.Text(c, d.err).FontSize(13).TextColor(t.Danger)
			}
		},
		Footer: func() {
			if kit.Button(c.Key("new-cancel"), kit.ButtonOpts{Variant: kit.Outline, Label: "Cancelar", Height: 36}).Clicked() {
				open = false
			}
			busy := v.busy["create"]
			if kit.Button(c.Key("new-go"), kit.ButtonOpts{Variant: kit.Primary, Label: "Crear fuente", Height: 36, Disabled: busy}).Clicked() && !busy {
				v.doCreate()
			}
		}})
	if !open {
		d.open = false
	}
}

func (v *View) extForm(c *ui.Context, t *kit.Tokens, d *createDialog) {
	names := make([]string, len(d.exts))
	for i, x := range d.exts {
		names[i] = x.Name
	}
	kit.Field(c, "Extensión", func() {
		label := d.ext
		if label == "" {
			label = "Elige una extensión"
		}
		picker(c.Key("new-ext"), t, "Extensión de la fuente", label, names, d.ext, func(s string) { d.ext = s })
	})
	i := slices.Index(names, d.ext)
	if i < 0 {
		return
	}
	ui.Text(c, d.exts[i].Summary).FontSize(12.5).TextColor(t.Muted).LineHeight(1.4)
	for _, o := range d.exts[i].Options {
		key := d.ext + "/" + o.Name
		if d.options[key] == nil {
			d.options[key] = new(string)
		}
		label := o.Name
		if o.Required {
			label += " (obligatorio)"
		}
		if o.Help != "" {
			label += " · " + o.Help
		}
		hint := o.Default
		if o.Secret {
			hint = "${env:NOMBRE} o ${file:/ruta}"
		}
		kit.Field(c, label, func() { kit.Input(c.Key("opt:"+key), d.options[key], hint, true).Label("Opción " + o.Name) })
		if o.Secret {
			ui.Text(c, "Es un secreto: escribe dónde está, no su valor.").FontSize(12).TextColor(t.Muted)
		}
	}
}

func (v *View) doCreate() {
	d := &v.create
	d.err = ""
	name := strings.TrimSpace(d.name)
	if name == "" {
		d.err = "Falta el nombre"
		return
	}
	// source_add replaces a source with the same name.
	if b, ok := v.a.Live.Board(v.hostID); ok && b.Watch != nil &&
		slices.ContainsFunc(b.Watch.Sources, func(s proto.WatchSourceInfo) bool { return s.Name == name && s.State != "rejected" }) {
		d.err = "Ya hay una fuente con ese nombre"
		return
	}
	def, err := d.def()
	if err != nil {
		d.err = err.Error()
		return
	}
	v.call("create", proto.WatchArgs{Action: proto.WatchSourceAdd, Source: name, Def: def}, func(_ proto.WatchResult, err error) {
		if err != nil {
			d.err = errText(err)
			return
		}
		d.open = false
		v.a.Toasts.Success("Fuente creada: ahora suscribe un agente")
	})
}
