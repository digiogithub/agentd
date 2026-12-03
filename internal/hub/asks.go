package hub

// Cross asks (design §5, §8 ask ops, §8.1, §10, §14), story AGED-US-0058.
//
// An agent session the caller joined with cap ask opens an ask to "@user" or
// "area:<area>". The hub resolves the reviewers (the asking agent's owner is
// never one: separation of duties), applies the rate limits, computes the
// qhash and stores the ask. Reviewers answer with an app-signed review
// (ask_answer), the owner confirms with an app-signed confirmation
// (ask_confirm); with policy ask_outbound = owner_first the owner first signs
// a pre-approval (a confirm statement with review "-") before reviewers see
// the ask. The hub checks every signature against the roster head (devices of
// the right user, policy approvals_require_hw) and every statement field
// against the stored ask; the owner's daemon checks everything again before it
// tells the agent. Events go to the users involved only: ask.created to the
// reviewers (and to the owner while owner_first waits for it), ask.answered to
// the owner only, ask.confirmed|rejected|cancelled|expired to the owner and
// the reviewers who saw the ask. Review and confirm texts never travel in
// events: the owner's daemon fetches them with op asks.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// Ask sweep timings.
const (
	askSweepInterval = 30 * time.Second
	askPurgeEvery    = time.Hour
)

var (
	askOpenStates   = []string{team.AskPendingOwnerPre, team.AskPendingReviewer, team.AskPendingOwner}
	askClosedStates = []string{team.AskConfirmed, team.AskRejected, team.AskExpired, team.AskCancelled}
)

// asksDispatch serves the ask ops; ok=false for any other op.
func (s *Server) asksDispatch(ctx context.Context, c caller, req proto.Request) (any, bool, error) {
	var (
		out any
		err error
	)
	switch req.Op {
	case team.OpAsk:
		var a team.AskArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.ask(ctx, c, a)
		}
	case team.OpAskAnswer:
		var a team.AskAnswerArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.askAnswer(ctx, c, a)
		}
	case team.OpAskConfirm:
		var a team.AskConfirmArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.askConfirm(ctx, c, a)
		}
	case team.OpAskCancel:
		var a team.AskCancelArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.askCancel(ctx, c, a)
		}
	case team.OpAsks:
		var a team.AsksArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.asks(ctx, c, a)
		}
	default:
		return nil, false, nil
	}
	return out, true, err
}

// askInfo converts a stored ask (signed statements decoded).
func (s *Server) askInfo(a hubstore.Ask) team.AskInfo {
	info := team.AskInfo{
		AskStatement: team.AskStatement{Team: s.team, Ask: a.ID, From: a.FromUser + "/" + a.FromSession, To: a.Target,
			Question: a.Question, Options: a.Options, Task: a.Task, Created: a.Created},
		Owner: a.FromUser, QHash: a.QHash, State: a.State, Reviewers: a.Reviewers, Expires: a.Expires,
		PreText: a.PreText, ReviewText: a.ReviewText, ConfirmText: a.ConfirmText,
	}
	if info.Reviewers == nil {
		info.Reviewers = []string{}
	}
	if a.Pre != "" {
		var p team.SignedConfirm
		if json.Unmarshal([]byte(a.Pre), &p) == nil {
			info.Pre = &p
		}
	}
	if a.Review != "" {
		var r team.SignedReview
		if json.Unmarshal([]byte(a.Review), &r) == nil {
			info.Review = &r
		}
	}
	if a.Confirm != "" {
		var cf team.SignedConfirm
		if json.Unmarshal([]byte(a.Confirm), &cf) == nil {
			info.Confirm = &cf
		}
	}
	return info
}

// askEvent publishes kind about a to each user (one event per user: the bus
// audience is a single user).
func (s *Server) askEvent(kind string, a hubstore.Ask, users ...string) {
	ev := team.AskEvent{Ask: a.ID, State: a.State, From: a.FromUser + "/" + a.FromSession, Owner: a.FromUser}
	seen := map[string]bool{}
	for _, u := range users {
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		s.bus.publish(ringEntry{ev: team.Event{Kind: kind}, to: u}, ev)
	}
}

