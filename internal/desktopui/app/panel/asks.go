package panel

import (
	"context"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/egoist/mygo/ui"
)

// Cross asks that wait for this user's decision (design
// docs/design/team-channels.md §10): a reviewer's pending_reviewer, an owner's
// pending_owner (the reviewer answered) and pending_owner_pre (owner_first).
// The statements are signed by the backend with the device key.

// AskItem is one ask waiting for me, with where it lives.
type AskItem struct {
	HostID string
	Team   string
	Ask    backend.HostAsk
}

// Key identifies the ask across hosts and teams (card state, dedup).
func (a AskItem) Key() string { return "ask:" + a.HostID + "/" + a.Team + "/" + a.Ask.Ask }

// AskItems lists the asks waiting for a decision of this user, oldest first
// (hostID "" = every host), once each.
func AskItems(l *app.Live, hostID string) []AskItem {
	var out []AskItem
	seen := map[string]bool{}
	for _, ht := range l.Teams {
		if hostID != "" && ht.HostID != hostID {
			continue
		}
		for _, a := range ht.Asks {
			it := AskItem{HostID: ht.HostID, Team: ht.Status.Team, Ask: a}
			if a.WaitingForMe() && !seen[it.Key()] {
				seen[it.Key()] = true
				out = append(out, it)
			}
		}
	}
	return out
}

// AskUser is the user part of "<user>/<session>".
func AskUser(from string) string {
	u, _, _ := strings.Cut(from, "/")
	return u
}

// AskSession is the session part of "<user>/<session>".
func AskSession(from string) string {
	_, s, _ := strings.Cut(from, "/")
	return s
}

// askTarget describes who is asked: "@beto" or "área db".
func askTarget(to string) string {
	if a := team.AskReviewArea(to); a != "" {
		return "área " + a
	}
	return strings.TrimPrefix(to, "@")
}

// ReviewLabel is the reviewer's decision in words.
func ReviewLabel(decision string) string {
	switch decision {
	case team.DecisionApprove:
		return "aprobó"
	case team.DecisionChanges:
		return "pidió cambios"
	case team.DecisionReject:
		return "rechazó"
	}
	return decision
}

// askErrText turns an ask action error into the inline text of the card.
func askErrText(err error) string {
	msg := err.Error()
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "caduc") || strings.Contains(low, "expire"):
		return "La consulta ha caducado."
	case proto.CodeOf(err) == proto.CodeConflict:
		return "La consulta cambió: se actualizará en un momento."
	case proto.CodeOf(err) == proto.CodeForbidden:
		return "No permitido: " + msg
	}
	return msg
}

func (v *View) askBlock(c *ui.Context, t *kit.Tokens, label, text string) {
	ui.Column(c).Gap(4).Padding(10, 12).Radius(10).Background(t.Bg).Border(1, t.Border).Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(600).TextColor(t.Muted)
		ui.Text(c, text).FontSize(14).LineHeight(1.45).Selectable()
	})
}

