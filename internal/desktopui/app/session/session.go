// Package session is the session page of agentd-desktop (mockups 2 and 3):
// a header with status, the Chat tab built from the agentd semantic view
// (transcript, the pending question with numbered options, a composer that
// sends act prompt) and the Terminal tab (MyGo's terminal plugin fed by
// backend.Terminal, with the key bar, Interrumpir and Control/Observar).
// The agents area shows it beside the list on wide windows and alone on
// narrow ones. A relay host's device scope hides what the daemon would
// refuse: view = read only (no composer, no answers, the terminal only
// observes), operate = no Terminar. An ACP session (backend.Session.ACP:
// launched over the Agent Client Protocol) has no terminal: no Chat/Terminal
// selector and no Terminal tab (?tab=terminal falls back to the chat), its
// chat comes from op chat (source acp), permission requests are the usual
// option buttons (act choose) and Detener is act interrupt.
package session

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// Tabs.
const (
	TabChat = iota
	TabTerminal
)

// View is the state of one open session (UI thread only).
type View struct {
	a   *app.Context
	key string

	tab int
	// acp: the session is an ACP session (chat only).
	acp bool

	// chat
	draft       string
	sending     bool
	uploading   bool   // an image is being uploaded
	selected    string // option id picked in the pending card
	pendingKey  string // identity of the pending question the selection belongs to
	answering   bool
	focusDraft  bool
	sel         [2]int // composer selection of the last frame (runes)
	caret       int    // caret offset to restore after Ctrl+Enter (-1 = none)
	expanded    map[string]bool
	showTools   *bool           // tool cards shown in this view (nil = Settings.ChatHideTools)
	asText      map[string]bool // code blocks shown as normal text (codeblock.go)
	scroll      ui.ScrollState
	md          *markdown.Options // chat markup options (markdownOpts)
	mdKey       string
	following   bool // the chat is pinned to its newest line
	jump        bool // scroll to the bottom on the next frame
	queued      int
	inboxCancel context.CancelFunc

	term *termState
	// ts is the Equipo sheet (nil = closed).
	ts *teamSheet
	// kill is the Terminar confirmation.
	kill *app.Terminator
	ctx  context.Context
	stop context.CancelFunc
}

// New returns the page of session s.
func New(a *app.Context, s backend.Session) *View {
	ctx, stop := context.WithCancel(a.Ctx)
	v := &View{a: a, key: s.Key(), caret: -1, expanded: map[string]bool{}, asText: map[string]bool{}, ctx: ctx, stop: stop, kill: app.NewTerminator(a)}
	v.acp = s.ACP()
	if s.Source != backend.SourceAgentd {
		v.tab = TabTerminal
	}
	v.draft = a.Drafts.Get(v.key)
	v.pollInbox(s)
	return v
}

// Key is the session key the view shows.
func (v *View) Key() string { return v.key }

// Close stops the terminal and the polling.
func (v *View) Close() {
	v.stop()
	if v.term != nil {
		v.term.close()
		v.term = nil
	}
}

// Tab returns the selected tab (tests).
func (v *View) Tab() int { return v.tab }

// SetTab selects a tab. An ACP session has only the chat.
func (v *View) SetTab(t int) {
	if v.acp {
		t = TabChat
	}
	v.tab = t
}

// pollInbox counts the mailbox messages queued for the session (the chat's
// "1 mensaje en cola" hint), now and every 10 s.
func (v *View) pollInbox(s backend.Session) {
	if s.Source != backend.SourceAgentd || v.a.Backend == nil || !v.a.Live.Allows(s.HostID, backend.CapMailbox) {
		return
	}
	a := v.a
	a.Go(func(context.Context) {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			msgs, err := a.Backend.Inbox(v.ctx, s.HostID)
			if err == nil {
				n := 0
				for _, m := range msgs {
					if m.Recipient == s.Name && m.State == "queued" {
						n++
					}
				}
				a.Update(func() { v.queued = n })
			}
			select {
			case <-v.ctx.Done():
				return
			case <-t.C:
			}
		}
	})
}

// Build shows the session. back, when set, adds a back button (narrow
// windows).
func (v *View) Build(c *ui.Context, s backend.Session, back func()) {
	t := kit.Current()
	if v.acp = s.ACP(); v.acp && v.tab != TabChat {
		v.tab = TabChat
		if v.term != nil {
			v.term.close()
			v.term = nil
		}
	}
	view, viewErr := v.a.Views.Get(s)
	status := s.Status
	if view != nil && view.Status != "" {
		status = view.Status
	}
	ui.Column(c).Grow(1).MinHeight(0).MinWidth(0).AlignItems(ui.Stretch).Children(func() {
		v.header(c, t, s, view, status, back)
		switch {
		case v.tab == TabTerminal:
			v.terminalTab(c, t, s, view)
		case s.Source != backend.SourceAgentd:
			kit.EmptyState(c, kit.IconTerminal, "",
				"Las sesiones "+string(s.Source)+" no tienen vista chat: usa la terminal. Con agentd tendrías chat, aprobaciones y buzón.")
		default:
			v.chatTab(c, t, s, view, viewErr)
		}
	})
	v.a.Drafts.Set(v.key, v.draft)
	v.kill.Build(c)
	v.teamDialog(c, t, s)
	if view != nil && view.Attention.Set && status != "waiting" && v.tab == TabChat && v.a.Live.Allows(s.HostID, backend.CapOperate) && v.focused() {
		// Looking at a finished turn clears its attention, as the mobile app.
		// Only while the window has the focus: a session left open behind
		// other windows is redrawn on every change but nobody reads it, and
		// acking it would hide it from the phone's review queue. The shell
		// redraws when the focus comes back, which acks it then.
		v.ack(s)
	}
}

