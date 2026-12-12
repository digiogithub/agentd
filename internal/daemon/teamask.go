package daemon

// Team cross asks, member daemon side (design docs/design/team-channels.md
// §10, §16, §16.1), story AGED-US-0058.
//
//   - op team_ask (sessions only, backs agentd_team_ask and `agentd ask
//     --team`): a joined session with cap ask asks @user or area:x. The daemon
//     forwards hub op ask, keeps the question as the session's own sent message
//     (kind question, gid = hub ask id) and, when a task is named, sets it
//     blocked with note "waiting for @beto".
//   - ops team_asks / team_ask_answer / team_ask_confirm / team_ask_forward
//     (humans and owner relay devices): app-signed statements pass through
//     after a local fail-fast check.
//   - hub ask.* events become team.ask bus events (push team_ask /
//     team_confirm). When an ask of one of OUR agents closes, the daemon fetches
//     it (asks role owner), verifies everything with team.VerifyAsk plus the
//     local question record, and only then stores a reply of kind team_answer
//     whose body is the §10 notice; the delivery loop types it in. Anything
//     that does not verify injects nothing: log, audit, team.ask verify_failed.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/digiogithub/agentd/internal/delivery"
	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/session"
	"github.com/digiogithub/agentd/internal/team"
)

// teamAskMu serializes the delivery of ask answers (event, op and resync
// paths may see the same ask at once; the mailbox gid dedupes too).
var teamAskMu sync.Mutex

// teamAskWaitNote is the prefix of the note a blocked asking task carries.
const teamAskWaitNote = "waiting for "

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// teamAskDispatch serves the team ask ops.
func (s *Server) teamAskDispatch(ctx context.Context, req proto.Request, who caller) (any, error) {
	if req.Op == proto.OpTeamAsk {
		var a proto.TeamAskArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamAskOp(ctx, who, a)
	}
	if !who.human() {
		return nil, proto.Errorf(proto.CodeForbidden, "%s: only a human answers or confirms team asks", req.Op)
	}
	switch req.Op {
	case proto.OpTeamAsks:
		var a proto.TeamAsksArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamAsksOp(ctx, a)
	case proto.OpTeamAskAnswer:
		var a proto.TeamAskAnswerArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamAskAnswerOp(ctx, a)
	case proto.OpTeamAskConfirm:
		var a proto.TeamAskConfirmArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamAskConfirmOp(ctx, a)
	case proto.OpTeamAskForward:
		var a proto.TeamAskForwardArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.teamAskForwardOp(ctx, a)
	}
	return nil, proto.Errorf(proto.CodeInvalid, "unknown op %q", req.Op)
}

func (l *teamLink) user() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.link.User
}

// teamAskTarget parses a team_ask / forward target: "@user", "area:x" or a
// full team address of teamName.
func teamAskTarget(teamName, to string) (team.Address, error) {
	to = strings.TrimSpace(to)
	if strings.HasPrefix(to, team.AddressPrefix) {
		a, err := team.ParseAddress(to)
		if err != nil {
			return a, proto.WithCode(proto.CodeInvalid, err)
		}
		if a.Team != teamName {
			return a, proto.Errorf(proto.CodeForbidden, "team ask: %s is not joined to team %s", to, a.Team)
		}
		to = a.Target()
	}
	a, err := team.ParseTarget(teamName, to)
	if err != nil {
		return a, proto.WithCode(proto.CodeInvalid, err)
	}
	if a.Kind != team.AddrUser && a.Kind != team.AddrArea {
		return a, proto.Errorf(proto.CodeInvalid, "team ask: to must be @user or area:<area>")
	}
	return a, nil
}

// ---- team_ask (sessions) ----