// closeAudience is who hears that an ask closed: the owner and, when they
// saw it, the reviewers.
func closeAudience(a hubstore.Ask) []string {
	users := []string{a.FromUser}
	if a.Visible {
		users = append(users, a.Reviewers...)
	}
	return users
}

func closeKind(state string) string {
	switch state {
	case team.AskConfirmed:
		return team.EventAskConfirmed
	case team.AskExpired:
		return team.EventAskExpired
	case team.AskCancelled:
		return team.EventAskCancelled
	}
	return team.EventAskRejected
}

// ---- ask ----

func (s *Server) ask(ctx context.Context, c caller, a team.AskArgs) (team.AskResult, error) {
	b, m, err := s.member(c)
	if err != nil {
		return team.AskResult{}, err
	}
	bad := func(format string, args ...any) (team.AskResult, error) {
		return team.AskResult{}, proto.Errorf(proto.CodeInvalid, "ask: "+format, args...)
	}
	if !validGID(a.GID) {
		return bad("gid must be 1..%d printable bytes without spaces", team.MaxGIDLen)
	}
	if prev, ok, err := s.askByGID(ctx, c.user, a.GID); err != nil {
		return team.AskResult{}, err
	} else if ok {
		return askResult(prev), nil
	}
	if !m.CanAct() {
		return team.AskResult{}, proto.Errorf(proto.CodeForbidden, "ask: an %s cannot ask", m.Role)
	}
	s.ch.mu.Lock()
	s.ch.init()
	j := s.ch.get(c.user, a.From)
	joined, hasCap := j != nil, j != nil && j.has(team.CapAsk)
	s.ch.mu.Unlock()
	if !joined {
		return team.AskResult{}, proto.Errorf(proto.CodeForbidden, "ask: session %q of %s is not joined to a channel", a.From, c.user)
	}
	if !hasCap {
		return team.AskResult{}, proto.Errorf(proto.CodeForbidden, "ask: session %s lacks cap ask", a.From)
	}
	if err := team.CheckAskArgs(a.Question, a.Options, a.Task, b.Policy.EffectiveMaxMsgBytes()); err != nil {
		return bad("%v", err)
	}
	to, err := team.ParseTarget(s.team, a.To)
	if err != nil {
		return bad("%v", err)
	}
	var reviewers []string
	switch to.Kind {
	case team.AddrUser:
		r, ok := b.MemberByUser(to.User)
		switch {
		case !ok || r.Expired(s.now()):
			return team.AskResult{}, proto.Errorf(proto.CodeNotFound, "ask: no member @%s", to.User)
		case to.User == c.user:
			return bad("no other reviewer: you cannot review your own agent's ask (use a local agentd ask)")
		case !r.CanAct() || len(r.Devices) == 0:
			return bad("@%s cannot review asks (no device or observer role)", to.User)
		}
		reviewers = []string{to.User}
	case team.AddrArea:
		for _, u := range b.ReviewersForArea(to.Area, c.user) {
			if r, ok := b.MemberByUser(u); ok && !r.Expired(s.now()) {
				reviewers = append(reviewers, u)
			}
		}
		if len(reviewers) == 0 {
			return bad("no other reviewer for area %s (the asking agent's owner never reviews)", to.Area)
		}
	default:
		return bad("to must be @user or area:<area>")
	}
	now := s.now()
	// Rate limits (§10): per agent 10/h, per reviewer 20/day from one owner;
	// reviewers over their limit are left out, none left = busy.
	if n, err := s.store.CountAgentAsks(ctx, c.user, a.From, now.Add(-time.Hour)); err != nil {
		return team.AskResult{}, err
	} else if n >= team.AsksPerAgentHour {
		return team.AskResult{}, proto.Errorf(proto.CodeBusy, "ask: rate limit (%d asks per hour per agent)", team.AsksPerAgentHour)
	}
	var keep []string
	for _, r := range reviewers {
		n, err := s.store.CountReviewerAsks(ctx, c.user, r, now.Add(-24*time.Hour))
		if err != nil {
			return team.AskResult{}, err
		}
		if n < team.AsksPerReviewerDay {
			keep = append(keep, r)
		}
	}
	if len(keep) == 0 {
		return team.AskResult{}, proto.Errorf(proto.CodeBusy, "ask: rate limit (%d asks per day to one reviewer from one owner)", team.AsksPerReviewerDay)
	}
	created := team.FormatTime(now)
	expires := team.FormatTime(now.Add(b.Policy.EffectiveAskTTL()))
	id := "a" + randomHex(8)
	st := team.AskStatement{Team: s.team, Ask: id, From: c.user + "/" + a.From, To: to.Target(), Question: a.Question,
		Options: a.Options, Task: a.Task, Created: created}
	qh, err := st.QHash()
	if err != nil {
		return bad("%v", err)
	}
	state := team.AskPendingReviewer
	if b.Policy.EffectiveAskOutbound() == team.AskOutboundOwnerFirst {
		state = team.AskPendingOwnerPre
	}
	row := hubstore.Ask{ID: id, FromUser: c.user, FromSession: a.From, GID: a.GID, Target: st.To, Question: a.Question,
		Options: a.Options, Task: a.Task, Created: created, Expires: expires, QHash: qh, Reviewers: keep, State: state,
		Visible: state == team.AskPendingReviewer}
	stored, dup, err := s.store.AddAsk(ctx, row)
	if err != nil {
		return team.AskResult{}, err
	}
	if dup {
		return askResult(stored), nil
	}
	s.auditf("ask", map[string]any{"user": c.user, "host": c.host, "from": a.From, "to": st.To, "ask": id, "gid": a.GID,
		"qhash": qh, "reviewers": keep, "state": state})
	if state == team.AskPendingReviewer {
		s.askEvent(team.EventAskCreated, stored, keep...)
	} else {
		s.askEvent(team.EventAskCreated, stored, c.user)
	}
	return askResult(stored), nil
}