// focused reports whether the main window has the keyboard focus (true when
// there is no shell yet, as in headless tests that set none).
func (v *View) focused() bool {
	sh := v.a.ShellHost()
	return sh == nil || sh.Focused()
}

func (v *View) ack(s backend.Session) {
	a := v.a
	a.Go(func(ctx context.Context) { _ = a.Backend.ViewAck(ctx, s) })
}

func (v *View) header(c *ui.Context, t *kit.Tokens, s backend.Session, view *proto.View, status string, back func()) {
	host := v.a.Live.HostName(s.HostID)
	var parts []string
	if host != "" {
		parts = append(parts, host)
	}
	if v.tab == TabTerminal {
		if s.Info != nil && s.Info.Cols > 0 {
			parts = append(parts, fmt.Sprintf("%d×%d", s.Info.Cols, s.Info.Rows))
		}
		if s.Info != nil && s.Info.Attached > 0 {
			parts = append(parts, app.Plural(s.Info.Attached, "cliente", "clientes"))
		}
		if v.term != nil && v.term.observe {
			parts = append(parts, "observando")
		}
	} else {
		cwd := ""
		if view != nil {
			cwd = view.Cwd
		} else if s.Info != nil {
			cwd = s.Info.Cwd
		}
		if cwd != "" {
			parts = append(parts, cwd)
		}
		if s.Info != nil && s.Info.Turn > 0 {
			parts = append(parts, fmt.Sprintf("turno %d", s.Info.Turn))
		}
		if v.acp {
			parts = append(parts, acpLabel(s))
		}
	}
	hdr := ui.Column(c).Shrink(0).Padding(14, 20, 10, 16).Gap(12).BorderWidth(0, 0, 1, 0).BorderColor(t.Divider)
	if acc := app.AccountOf(s); acc != nil {
		// A subtle tint of the account colour: which profile this agent runs
		// under, at a glance.
		hdr.Background(app.AccountColor(acc).Alpha(0.08))
	}
	hdr.Children(func() {
		ui.Row(c).Gap(10).AlignItems(ui.Center).Children(func() {
			if back != nil && kit.IconButton(c, kit.IconBack, "Volver").Clicked() {
				back()
			}
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(2).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Text(c, app.SessionTitle(s)).FontSize(16).FontWeight(600).SingleLine().Ellipsis("…").Level(1).Shrink(1).MinWidth(0)
					app.AccountChip(c, s)
				})
				ui.Text(c, strings.Join(parts, " · ")).FontSize(12).TextColor(t.Muted).SingleLine().Ellipsis("…")
			})
			kit.StatusPill(c, status)
			if s.Source == backend.SourceAgentd {
				v.questionsButton(c, t, s)
			}
			if v.teamAvailable(s) {
				v.teamButton(c, s)
			}
			operate := v.a.Live.Allows(s.HostID, backend.CapOperate)
			if v.acp && operate && status == "working" && kit.Button(c.Key("stop"), kit.ButtonOpts{Variant: kit.Outline, Label: "Detener", Height: 34,
				Round: true, FontSize: 12, Tooltip: "Detener el turno del agente", Aria: "Detener el turno"}).Clicked() {
				v.interrupt(s)
			}
			if v.a.Live.Allows(s.HostID, backend.CapLaunch) && kit.Button(c.Key("terminate"), kit.ButtonOpts{Variant: kit.Danger, Label: "Terminar", Height: 34, Round: true, FontSize: 12,
				Tooltip: "Forzar cierre y borrar la sesión", Aria: "Terminar sesión"}).Clicked() {
				v.kill.Ask(s)
			}
			if v.tab == TabTerminal && !operate {
				ui.Text(c, "Solo ver").FontSize(12).TextColor(t.Muted)
			} else if v.tab == TabTerminal {
				observe := v.term != nil && v.term.observe
				label := "Control"
				if observe {
					label = "Observar"
				}
				if kit.Button(c.Key("mode"), kit.ButtonOpts{Variant: kit.Surface, Label: label, Height: 34, Round: true, FontSize: 12,
					Tooltip: "Cambiar modo de control", Aria: "Cambiar modo de control"}).Clicked() {
					v.setObserve(!observe)
				}
			} else if s.Source == backend.SourceAgentd {
				v.fontMenu(c)
				mail := v.a.Live.Allows(s.HostID, backend.CapMailbox)
				kit.IconButton(c.Key("more"), kit.IconMore, "Más acciones").Menu(func(m *ui.Menu) {
					if operate && m.Item("Interrumpir").Chosen() {
						v.interrupt(s)
					}
					if mail && m.Item("Ver buzón del host").Chosen() {
						v.a.Navigate("/mailbox/" + s.HostID)
					}
					if operate || mail {
						m.Separator()
					}
					show := v.toolsShown()
					if m.Item("Mostrar herramientas").Checked(show).Chosen() {
						show = !show
						v.showTools = &show
					}
				})
			}
		})
		if s.Source == backend.SourceAgentd && !v.acp {
			tab := v.tab
			if kit.Segmented(c.Key("tabs"), &tab, []string{"Chat", "Terminal"}, nil) {
				v.tab = tab
			}
		}
	})
}