func (s *Server) teamAskOp(ctx context.Context, who caller, a proto.TeamAskArgs) (proto.TeamAskResult, error) {
	if !who.session {
		return proto.TeamAskResult{}, proto.Errorf(proto.CodeForbidden, "team_ask: only a joined agent session asks the team (humans use the app)")
	}
	j := s.teamJoinOf(who.id)
	if j == nil {
		return proto.TeamAskResult{}, proto.Errorf(proto.CodeForbidden, "team_ask: not joined to a team")
	}
	if a.Team != "" && a.Team != j.Team {
		return proto.TeamAskResult{}, proto.Errorf(proto.CodeForbidden, "team_ask: %s is not joined to team %s", who.id, a.Team)
	}
	if !joinHas(j, team.CapAsk) {
		return proto.TeamAskResult{}, proto.Errorf(proto.CodeForbidden, "team_ask: %s lacks cap ask", who.id)
	}
	to, err := teamAskTarget(j.Team, a.To)
	if err != nil {
		return proto.TeamAskResult{}, err
	}
	l, err := s.teamPick(j.Team)
	if err != nil {
		return proto.TeamAskResult{}, err
	}
	max := team.MaxMsgBytes
	if b, _, err := s.teamRoster(l); err == nil {
		max = b.Policy.EffectiveMaxMsgBytes()
	}
	if err := team.CheckAskArgs(a.Question, a.Options, a.Task, max); err != nil {
		return proto.TeamAskResult{}, proto.Errorf(proto.CodeInvalid, "team_ask: %v", err)
	}
	if s.teamSecretFilter(who.id, l.name).Blocked(a.Question + "\n" + strings.Join(a.Options, "\n")) {
		s.Log.Warn("team: ask blocked by the secret filter", "team", l.name, "session", who.id)
		s.teamAudit("blocked", map[string]any{"team": l.name, "session": who.id, "to": to.Target(), "reason": "secret", "op": "ask"})
		return proto.TeamAskResult{}, proto.Errorf(proto.CodeForbidden, "team_ask: blocked by the secret filter")
	}
	return s.teamAskOpen(ctx, l, who.id, to, a.Question, a.Options, a.Task, 0)
}

// teamAskOpen opens a hub ask from session and records it locally: a new
// question record, or (forward: reuse > 0) the existing record retargeted.
func (s *Server) teamAskOpen(ctx context.Context, l *teamLink, sess string, to team.Address, question string, options []string,
	task string, reuse int64) (proto.TeamAskResult, error) {
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamAskResult{}, err
	}
	var res team.AskResult
	gid := s.teamGIDPrefix() + "-ask-" + randHex(6)
	if err := teamHubCall(ctx, tun, team.OpAsk, team.AskArgs{GID: gid, From: sess, To: to.Target(), Question: question,
		Options: options, Task: task}, &res); err != nil {
		return proto.TeamAskResult{}, err
	}
	addr := team.Address{Kind: to.Kind, Team: l.name, User: to.User, Area: to.Area}.String()
	var id int64
	if reuse > 0 {
		if err := s.Store.RetargetTeamAsk(ctx, reuse, res.Ask, addr); err != nil {
			return proto.TeamAskResult{}, err
		}
		id = reuse
	} else {
		m, err := s.Store.InsertTeamAsk(ctx, mailbox.TeamAskRecord{From: sess, To: addr, GID: res.Ask, Question: question,
			Options: options, Task: task, Origin: team.SessionAddress(l.name, l.user(), sess).String()})
		if err != nil {
			// Without the local record no answer could be delivered: withdraw it.
			_ = teamHubCall(ctx, tun, team.OpAskCancel, team.AskCancelArgs{Ask: res.Ask}, nil)
			return proto.TeamAskResult{}, err
		}
		id = m.ID
	}
	if task != "" {
		s.teamAskBlockTask(sess, task, res.Reviewers)
	}
	s.teamAudit("ask", map[string]any{"team": l.name, "session": sess, "to": to.Target(), "id": id, "ask": res.Ask,
		"qhash": res.QHash, "reviewers": res.Reviewers, "question": team.TextHash(question)})
	s.Log.Info("team ask opened", "team", l.name, "session", sess, "to", to.Target(), "ask", res.Ask, "id", id)
	s.publish(proto.EvTeamAsk, "", proto.TeamAskEventData{Team: l.name, Ask: res.Ask, State: res.State, Role: team.AskRoleAgent})
	reviewers := res.Reviewers
	if reviewers == nil {
		reviewers = []string{}
	}
	return proto.TeamAskResult{ID: id, Team: l.name, Ask: res.Ask, QHash: res.QHash, Reviewers: reviewers,
		Expires: res.Expires, State: res.State}, nil
}