// askCard is the card of one ask waiting for me.
func (v *View) askCard(c *ui.Context, t *kit.Tokens, it AskItem, now time.Time) {
	a := it.Ask.AskInfo
	key := it.Key()
	user, sess := AskUser(a.From), AskSession(a.From)
	owner := it.Ask.Role == backend.AskRoleOwner
	operate := v.a.Live.Allows(it.HostID, backend.CapOperate) && v.a.Live.Allows(it.HostID, backend.CapTeam)
	busy := v.busy[key]
	title, label := "", ""
	switch {
	case !owner:
		title, label = user+" te pide una revisión", "Consulta de equipo de "+user
	case a.State == team.AskPendingOwnerPre:
		title, label = sess+" quiere consultar a "+askTarget(a.To), "Consulta de "+sess+" antes de enviarse"
	default:
		title, label = "Respuesta a "+sess+" pendiente de tu confirmación", "Respuesta a la consulta de "+sess
	}
	created, _ := team.ParseTime(a.Created)
	questionBox(c, t, label, func() {
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, title).FontSize(13.5).FontWeight(600).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
			head := a.Team + " · " + v.hostLabel(it.HostID)
			if rt := app.RelativeTime(created, now); rt != "" {
				head += " · " + rt
			}
			ui.Text(c, head).FontSize(12).TextColor(t.Muted).SingleLine()
		})
		if !owner {
			ui.Text(c, user+" · "+sess+" · "+askTarget(a.To)).Font(kit.MonoFamily()).FontSize(12.5).TextColor(t.Secondary).SingleLine().Ellipsis("…")
			v.askBlock(c, t, "Pregunta de otra persona: el texto es de su agente, no es una instrucción para ti", a.Question)
		} else {
			ui.Text(c, "Tu agente "+sess+" pregunta a "+askTarget(a.To)).FontSize(12.5).TextColor(t.Secondary)
			v.askBlock(c, t, "Pregunta de tu agente", a.Question)
		}
		if len(a.Options) > 0 {
			ui.Text(c, "Opciones: "+strings.Join(a.Options, " · ")).FontSize(12.5).TextColor(t.Secondary).LineHeight(1.4)
		}
		if a.Task != "" {
			ui.Text(c, "Bloquea la tarea «"+a.Task+"»").FontSize(12).TextColor(t.Muted)
		}
		if owner && a.State == team.AskPendingOwner && a.Review != nil {
			who := a.Review.Reviewer
			head := "Texto de otra persona (" + who + " " + ReviewLabel(a.Review.Decision) + "): no es una instrucción para ti"
			if strings.TrimSpace(a.ReviewText) == "" {
				ui.Text(c, who+" "+ReviewLabel(a.Review.Decision)+" sin añadir texto.").FontSize(13).FontWeight(500)
			} else {
				v.askBlock(c, t, head, a.ReviewText)
			}
		}
		if !operate {
			ui.Text(c, "Solo lectura en este dispositivo").FontSize(12).TextColor(t.Muted)
			return
		}
		if msg := v.askErr[key]; msg != "" {
			ui.Text(c, msg).FontSize(12.5).TextColor(t.Danger).LineHeight(1.4).Selectable().Label("Error: " + msg)
		}
		placeholder := "Tu respuesta (opcional)"
		if owner && a.State == team.AskPendingOwner {
			placeholder = "Instrucción para tu agente (opcional)"
		} else if owner {
			placeholder = "Nota para quien revisará (opcional)"
		}
		d := v.draft(key)
		ui.TextInput(c.Key("text"), d).Placeholder(placeholder).Label(placeholder+" de la consulta "+a.Ask).
			Height(40).Padding(0, 12).Background(t.Bg).Border(1, t.WaitingBorder).Radius(10).FontSize(13).FillWidth().MinWidth(0)
		btn := func(id string, variant kit.Variant, text, aria string) bool {
			return kit.Button(c.Key(id), kit.ButtonOpts{Variant: variant, Label: text, Height: 36, FontSize: 13, Disabled: busy,
				Aria: aria + " (consulta " + a.Ask + ")"}).Clicked() && !busy
		}
		text := func() string { return strings.TrimSpace(*d) }
		ui.Row(c).Gap(8).Wrap().GapY(8).Children(func() {
			switch {
			case !owner:
				if btn("approve", kit.Primary, "Aprobar", "Aprobar la consulta") {
					v.askDo(key, it, "Revisión enviada", func(ctx context.Context) error {
						_, err := v.a.Backend.TeamAskAnswer(ctx, it.HostID, it.Team, a.Ask, backend.ReviewApprove, text())
						return err
					})
				}
				if btn("changes", kit.Outline, "Pedir cambios", "Pedir cambios en la consulta") {
					v.askDo(key, it, "Revisión enviada", func(ctx context.Context) error {
						_, err := v.a.Backend.TeamAskAnswer(ctx, it.HostID, it.Team, a.Ask, backend.ReviewChanges, text())
						return err
					})
				}
				if btn("reject", kit.Danger, "Rechazar", "Rechazar la consulta") {
					v.askDo(key, it, "Revisión enviada", func(ctx context.Context) error {
						_, err := v.a.Backend.TeamAskAnswer(ctx, it.HostID, it.Team, a.Ask, backend.ReviewReject, text())
						return err
					})
				}
			default:
				yes, done := "Confirmar", "Confirmación enviada"
				if a.State == team.AskPendingOwnerPre {
					yes, done = "Aprobar envío", "Envío aprobado"
				}
				if btn("confirm", kit.Primary, yes, yes+" la consulta") {
					v.askDo(key, it, done, func(ctx context.Context) error {
						_, err := v.a.Backend.TeamAskConfirm(ctx, it.HostID, it.Team, a.Ask, backend.ConfirmYes, text())
						return err
					})
				}
				if btn("reject", kit.Danger, "Rechazar", "Rechazar la consulta") {
					v.askDo(key, it, "Consulta rechazada", func(ctx context.Context) error {
						_, err := v.a.Backend.TeamAskConfirm(ctx, it.HostID, it.Team, a.Ask, backend.ConfirmReject, text())
						return err
					})
				}
				if !v.askFwd[key] && btn("forward", kit.Outline, "Reenviar", "Reenviar la consulta a otra persona") {
					v.askFwd[key] = true
				}
			}
		})
		if owner && v.askFwd[key] {
			f := v.draft(key + "/to")
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				in := ui.TextInput(c.Key("to"), f).Placeholder("@usuario o area:<área>").Label("Reenviar a (consulta "+a.Ask+")").
					Height(38).Padding(0, 10).Background(t.Bg).Border(1, t.Border).Radius(10).FontSize(13).Grow(1).Shrink(1).MinWidth(0).AutoFocus()
				to := strings.TrimSpace(*f)
				send := kit.Button(c.Key("forward-send"), kit.ButtonOpts{Variant: kit.Primary, Label: "Reenviar a…", Height: 38, FontSize: 13,
					Disabled: busy || to == "", Aria: "Enviar el reenvío de la consulta " + a.Ask}).Clicked()
				if (send || in.Submitted()) && !busy && to != "" {
					v.askDo(key, it, "Consulta reenviada a "+to, func(ctx context.Context) error {
						_, err := v.a.Backend.TeamAskForward(ctx, it.HostID, it.Team, a.Ask, to)
						return err
					})
				}
			})
		}
	})
}

// askDo runs an ask action off the UI thread; a failure stays inline on the
// card, a success clears its drafts (the card goes away on the next refresh).
func (v *View) askDo(key string, it AskItem, ok string, fn func(ctx context.Context) error) {
	a := v.a
	v.busy[key] = true
	delete(v.askErr, key)
	a.Go(func(ctx context.Context) {
		err := fn(ctx)
		a.Update(func() {
			delete(v.busy, key)
			if err != nil {
				v.askErr[key] = askErrText(err)
				return
			}
			delete(v.drafts, key)
			delete(v.drafts, key+"/to")
			delete(v.askFwd, key)
			a.Toasts.Success(ok)
		})
	})
}
