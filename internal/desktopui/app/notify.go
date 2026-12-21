package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// TurnDoneWindow groups "turn done" notifications per session.
const TurnDoneWindow = 30 * time.Second

// Notifier turns session transitions into desktop notifications, as
// Ajustes > Avisarme cuando says: an agent starts waiting, a turn ends
// (at most one per session every 30 s), a session exits, and from the
// boards an agent asks a question or marks a task blocked (a click opens
// the Panel), and from the teams a person or device asks to join a team I
// administer (a click opens the Equipo area on it). Muted sessions and a
// focused window get none. A click opens the session; MyGo notifications
// have no action buttons, so "responder desde el aviso" opens the session
// on its question instead of answering inside the notification.
type Notifier struct {
	a        *Context
	lastDone map[string]time.Time
	// Now is the clock (tests).
	Now func() time.Time
	// Sent records what was notified (tests): "title|body".
	Sent []string
}

// StartNotifier wires the notifier to the live sessions.
func StartNotifier(a *Context) *Notifier {
	n := &Notifier{a: a, lastDone: map[string]time.Time{}, Now: time.Now}
	a.Live.OnSessions = append(a.Live.OnSessions, n.onSessions)
	a.Live.OnBoards = append(a.Live.OnBoards, n.onBoards)
	a.Live.OnTeams = append(a.Live.OnTeams, n.onTeams)
	return n
}

// PanelPath is the route of the Panel area.
const PanelPath = "/panel"

// BoardSessionKey is the Session.Key() of an agentd session of a board.
func BoardSessionKey(hostID, name string) string {
	return hostID + "/" + string(backend.SourceAgentd) + "/" + name
}

// onBoards notifies new open questions and tasks newly blocked. A host's
// first board (and a host that comes back) only sets the baseline.
func (n *Notifier) onBoards(prev, next []backend.HostBoard) {
	if prev == nil {
		return
	}
	old := map[string]backend.HostBoard{}
	for _, b := range prev {
		old[b.HostID] = b
	}
	set := n.a.Prefs.Get()
	now := n.Now()
	for _, b := range next {
		p, ok := old[b.HostID]
		if !ok || p.Board.Sessions == nil && p.Err != "" {
			continue
		}
		before := map[string]proto.BoardSession{}
		for _, s := range p.Board.Sessions {
			before[s.Name] = s
		}
		host := n.a.Live.HostName(b.HostID)
		if set.NotifyQuestion {
			n.onTeamMessages(p, b, host)
			n.onApprovals(p, b, host)
		}
		for _, s := range b.Board.Sessions {
			key := BoardSessionKey(b.HostID, s.Name)
			if set.IsMuted(key, now) {
				continue
			}
			ps, known := before[s.Name]
			if set.NotifyQuestion {
				asked := map[int64]bool{}
				for _, q := range ps.Questions {
					asked[q.ID] = true
				}
				for _, q := range s.Questions {
					if !asked[q.ID] {
						n.sendAgent(key, withHost(s.Name+" pregunta", host), q.Body, b.HostID, s.Name)
					}
				}
			}
			if set.NotifyBlocked && known {
				was := map[string]string{}
				for _, t := range ps.Tasks {
					was[t.ID] = t.Status
				}
				for _, t := range s.Tasks {
					if t.Status == proto.TaskBlocked && was[t.ID] != proto.TaskBlocked {
						body := t.Title
						if t.Note != "" {
							body += " · " + t.Note
						}
						n.sendPanel(key, withHost(s.Name+" · tarea bloqueada", host), body)
					}
				}
			}
		}
	}
}

// onTeamMessages notifies the team messages that were not on the host's
// board before ("Mensaje de equipo"); a click opens the Panel, where the
// message is assigned to an agent.
func (n *Notifier) onTeamMessages(p, b backend.HostBoard, host string) {
	was := map[int64]bool{}
	for _, m := range p.Board.TeamMessages {
		was[m.ID] = true
	}
	for _, m := range b.Board.TeamMessages {
		if was[m.ID] {
			continue
		}
		n.sendPanel(fmt.Sprintf("team-msg:%s/%d", b.HostID, m.ID), withHost("Mensaje de equipo", host),
			m.FromUser+" te escribe en "+m.Team)
	}
}