// ---- tasks ----

func teamAskWaiting(reviewers []string) string {
	at := make([]string, len(reviewers))
	for i, r := range reviewers {
		at[i] = "@" + r
	}
	return teamAskWaitNote + strings.Join(at, ", ")
}

// teamAskBlockTask sets the asking session's task blocked with note "waiting
// for @beto"; a task id the session's list does not hold is left alone.
func (s *Server) teamAskBlockTask(sess, id string, reviewers []string) {
	e, err := s.lookup(sess)
	if err != nil {
		return
	}
	st, note := proto.TaskBlocked, teamAskWaiting(reviewers)
	if _, _, err := s.taskUpdateLocked(sess, e, proto.TaskUpdateArgs{ID: id, Status: &st, Note: &note}, "", cleanNote(note)); err != nil {
		s.Log.Info("team: asking task not blocked", "session", sess, "task", id, "err", err)
	}
}

// teamAskRestoreTask puts a task this ask blocked back to in_progress (only
// while it is still blocked with our note: the agent may have moved on).
func (s *Server) teamAskRestoreTask(sess, id string) {
	e, err := s.lookup(sess)
	if err != nil || id == "" {
		return
	}
	e.mu.Lock()
	i := slices.IndexFunc(e.tasks.tasks, func(t proto.Task) bool { return t.ID == id })
	ours := i >= 0 && e.tasks.tasks[i].Status == proto.TaskBlocked && strings.HasPrefix(e.tasks.tasks[i].Note, teamAskWaitNote)
	e.mu.Unlock()
	if !ours {
		return
	}
	st, note := proto.TaskInProgress, ""
	_, _, _ = s.taskUpdateLocked(sess, e, proto.TaskUpdateArgs{ID: id, Status: &st, Note: &note}, "", "")
}

// ---- human ops ----

func (s *Server) teamAsksOp(ctx context.Context, a proto.TeamAsksArgs) (proto.TeamAsksResult, error) {
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamAsksResult{}, err
	}
	switch a.Role {
	case team.AskRoleReviewer, team.AskRoleOwner, team.AskRoleAgent:
	default:
		return proto.TeamAsksResult{}, proto.Errorf(proto.CodeInvalid, "team_asks: role must be reviewer, owner or agent")
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamAsksResult{}, err
	}
	args := team.AsksArgs{Role: a.Role}
	if a.Role != team.AskRoleReviewer {
		args.Session = a.Name
	}
	if len(a.States) == 1 {
		args.State = a.States[0]
	}
	var raw struct {
		Asks []json.RawMessage `json:"asks"`
	}
	if err := teamHubCall(ctx, tun, team.OpAsks, args, &raw); err != nil {
		return proto.TeamAsksResult{}, err
	}
	out := proto.TeamAsksResult{Asks: make([]json.RawMessage, 0, len(raw.Asks))}
	for _, r := range raw.Asks {
		if len(a.States) > 1 {
			var st struct {
				State string `json:"state"`
			}
			if json.Unmarshal(r, &st) != nil || !slices.Contains(a.States, st.State) {
				continue
			}
		}
		out.Asks = append(out.Asks, r)
	}
	return out, nil
}

// teamAskFetch returns one ask as the owner (or reviewer) sees it.
func teamAskFetch(ctx context.Context, tun *relayclient.Tunnel, role, id string) (team.AskInfo, error) {
	var res team.AsksResult
	if err := teamHubCall(ctx, tun, team.OpAsks, team.AsksArgs{Role: role, Ask: id}, &res); err != nil {
		return team.AskInfo{}, err
	}
	for _, a := range res.Asks {
		if a.Ask == id {
			return a, nil
		}
	}
	return team.AskInfo{}, proto.Errorf(proto.CodeNotFound, "team: no ask %q for role %s", id, role)
}