func askResult(a hubstore.Ask) team.AskResult {
	return team.AskResult{Ask: a.ID, QHash: a.QHash, Reviewers: a.Reviewers, State: a.State, Expires: a.Expires}
}

func (s *Server) askByGID(ctx context.Context, user, gid string) (hubstore.Ask, bool, error) {
	// AddAsk dedupes atomically; this lookup only answers a repeat early.
	a, err := s.store.AskByGID(ctx, user, gid)
	if errors.Is(err, hubstore.ErrNotFound) {
		return hubstore.Ask{}, false, nil
	}
	return a, err == nil, err
}

// loadOpen returns the ask, expiring it first when its time is up.
func (s *Server) loadOpen(ctx context.Context, op, id string) (hubstore.Ask, error) {
	a, err := s.store.GetAsk(ctx, id)
	if errors.Is(err, hubstore.ErrNotFound) {
		return a, proto.Errorf(proto.CodeNotFound, "%s: no ask %q", op, id)
	}
	if err != nil {
		return a, err
	}
	if team.AskOpen(a.State) && team.FormatTime(s.now()) >= a.Expires {
		s.expireAsk(ctx, a)
		return a, proto.Errorf(proto.CodeConflict, "%s: ask %s has expired", op, id)
	}
	return a, nil
}

func storeErr(op string, err error) error {
	if errors.Is(err, hubstore.ErrConflict) {
		return proto.Errorf(proto.CodeConflict, "%s: the ask changed meanwhile", op)
	}
	return err
}

// ---- ask_answer ----