// onApprovals notifies the approvals that were not on the host's board
// before; they are answered on the phone, so a click only opens the Panel.
func (n *Notifier) onApprovals(p, b backend.HostBoard, host string) {
	was := map[string]bool{}
	for _, a := range p.Board.Approvals {
		was[a.ID] = true
	}
	for _, a := range b.Board.Approvals {
		if !was[a.ID] {
			n.sendPanel("approval:"+b.HostID+"/"+a.ID, withHost("Aprobación pendiente", host), approvalWho(a)+" · apruébala en tu móvil")
		}
	}
}

// onTeams notifies cross asks that newly wait for me: a review to give
// (pending_reviewer) and an answer (or an owner_first question) waiting for
// my confirmation. A team's first load, and a team that was not listed
// before, only set the baseline. Settings.NotifyQuestion gates both; my own
// session's mute applies to its asks.
func (n *Notifier) onTeams(prev, next []backend.HostTeam) {
	if prev == nil {
		return
	}
	old := map[string]backend.HostTeam{}
	for _, t := range prev {
		old[t.Key()] = t
	}
	set := n.a.Prefs.Get()
	if set.NotifyTeamPending {
		for _, ht := range next {
			if p, ok := old[ht.Key()]; ok && p.Pending != nil && ht.Pending != nil {
				n.onAccessRequests(p, ht)
			}
		}
	}
	if !set.NotifyQuestion {
		return
	}
	now := n.Now()
	for _, ht := range next {
		p, ok := old[ht.Key()]
		if ok && p.Groups != nil && ht.Groups != nil {
			n.onGroupRequests(p, ht)
		}
		if !ok || p.AsksErr != "" || ht.AsksErr != "" {
			continue
		}
		before := map[string]string{}
		for _, a := range p.Asks {
			before[a.Role+"/"+a.Ask] = a.State
		}
		host := n.a.Live.HostName(ht.HostID)
		for _, a := range ht.Asks {
			if !a.WaitingForMe() || before[a.Role+"/"+a.Ask] == a.State {
				continue
			}
			user, sess, _ := strings.Cut(a.From, "/")
			key := BoardSessionKey(ht.HostID, sess)
			if a.Role == backend.AskRoleReviewer {
				n.sendPanel("team-ask:"+ht.Key()+"/"+a.Ask, withHost(user+" te pide una revisión", host), oneLine(a.Question, 160))
				continue
			}
			if set.IsMuted(key, now) {
				continue
			}
			title, body := sess+" · respuesta pendiente de confirmar", oneLine(a.Question, 160)
			if a.State == team.AskPendingOwnerPre {
				title = sess + " quiere hacer una consulta"
			} else if a.Review != nil {
				body = a.Review.Reviewer + " " + reviewWord(a.Review.Decision) + " · " + body
			}
			n.sendAgent("team-ask:"+ht.Key()+"/"+a.Ask, withHost(title, host), body, ht.HostID, sess)
		}
	}
}

// onGroupRequests notifies the join requests of groups I own that were not
// open before ("Solicitud de grupo"). A team whose groups were not loaded
// before only sets the baseline (the caller checks it).
func (n *Notifier) onGroupRequests(p, ht backend.HostTeam) {
	was := map[string]bool{}
	for _, r := range p.GroupRequests() {
		was[r.Group.Name+"/"+r.Request.User] = true
	}
	host := n.a.Live.HostName(ht.HostID)
	for _, r := range ht.GroupRequests() {
		if was[r.Group.Name+"/"+r.Request.User] {
			continue
		}
		n.sendPanel("team-group:"+ht.Key()+"/"+r.Group.Name+"/"+r.Request.User, withHost("Solicitud de grupo", host),
			"@"+r.Request.User+" quiere entrar en «"+GroupLabel(r.Group)+"»")
	}
}