func (s *Server) teamAskAnswerOp(ctx context.Context, a proto.TeamAskAnswerArgs) (proto.TeamAskStateResult, error) {
	const op = proto.OpTeamAskAnswer
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamAskStateResult{}, err
	}
	var rv team.SignedReview
	if err := json.Unmarshal(a.Review, &rv); err != nil {
		return proto.TeamAskStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: bad review: %v", op, err)
	}
	user := l.user()
	if rv.Reviewer != user || rv.Ask != a.Ask {
		return proto.TeamAskStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: the review must be signed by %s for ask %s", op, user, a.Ask)
	}
	b, _, err := s.teamRoster(l)
	if err != nil {
		return proto.TeamAskStateResult{}, err
	}
	if rv.Text != team.TextHash(a.Text) {
		return proto.TeamAskStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: text does not match the review's text hash", op)
	}
	if err := rv.Verify(team.ApproverResolver(b, user)); err != nil {
		return proto.TeamAskStateResult{}, proto.WithCode(proto.CodeForbidden, err)
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamAskStateResult{}, err
	}
	var res team.AskStateResult
	if err := teamHubCall(ctx, tun, team.OpAskAnswer, team.AskAnswerArgs{Ask: a.Ask, Review: rv, Text: a.Text}, &res); err != nil {
		s.teamAudit("ask_answer_refused", map[string]any{"team": l.name, "ask": a.Ask, "kid": rv.KID, "code": proto.CodeOf(err)})
		return proto.TeamAskStateResult{}, err
	}
	s.teamAudit("ask_answer", map[string]any{"team": l.name, "ask": a.Ask, "kid": rv.KID, "decision": rv.Decision, "text": team.TextHash(rv.Text)})
	s.publish(proto.EvTeamAsk, "", proto.TeamAskEventData{Team: l.name, Ask: a.Ask, State: res.State, Role: team.AskRoleReviewer})
	return proto.TeamAskStateResult{Ask: res.Ask, State: res.State}, nil
}

func (s *Server) teamAskConfirmOp(ctx context.Context, a proto.TeamAskConfirmArgs) (proto.TeamAskStateResult, error) {
	const op = proto.OpTeamAskConfirm
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamAskStateResult{}, err
	}
	var cf team.SignedConfirm
	if err := json.Unmarshal(a.Confirm, &cf); err != nil {
		return proto.TeamAskStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: bad confirm: %v", op, err)
	}
	user := l.user()
	if cf.Owner != user || cf.Ask != a.Ask {
		return proto.TeamAskStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: the confirmation must be signed by %s for ask %s", op, user, a.Ask)
	}
	if cf.Text != team.TextHash(a.Text) {
		return proto.TeamAskStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: text does not match the confirmation's text hash", op)
	}
	b, _, err := s.teamRoster(l)
	if err != nil {
		return proto.TeamAskStateResult{}, err
	}
	if err := cf.Verify(team.ApproverResolver(b, user)); err != nil {
		return proto.TeamAskStateResult{}, proto.WithCode(proto.CodeForbidden, err)
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamAskStateResult{}, err
	}
	var res team.AskStateResult
	if err := teamHubCall(ctx, tun, team.OpAskConfirm, team.AskConfirmArgs{Ask: a.Ask, Confirm: cf, Text: a.Text}, &res); err != nil {
		s.teamAudit("ask_confirm_refused", map[string]any{"team": l.name, "ask": a.Ask, "kid": cf.KID, "code": proto.CodeOf(err)})
		return proto.TeamAskStateResult{}, err
	}
	s.teamAudit("ask_confirm", map[string]any{"team": l.name, "ask": a.Ask, "kid": cf.KID, "decision": cf.Decision,
		"pre": cf.IsPre(), "text": team.TextHash(cf.Text), "state": res.State})
	s.publish(proto.EvTeamAsk, "", proto.TeamAskEventData{Team: l.name, Ask: a.Ask, State: res.State, Role: team.AskRoleOwner})
	if !team.AskOpen(res.State) {
		s.teamAskFinal(ctx, l, tun, a.Ask) // the hub event does the same; deduped
	}
	return proto.TeamAskStateResult{Ask: res.Ask, State: res.State}, nil
}