// fontMenu is the chat's text menu: size up/down/default, the font and the
// line spacing.
// Changes are the saved default (Ajustes > Vista chat shows the same).
func (v *View) fontMenu(c *ui.Context) {
	set := v.a.Prefs.Get()
	kit.IconButton(c.Key("font"), kit.IconType, "Texto del chat").Menu(func(m *ui.Menu) {
		size := set.ChatSize()
		if m.Item("Texto más grande").Disabled(size >= app.MaxChatFontSize).Chosen() {
			v.saveChat(func(s *app.Settings) { s.ChatFontSize = min(s.ChatSize()+1, app.MaxChatFontSize) })
		}
		if m.Item("Texto más pequeño").Disabled(size <= app.MinChatFontSize).Chosen() {
			v.saveChat(func(s *app.Settings) { s.ChatFontSize = max(s.ChatSize()-1, app.MinChatFontSize) })
		}
		if m.Item("Tamaño por defecto").Disabled(size == app.DefaultChatFontSize).Chosen() {
			v.saveChat(func(s *app.Settings) { s.ChatFontSize = 0 })
		}
		m.Separator()
		for i, f := range app.ChatFonts {
			if m.Item(app.ChatFontLabels[i]).Checked(set.ChatFontOrDefault() == f).Chosen() {
				font := f
				v.saveChat(func(s *app.Settings) { s.ChatFont = font })
			}
		}
		m.Separator()
		m.Submenu("Interlineado", func(sm *ui.Menu) {
			for i, lh := range app.ChatLineHeights {
				if sm.Item(app.ChatLineLabels[i]).Checked(set.ChatLineHeightOrDefault() == lh).Chosen() {
					v.saveChat(func(s *app.Settings) { s.ChatLineHeight = lh })
				}
			}
		})
	})
}

func (v *View) saveChat(fn func(s *app.Settings)) {
	if err := v.a.Prefs.Update(fn); err != nil {
		v.a.Toasts.Error("No se pudieron guardar los ajustes", err.Error())
	}
}

func (v *View) interrupt(s backend.Session) {
	a := v.a
	if s.Source != backend.SourceAgentd {
		if v.term != nil {
			v.term.send([]byte{0x03})
		}
		return
	}
	a.Go(func(ctx context.Context) {
		if _, err := a.Backend.Act(ctx, s, proto.ActArgs{Name: s.Name, Action: "interrupt", Client: "agentd-desktop"}); err != nil {
			a.Toasts.Error("No se pudo interrumpir", app.ErrorText(err))
		}
	})
}

// acpLabel is the header's ACP note: "ACP", with the agent's name and
// version when the daemon reports them.
func acpLabel(s backend.Session) string {
	if s.Info != nil && s.Info.ACP != nil && s.Info.ACP.Agent != nil {
		a := s.Info.ACP.Agent
		name := a.Title
		if name == "" {
			name = a.Name
		}
		if a.Version != "" {
			name += " " + a.Version
		}
		return "ACP · " + name
	}
	return "ACP"
}

// questionsButton shows how many decisions this agent waits for (its open
// questions and its team asks waiting for me) and opens its questions screen
// (plan docs/plans/agentd/plans/agent-asks-screen_plan.md). Hidden at zero.
func (v *View) questionsButton(c *ui.Context, t *kit.Tokens, s backend.Session) {
	n := v.a.Live.AgentQuestionCount(s.HostID, s.Name)
	if n == 0 {
		return
	}
	tip := app.Plural(n, "pregunta pendiente", "preguntas pendientes")
	b := ui.ButtonBase(c.Key("questions")).Label(tip).Row().Gap(6).AlignItems(ui.Center).Height(34).Padding(0, 12).Radius(17).
		Background(t.WaitingBg).Border(1, t.Waiting).Cursor(ui.CursorPointer).Tooltip(tip)
	if b.Hovered() {
		b.Background(t.Raised)
	}
	b.Children(func() {
		kit.Icon(c, kit.IconQuestion).FontSize(16).TextColor(t.Waiting)
		ui.Text(c, strconv.Itoa(n)).FontSize(13).FontWeight(600).TextColor(t.Waiting)
	})
	if b.Clicked() {
		v.a.Navigate(app.AgentQuestionsPath(s.HostID, s.Name))
	}
}