// onAccessRequests notifies the pending members and devices of a team I
// administer that were not pending before ("Solicitud de acceso"); a click
// opens the Equipo area on that team. A team whose pending lists were not
// loaded before only sets the baseline (the caller checks it).
func (n *Notifier) onAccessRequests(p, ht backend.HostTeam) {
	was := map[string]bool{}
	for _, r := range accessRequestsOf(p) {
		was[r.Key()] = true
	}
	host := n.a.Live.HostName(ht.HostID)
	path := TeamPathFor(ht.HostID, ht.Status.Team)
	for _, r := range accessRequestsOf(ht) {
		if was[r.Key()] {
			continue
		}
		n.sendTo("agentd-team:"+r.Key(), withHost("Solicitud de acceso", host), r.Text(), path)
	}
}

func reviewWord(decision string) string {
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

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

func withHost(title, host string) string {
	if host != "" {
		return title + " · " + host
	}
	return title
}

// sendPanel sends a notification whose click opens the Panel.
func (n *Notifier) sendPanel(key, title, body string) {
	n.sendTo("agentd-panel:"+key, title, body, PanelPath)
}

// sendAgent sends a notification about a question of agent name of hostID
// (a mailbox question or a team ask waiting for my decision as its owner):
// its click opens that agent's questions screen, where it can be answered
// without the Panel.
func (n *Notifier) sendAgent(key, title, body, hostID, name string) {
	n.sendTo("agentd-panel:"+key, title, body, AgentQuestionsPath(hostID, name))
}

// sendTo sends a notification whose click opens path.
func (n *Notifier) sendTo(id, title, body, path string) {
	sh := n.a.ShellHost()
	if sh != nil && sh.Focused() {
		return
	}
	n.Sent = append(n.Sent, title+"|"+body)
	if sh == nil {
		return
	}
	sh.Notify(id, title, body, func() {
		n.a.Update(func() { n.a.Navigate(path) })
	})
}

func (n *Notifier) onSessions(prev, next []backend.Session) {
	if prev == nil {
		return // first snapshot: nothing changed yet
	}
	old := map[string]backend.Session{}
	for _, s := range prev {
		old[s.Key()] = s
	}
	set := n.a.Prefs.Get()
	now := n.Now()
	for _, s := range next {
		p, ok := old[s.Key()]
		if !ok || p.Status == s.Status || set.IsMuted(s.Key(), now) {
			continue
		}
		title := SessionTitle(s)
		if host := n.a.Live.HostName(s.HostID); host != "" {
			title += " · " + host
		}
		switch {
		case s.Status == "waiting" && set.NotifyWaiting:
			body := "Espera tu respuesta"
			if s.Preview != "" {
				body = s.Preview
			}
			n.send(s, title, body)
		case p.Status == "working" && s.Status == "idle" && set.NotifyTurnDone:
			if t, ok := n.lastDone[s.Key()]; ok && now.Sub(t) < TurnDoneWindow {
				continue
			}
			n.lastDone[s.Key()] = now
			body := "Turno terminado"
			if s.Preview != "" {
				body += " · «" + s.Preview + "»"
			}
			n.send(s, title, body)
		case s.Status == "exited" && set.NotifyExit:
			body := "Sesión terminada"
			if s.Info != nil && s.Info.ExitCode != nil {
				body = fmt.Sprintf("Sesión terminada · código %d", *s.Info.ExitCode)
			}
			n.send(s, title, body)
		}
	}
}

func (n *Notifier) send(s backend.Session, title, body string) {
	sh := n.a.ShellHost()
	if sh != nil && sh.Focused() {
		return
	}
	n.Sent = append(n.Sent, title+"|"+body)
	if sh == nil {
		return
	}
	path := SessionPath(s)
	sh.Notify("agentd:"+s.Key(), title, body, func() {
		n.a.Update(func() { n.a.Navigate(path) })
	})
}

// approvalWho names the requester of a pending approval: its session, or
// "tu usuario" for a local human requester.
func approvalWho(a proto.BoardApproval) string {
	if a.Session == "" {
		return "tu usuario"
	}
	return a.Session
}