func (s *Server) teamAskForwardOp(ctx context.Context, a proto.TeamAskForwardArgs) (proto.TeamAskResult, error) {
	const op = proto.OpTeamAskForward
	l, err := s.teamPick(a.Team)
	if err != nil {
		return proto.TeamAskResult{}, err
	}
	tun, err := l.liveTunnel()
	if err != nil {
		return proto.TeamAskResult{}, err
	}
	old, err := teamAskFetch(ctx, tun, team.AskRoleOwner, a.Ask)
	if err != nil {
		return proto.TeamAskResult{}, err
	}
	if !team.AskOpen(old.State) {
		return proto.TeamAskResult{}, proto.Errorf(proto.CodeConflict, "%s: ask %s is already %s", op, a.Ask, old.State)
	}
	q, err := s.Store.ByGID(ctx, l.name, a.Ask)
	if err != nil || q.Kind != mailbox.KindQuestion {
		return proto.TeamAskResult{}, proto.Errorf(proto.CodeNotFound, "%s: ask %s was not opened by a session of this daemon", op, a.Ask)
	}
	_, sess, _ := strings.Cut(old.From, "/")
	if sess != q.Sender {
		return proto.TeamAskResult{}, proto.Errorf(proto.CodeConflict, "%s: ask %s does not match its local record", op, a.Ask)
	}
	to, err := teamAskTarget(l.name, a.To)
	if err != nil {
		return proto.TeamAskResult{}, err
	}
	// New ask first, then the local record moves to it, then the old ask is
	// cancelled: its ask.cancelled event no longer finds a local record.
	res, err := s.teamAskOpen(ctx, l, sess, to, old.Question, old.Options, old.Task, q.ID)
	if err != nil {
		return proto.TeamAskResult{}, err
	}
	if err := teamHubCall(ctx, tun, team.OpAskCancel, team.AskCancelArgs{Ask: a.Ask}, nil); err != nil {
		s.Log.Warn("team: forwarded ask not cancelled on the hub", "team", l.name, "ask", a.Ask, "err", err)
	}
	s.teamAudit("ask_forward", map[string]any{"team": l.name, "ask": a.Ask, "new": res.Ask, "to": to.Target()})
	return res, nil
}

// ---- hub events ----

// teamAskEvent handles a hub ask.* event: a team.ask bus event for the
// apps (and push), and the delivery check when one of our asks closed.
func (s *Server) teamAskEvent(ctx context.Context, l *teamLink, tun *relayclient.Tunnel, kind string, data json.RawMessage) {
	var ev team.AskEvent
	if json.Unmarshal(data, &ev) != nil || ev.Ask == "" {
		s.Log.Warn("team: bad ask event", "team", l.name, "kind", kind)
		return
	}
	role := team.AskRoleReviewer
	if ev.Owner == l.user() {
		role = team.AskRoleOwner
	}
	s.publish(proto.EvTeamAsk, "", proto.TeamAskEventData{Team: l.name, Ask: ev.Ask, State: ev.State, Role: role})
	if role == team.AskRoleOwner && !team.AskOpen(ev.State) {
		s.teamAskFinal(ctx, l, tun, ev.Ask)
	}
}

// teamAsksResync delivers the closed asks of our agents that were missed
// while the link was down (after every connection).
func (s *Server) teamAsksResync(ctx context.Context, l *teamLink, tun *relayclient.Tunnel) {
	var res team.AsksResult
	if err := teamHubCall(ctx, tun, team.OpAsks, team.AsksArgs{Role: team.AskRoleOwner}, &res); err != nil {
		if ctx.Err() == nil {
			s.Log.Info("team: asks not fetched", "team", l.name, "err", err)
		}
		return
	}
	for _, a := range res.Asks {
		if team.AskOpen(a.State) {
			continue
		}
		if q, err := s.Store.ByGID(ctx, l.name, a.Ask); err != nil || q.State == mailbox.StateReplied {
			continue
		}
		s.teamAskDeliver(ctx, l, a)
	}
}