func (s *Server) askAnswer(ctx context.Context, c caller, a team.AskAnswerArgs) (team.AskStateResult, error) {
	const op = team.OpAskAnswer
	b, _, err := s.member(c)
	if err != nil {
		return team.AskStateResult{}, err
	}
	row, err := s.loadOpen(ctx, op, a.Ask)
	if err != nil {
		return team.AskStateResult{}, err
	}
	if !slices.Contains(row.Reviewers, c.user) || !row.Visible {
		return team.AskStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: %s is not a reviewer of ask %s", op, c.user, a.Ask)
	}
	if row.State != team.AskPendingReviewer {
		return team.AskStateResult{}, proto.Errorf(proto.CodeConflict, "%s: ask %s is %s, not waiting for a review", op, a.Ask, row.State)
	}
	if len(a.Text) > b.Policy.EffectiveMaxMsgBytes() {
		return team.AskStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: text longer than %d bytes", op, b.Policy.EffectiveMaxMsgBytes())
	}
	if a.Review.Reviewer != c.user {
		return team.AskStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: the review is signed for %q, not for the caller", op, a.Review.Reviewer)
	}
	info := s.askInfo(row)
	if err := team.CheckReview(&info, a.Review, a.Text, b, s.now()); err != nil {
		s.auditf("ask_refused", map[string]any{"op": op, "user": c.user, "host": c.host, "ask": a.Ask, "kid": a.Review.KID})
		return team.AskStateResult{}, proto.WithCode(proto.CodeForbidden, err)
	}
	rj, _ := json.Marshal(a.Review)
	up, err := s.store.UpdateAsk(ctx, a.Ask, team.AskPendingReviewer, hubstore.AskUpdate{State: team.AskPendingOwner,
		Review: string(rj), ReviewText: a.Text})
	if err != nil {
		return team.AskStateResult{}, storeErr(op, err)
	}
	s.auditf("ask_answer", map[string]any{"user": c.user, "host": c.host, "ask": a.Ask, "kid": a.Review.KID,
		"decision": a.Review.Decision, "text": a.Review.Text})
	s.askEvent(team.EventAskAnswered, up, up.FromUser)
	return team.AskStateResult{Ask: up.ID, State: up.State}, nil
}

// ---- ask_confirm ----

func (s *Server) askConfirm(ctx context.Context, c caller, a team.AskConfirmArgs) (team.AskStateResult, error) {
	const op = team.OpAskConfirm
	b, _, err := s.member(c)
	if err != nil {
		return team.AskStateResult{}, err
	}
	row, err := s.loadOpen(ctx, op, a.Ask)
	if err != nil {
		return team.AskStateResult{}, err
	}
	if row.FromUser != c.user {
		return team.AskStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: only the asking agent's owner confirms", op)
	}
	if len(a.Text) > b.Policy.EffectiveMaxMsgBytes() {
		return team.AskStateResult{}, proto.Errorf(proto.CodeInvalid, "%s: text longer than %d bytes", op, b.Policy.EffectiveMaxMsgBytes())
	}
	info := s.askInfo(row)
	refused := func(err error) (team.AskStateResult, error) {
		s.auditf("ask_refused", map[string]any{"op": op, "user": c.user, "host": c.host, "ask": a.Ask, "kid": a.Confirm.KID})
		return team.AskStateResult{}, proto.WithCode(proto.CodeForbidden, err)
	}
	cj, _ := json.Marshal(a.Confirm)
	var up hubstore.Ask
	switch row.State {
	case team.AskPendingOwnerPre:
		if err := team.CheckConfirm(&info, a.Confirm, a.Text, nil, b, s.now()); err != nil {
			return refused(err)
		}
		next := team.AskPendingReviewer
		if a.Confirm.Decision == team.DecisionReject {
			next = team.AskRejected
		}
		up, err = s.store.UpdateAsk(ctx, a.Ask, row.State, hubstore.AskUpdate{State: next, Visible: next == team.AskPendingReviewer,
			Pre: string(cj), PreText: a.Text})
		if err != nil {
			return team.AskStateResult{}, storeErr(op, err)
		}
		if next == team.AskPendingReviewer {
			s.askEvent(team.EventAskCreated, up, up.Reviewers...)
		} else {
			s.askEvent(closeKind(next), up, closeAudience(up)...)
		}
	case team.AskPendingOwner:
		if info.Review == nil {
			return team.AskStateResult{}, proto.Errorf(proto.CodeInternal, "%s: stored review unreadable", op)
		}
		if err := team.CheckConfirm(&info, a.Confirm, a.Text, info.Review, b, s.now()); err != nil {
			return refused(err)
		}
		next := team.AskConfirmed
		if a.Confirm.Decision == team.DecisionReject {
			next = team.AskRejected
		}
		up, err = s.store.UpdateAsk(ctx, a.Ask, row.State, hubstore.AskUpdate{State: next, Confirm: string(cj), ConfirmText: a.Text})
		if err != nil {
			return team.AskStateResult{}, storeErr(op, err)
		}
		s.askEvent(closeKind(next), up, closeAudience(up)...)
	default:
		return team.AskStateResult{}, proto.Errorf(proto.CodeConflict, "%s: ask %s is %s, nothing to confirm", op, a.Ask, row.State)
	}
	s.auditf("ask_confirm", map[string]any{"user": c.user, "host": c.host, "ask": a.Ask, "kid": a.Confirm.KID,
		"decision": a.Confirm.Decision, "pre": a.Confirm.IsPre(), "text": a.Confirm.Text, "state": up.State})
	return team.AskStateResult{Ask: up.ID, State: up.State}, nil
}

