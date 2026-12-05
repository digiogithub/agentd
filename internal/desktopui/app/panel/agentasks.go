package panel

import (
	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/egoist/mygo/ui"
)

// The questions screen of one agent (plan
// docs/plans/agentd/plans/agent-asks-screen_plan.md): opened from the chat header's
// question count, it lists only what that agent waits for (its open mailbox
// questions and its team asks waiting for my decision as owner) with the
// Panel's own cards, so the human answers without going to the Panel. The
// Panel is unchanged.

func init() {
	app.Register(app.Area{
		ID: "agentasks", Path: app.AgentQuestionsBase, Title: "Preguntas del agente", Section: app.SectionHidden, Parent: "agents",
		Patterns: []string{app.AgentQuestionsBase + "/{host}/{session}"},
		New:      func(a *app.Context) app.View { return NewAgentQuestions(a) },
	})
}

// AgentQuestions is the area view; it keeps its own Panel state (drafts,
// busy flags) apart from the Panel's.
type AgentQuestions struct {
	v *View
}

// NewAgentQuestions returns the questions screen.
func NewAgentQuestions(a *app.Context) *AgentQuestions { return &AgentQuestions{v: New(a)} }

// AgentAskItems are the team asks of session name of hostID waiting for my
// decision, oldest first.
func AgentAskItems(l *app.Live, hostID, name string) []AskItem {
	var out []AskItem
	for _, it := range AskItems(l, hostID) {
		if app.IsAgentAsk(it.Ask, name) {
			out = append(out, it)
		}
	}
	return out
}

// Build shows the screen.
func (q *AgentQuestions) Build(c *ui.Context, r *ui.Route) {
	v := q.v
	a := v.a
	t := kit.Current()
	now := v.Now()
	hostID, name := routeParam(r, "host"), routeParam(r, "session")
	ag, ok := FindAgent(a.Live, hostID, name)
	asks := AgentAskItems(a.Live, hostID, name)
	ui.Column(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		back := kit.RouteHeader(c, "Preguntas de "+name, v.hostLabel(hostID), func() {
			if ok && kit.Button(c.Key("open-chat"), kit.ButtonOpts{Variant: kit.Primary, Label: "Abrir chat", Height: 36, FontSize: 13,
				Aria: "Abrir el chat de " + name}).Clicked() {
				v.open(ag.Session)
			}
		})
		if back {
			if ok {
				a.Router.Replace(app.SessionPath(ag.Session))
			} else {
				a.Router.Replace(app.DefaultPath)
			}
			return
		}
		if !ok {
			if !a.Live.SessionsLoaded {
				kit.EmptyState(c, "", "", "Cargando…")
				return
			}
			kit.EmptyState(c, kit.IconQuestion, "Esta sesión ya no está", "Puede haber terminado o haberse eliminado.")
			return
		}
		qs := ag.Questions()
		if len(qs) == 0 && len(asks) == 0 {
			ui.Column(c).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(14).Children(func() {
				kit.EmptyState(c, kit.IconQuestion, "Sin preguntas pendientes", name+" no espera ninguna respuesta tuya.")
				if kit.Button(c.Key("back-chat"), kit.ButtonOpts{Variant: kit.Outline, Label: "Volver al chat", Height: 36, FontSize: 13}).Clicked() {
					v.open(ag.Session)
				}
			})
			return
		}
		views := 0
		ui.Scroll(c.Key("agent-questions")).Grow(1).MinHeight(0).Padding(16, 24, 24, 24).Children(func() {
			ui.Column(c).MaxWidth(DetailMaxWidth).Gap(12).Children(func() {
				for _, bq := range qs {
					it := Item{Kind: ItemQuestion, Agent: ag, Question: bq, Since: bq.CreatedAt}
					v.questionCard(c.Key(it.Key()), t, it, now, &views)
				}
				for _, it := range asks {
					v.askCard(c.Key(it.Key()), t, it, now)
				}
			})
		})
	})
}