// teamAskFinal fetches a closed ask of one of our agents and delivers it.
func (s *Server) teamAskFinal(ctx context.Context, l *teamLink, tun *relayclient.Tunnel, id string) {
	if q, err := s.Store.ByGID(ctx, l.name, id); err != nil || q.State == mailbox.StateReplied {
		return // not opened here (another host of ours, or forwarded) or already delivered
	}
	a, err := teamAskFetch(ctx, tun, team.AskRoleOwner, id)
	if err != nil {
		s.Log.Info("team: closed ask not fetched (retried after a reconnect)", "team", l.name, "ask", id, "err", err)
		return
	}
	s.teamAskDeliver(ctx, l, a)
}

// teamAskVerify checks a closed ask against the roster head and the local
// question record q.
func (s *Server) teamAskVerify(l *teamLink, a *team.AskInfo, q mailbox.Message) error {
	b, _, err := s.teamRoster(l)
	if err != nil {
		return err
	}
	return teamAskCheck(b, l.name, l.user(), a, q)
}

// teamAskCheck is teamAskVerify's pure part: team.VerifyAsk plus the binding
// to what the session asked (owner = our user, from = the asking session,
// question, options and task unchanged).
func teamAskCheck(b *team.RosterBody, teamName, user string, a *team.AskInfo, q mailbox.Message) error {
	if err := team.VerifyAsk(a, teamName, b); err != nil {
		return err
	}
	switch {
	case a.Owner != user:
		return errors.New("the ask's owner is not this daemon's user")
	case a.From != user+"/"+q.Sender:
		return errors.New("the ask is not from the session that asked")
	case a.Question != q.Body || !slices.Equal(a.Options, q.Options) || a.Task != q.Task:
		return errors.New("the ask's question, options or task differ from what the session asked")
	}
	return nil
}

// teamAskDeliver verifies a closed ask and stores its notice for the asking
// session.
func (s *Server) teamAskDeliver(ctx context.Context, l *teamLink, a team.AskInfo) {
	teamAskMu.Lock()
	defer teamAskMu.Unlock()
	q, err := s.Store.ByGID(ctx, l.name, a.Ask)
	if err != nil || q.Kind != mailbox.KindQuestion || q.State == mailbox.StateReplied {
		return
	}
	if err := s.teamAskVerify(l, &a, q); err != nil {
		s.Log.Warn("team: ask answer failed verification; nothing delivered", "team", l.name, "ask", a.Ask, "session", q.Sender, "err", err)
		s.teamAudit("ask_verify_failed", map[string]any{"team": l.name, "ask": a.Ask, "session": q.Sender, "id": q.ID, "state": a.State})
		s.publish(proto.EvTeamAsk, "", proto.TeamAskEventData{Team: l.name, Ask: a.Ask, State: proto.TeamAskVerifyFailed, Role: team.AskRoleOwner})
		return
	}
	var body string
	switch {
	case a.State == team.AskExpired || a.State == team.AskCancelled:
		body = delivery.TeamAskClosed(q.ID, a.State)
	case a.Review == nil: // owner_first ask rejected before review (verified)
		body = delivery.TeamAskPreRejected(q.ID, a.Owner, a.PreText)
	default:
		body = delivery.TeamAskAnswered(q.ID, a.Review.Reviewer, team.AskReviewArea(a.To), a.Review.Decision, a.ReviewText,
			a.Owner, a.State == team.AskConfirmed, a.ConfirmText)
	}
	m, inserted, err := s.Store.InsertTeamAnswer(ctx, q, humanAddr(os.Getuid()), a.Ask+"/"+a.State, body)
	if err != nil {
		s.Log.Warn("team: ask answer not stored (retried after a reconnect)", "team", l.name, "ask", a.Ask, "err", err)
		return
	}
	if !inserted {
		return
	}
	s.teamAudit("ask_delivered", map[string]any{"team": l.name, "ask": a.Ask, "session": q.Sender, "id": m.ID, "state": a.State})
	s.Log.Info("team ask answer queued", "team", l.name, "ask", a.Ask, "session", q.Sender, "id", m.ID, "state", a.State)
	s.teamAskRestoreTask(q.Sender, q.Task)
	s.publishMail(proto.EvMailQueued, m.ID, m.Sender, m.Recipient)
	if e, err := s.lookup(q.Sender); err == nil && e.sess.State() != session.StateExited {
		s.kick(q.Sender)
	}
}