// ---- ask_cancel ----

func (s *Server) askCancel(ctx context.Context, c caller, a team.AskCancelArgs) (team.AskStateResult, error) {
	const op = team.OpAskCancel
	if _, _, err := s.member(c); err != nil {
		return team.AskStateResult{}, err
	}
	row, err := s.loadOpen(ctx, op, a.Ask)
	if err != nil {
		return team.AskStateResult{}, err
	}
	if row.FromUser != c.user {
		return team.AskStateResult{}, proto.Errorf(proto.CodeForbidden, "%s: only the asking agent's owner cancels", op)
	}
	if !team.AskOpen(row.State) {
		return team.AskStateResult{}, proto.Errorf(proto.CodeConflict, "%s: ask %s is already %s", op, a.Ask, row.State)
	}
	up, err := s.closeAsk(ctx, row, team.AskCancelled, "owner")
	if err != nil {
		return team.AskStateResult{}, storeErr(op, err)
	}
	return team.AskStateResult{Ask: up.ID, State: up.State}, nil
}

// closeAsk moves an open ask to cancelled or expired and tells the audience.
func (s *Server) closeAsk(ctx context.Context, a hubstore.Ask, state, reason string) (hubstore.Ask, error) {
	up, err := s.store.UpdateAsk(ctx, a.ID, a.State, hubstore.AskUpdate{State: state})
	if err != nil {
		return up, err
	}
	s.auditf("ask_"+state, map[string]any{"ask": a.ID, "user": a.FromUser, "from": a.FromSession, "reason": reason})
	s.askEvent(closeKind(state), up, closeAudience(up)...)
	return up, nil
}

func (s *Server) expireAsk(ctx context.Context, a hubstore.Ask) {
	if _, err := s.closeAsk(ctx, a, team.AskExpired, "ttl"); err != nil && !errors.Is(err, hubstore.ErrConflict) {
		s.log.Error("hub: expire ask", "ask", a.ID, "err", err)
	}
}

// ---- asks ----

func (s *Server) asks(ctx context.Context, c caller, a team.AsksArgs) (team.AsksResult, error) {
	if _, _, err := s.member(c); err != nil {
		return team.AsksResult{}, err
	}
	f := hubstore.AskFilter{ID: a.Ask}
	if a.State != "" {
		f.States = []string{a.State}
	}
	switch a.Role {
	case team.AskRoleReviewer:
		f.Reviewer = c.user
	case team.AskRoleOwner, team.AskRoleAgent:
		f.FromUser, f.FromSession = c.user, a.Session
	default:
		return team.AsksResult{}, proto.Errorf(proto.CodeInvalid, "asks: role must be reviewer, owner or agent")
	}
	rows, err := s.store.Asks(ctx, f)
	if err != nil {
		return team.AsksResult{}, err
	}
	out := team.AsksResult{Asks: make([]team.AskInfo, 0, len(rows))}
	for _, r := range rows {
		info := s.askInfo(r)
		if a.Role == team.AskRoleReviewer {
			// The owner's instructions to their own agent are not the
			// reviewers' business (pinned by implementation).
			info.ConfirmText, info.PreText = "", ""
		}
		out.Asks = append(out.Asks, info)
	}
	return out, nil
}

// ---- lifecycle: sessions and members gone, expiry, retention ----

// asksSessionGone cancels the open asks of an agent session that left the
// team (full leave, or its join pruned by a roster).
func (s *Server) asksSessionGone(ctx context.Context, user, session string) {
	rows, err := s.store.Asks(ctx, hubstore.AskFilter{FromUser: user, FromSession: session, States: askOpenStates})
	if err != nil {
		s.log.Error("hub: asks of a session that left", "err", err)
		return
	}
	for _, r := range rows {
		if _, err := s.closeAsk(ctx, r, team.AskCancelled, "session left"); err != nil && !errors.Is(err, hubstore.ErrConflict) {
			s.log.Error("hub: cancel ask", "ask", r.ID, "err", err)
		}
	}
}

// asksRoster applies a new roster: open asks of removed owners are
// cancelled, and so are open asks none of whose reviewers is still a member.
func (s *Server) asksRoster(ctx context.Context, b *team.RosterBody) {
	rows, err := s.store.Asks(ctx, hubstore.AskFilter{States: askOpenStates, Limit: 100000})
	if err != nil {
		s.log.Error("hub: open asks", "err", err)
		return
	}
	for _, r := range rows {
		reason := ""
		if _, ok := b.MemberByUser(r.FromUser); !ok {
			reason = "owner removed"
		} else if !slices.ContainsFunc(r.Reviewers, func(u string) bool { _, ok := b.MemberByUser(u); return ok }) {
			reason = "no reviewer left"
		}
		if reason == "" {
			continue
		}
		if _, err := s.closeAsk(ctx, r, team.AskCancelled, reason); err != nil && !errors.Is(err, hubstore.ErrConflict) {
			s.log.Error("hub: cancel ask", "ask", r.ID, "err", err)
		}
	}
}

// ExpireAsks closes every open ask whose expires has passed (the sweep runs
// it every 30 s).
func (s *Server) ExpireAsks(ctx context.Context) error {
	due, err := s.store.DueAsks(ctx, askOpenStates, team.FormatTime(s.now()))
	if err != nil {
		return err
	}
	for _, a := range due {
		s.expireAsk(ctx, a)
	}
	return nil
}

// PurgeAsks deletes closed asks older than the policy retention.
func (s *Server) PurgeAsks(ctx context.Context) error {
	ret := team.DefaultRetention
	if b := s.head(); b != nil {
		ret = b.Policy.EffectiveRetention()
	}
	n, err := s.store.PurgeAsks(ctx, askClosedStates, s.now().Add(-ret))
	if n > 0 {
		s.log.Info("hub: retention purge", "asks", n)
	}
	return err
}

func (s *Server) askLoop(ctx context.Context) {
	if !s.track() {
		return
	}
	defer s.wg.Done()
	t := time.NewTicker(askSweepInterval)
	defer t.Stop()
	lastPurge := time.Time{}
	for {
		if err := s.ExpireAsks(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.log.Error("hub: ask expiry sweep", "err", err)
		}
		if time.Since(lastPurge) >= askPurgeEvery {
			lastPurge = time.Now()
			if err := s.PurgeAsks(ctx); err != nil && !errors.Is(err, context.Canceled) {
				s.log.Error("hub: ask retention purge", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
