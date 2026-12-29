package watch

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

// Op serves op watch for the caller the daemon resolved. A session acts only
// on its own subscriptions and proposals; a human on all.
func (e *Engine) Op(ctx context.Context, q proto.WatchLinkOpArgs) (proto.WatchResult, error) {
	a := q.Args
	switch a.Action {
	case proto.WatchStatus:
		return proto.WatchResult{Version: e.o.Version, Webhook: e.hookBase()}, nil
	case proto.WatchExts:
		return proto.WatchResult{Exts: listExts()}, nil
	case proto.WatchSources, proto.WatchSourceShow:
		return e.listSources(q)
	case proto.WatchSourceAdd:
		return e.sourceAdd(q)
	case proto.WatchSourceApprove, proto.WatchSourceReject:
		if q.Session {
			return proto.WatchResult{}, proto.Errorf(proto.CodeForbidden, "watch: only the user approves sources")
		}
		return e.sourceDecide(a.Source, a.Hash, a.Action == proto.WatchSourceApprove)
	case proto.WatchSourceRm:
		return e.sourceRm(q)
	case proto.WatchAdd:
		return e.subAdd(q)
	case proto.WatchLs:
		return e.subLs(q)
	case proto.WatchPause, proto.WatchResume, proto.WatchRenew, proto.WatchRm:
		return e.subChange(q)
	case proto.WatchTest:
		return e.test(ctx, a)
	}
	return proto.WatchResult{}, proto.Errorf(proto.CodeInvalid, "watch: unknown action %q", a.Action)
}

func (e *Engine) sourceInfo(s *source, script bool) proto.WatchSourceInfo {
	r := e.runtimeOf(s.Name)
	i := proto.WatchSourceInfo{Name: s.Name, ProposedBy: s.ProposedBy, Update: s.Active != nil && s.Proposed != nil,
		Running: e.run[s.Name] != nil, Down: s.Down, LastError: r.lastErr, LastRun: r.lastRun, Events: r.events}
	switch {
	case s.Active != nil:
		i.State, i.Def = "approved", *s.Active
	case s.Proposed != nil:
		i.State, i.Def = "pending", *s.Proposed
	}
	if script && s.Proposed != nil {
		i.Def = *s.Proposed // show what is waiting for the decision
	}
	if s.Rejected && s.Active == nil && s.Proposed == nil {
		i.State = "rejected"
	}
	i.Hash = defHash(i.Def)
	if s.Proposed != nil && s.QID > 0 {
		i.QuestionID = s.QID
	}
	if !script {
		i.Def.Script = ""
	}
	for _, x := range e.subs {
		if x.Source == s.Name && !x.Ended {
			i.Subs++
		}
	}
	return i
}

func (e *Engine) listSources(q proto.WatchLinkOpArgs) (proto.WatchResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if q.Args.Action == proto.WatchSourceShow {
		s := e.sources[q.Args.Source]
		if s == nil {
			return proto.WatchResult{}, noSource(q.Args.Source)
		}
		i := e.sourceInfo(s, true)
		if by := s.ProposedBy; i.Def.Type != "" {
			i.Review = describe(s.Name, by, i.Def, 0)
		}
		if s.Active != nil && s.Active.Type == proto.WatchTypeWebhook {
			if i.HookURL = e.hookBase(); i.HookURL != "" {
				i.HookURL += "/hook/" + s.Name
			}
			if !q.Session {
				i.HookToken = s.Token
			}
		}
		return proto.WatchResult{Sources: []proto.WatchSourceInfo{i}}, nil
	}
	b := e.sourceInfo(&source{Name: AgentdSource, Active: &proto.WatchSourceDef{Type: AgentdSource}}, false)
	out := []proto.WatchSourceInfo{b}
	for _, s := range e.sources {
		out = append(out, e.sourceInfo(s, false))
	}
	sort.Slice(out[1:], func(i, j int) bool { return out[1+i].Name < out[1+j].Name })
	return proto.WatchResult{Sources: out}, nil
}

func noSource(n string) error {
	return proto.Errorf(proto.CodeNotFound, "watch: no source %q (agentd watch sources)", n)
}

// propose records def as waiting for the human. Call with mu held.
func (e *Engine) propose(s *source, def proto.WatchSourceDef, by string) {
	s.Proposed, s.ProposedBy, s.Rejected = &def, by, false
	s.QGID, s.QID = fmt.Sprintf("s-%s-%s-%d", s.Name, defHash(def), e.o.now().UnixNano()), 0
	e.saveSource(s)
}

func (e *Engine) sourceAdd(q proto.WatchLinkOpArgs) (proto.WatchResult, error) {
	name := q.Args.Source
	if !nameRe.MatchString(name) || name == AgentdSource {
		return proto.WatchResult{}, proto.Errorf(proto.CodeInvalid, "watch: bad source name %q (letters, digits, . _ -; not %q)", name, AgentdSource)
	}
	if q.Args.Def == nil {
		return proto.WatchResult{}, proto.Errorf(proto.CodeInvalid, "watch: source_add needs def")
	}
	def, err := normalize(*q.Args.Def)
	if err != nil {
		return proto.WatchResult{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.sources[name]
	if s == nil {
		if len(e.sources) >= MaxSources {
			return proto.WatchResult{}, proto.Errorf(proto.CodeBusy, "watch: at most %d sources", MaxSources)
		}
		s = &source{Name: name}
		e.sources[name] = s
	} else if q.Session && s.ProposedBy != q.Caller {
		return proto.WatchResult{}, proto.Errorf(proto.CodeExists, "watch: source %q belongs to %s; use another name", name, s.ProposedBy)
	}
	if s.Active != nil && defHash(*s.Active) == defHash(def) {
		return proto.WatchResult{Sources: []proto.WatchSourceInfo{e.sourceInfo(s, false)}, Note: "already approved, nothing changed"}, nil
	}
	if s.Proposed != nil && q.Session && defHash(*s.Proposed) == defHash(def) {
		return proto.WatchResult{Sources: []proto.WatchSourceInfo{e.sourceInfo(s, false)}, Note: "already waiting for the user's approval"}, nil
	}
	e.closeQuestion(s.QID, "(la propuesta cambió)")
	note := "waiting for the user's approval; subscribe now and it starts when approved"
	if q.Session {
		e.propose(s, def, q.Caller)
	} else {
		s.ProposedBy = q.Caller
		s.Proposed = &def
		e.approve(s)
		note = "approved"
	}
	if def.Type == proto.WatchTypeWebhook {
		if e.o.Hooks == nil {
			note += "; the webhook listener is OFF: the user sets webhook = \"127.0.0.1:7479\" under [watch] in config.toml and restarts agentd-watch"
		} else {
			note += "; address and secret for the user: agentd watch source show " + name
		}
	}
	e.wake()
	return proto.WatchResult{Sources: []proto.WatchSourceInfo{e.sourceInfo(s, false)}, Note: note}, nil
}

// approve makes the proposal active with a fresh cursor. Call with mu held.
func (e *Engine) approve(s *source) {
	s.Active, s.Proposed, s.Rejected = s.Proposed, nil, false
	s.cursor, s.Down, s.QGID, s.QID = cursor{}, false, "", 0
	if s.Active.Type == proto.WatchTypeWebhook && s.Token == "" {
		var b [24]byte
		_, _ = rand.Read(b[:])
		s.Token = hex.EncodeToString(b[:])
	}
	delete(e.rt, s.Name)
	e.saveSource(s)
	e.o.Log.Info("source approved", "source", s.Name, "hash", defHash(*s.Active))
	e.reconcile()
}

func (e *Engine) reject(s *source) {
	s.Proposed, s.Rejected, s.QGID, s.QID = nil, s.Active == nil, "", 0
	e.saveSource(s)
	e.o.Log.Info("source rejected", "source", s.Name)
	e.tell(s, fmt.Sprintf("the user rejected source %s", s.Name))
}

// tell gives the decision on a source to its subscribers and, when it has
// no subscription to it, to the session that proposed it. Call with mu held.
func (e *Engine) tell(s *source, text string) {
	e.noteSubs(s.Name, text)
	for _, x := range e.subs {
		if x.Source == s.Name && x.Session == s.ProposedBy && !x.Ended {
			return
		}
	}
	d := e.d
	if d == nil || s.ProposedBy == "" || strings.HasPrefix(s.ProposedBy, "human:") {
		return
	}
	msg := proto.WatchDeliver{To: s.ProposedBy, Source: s.Name, GID: fmt.Sprintf("%s-t%d", e.inst, e.o.now().UnixNano()), Subject: text, Body: text}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = d.Deliver(ctx, msg)
	}()
}

// closeQuestion answers an open question quietly, in the background.
func (e *Engine) closeQuestion(id int64, text string) {
	d := e.d
	if id <= 0 || d == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = d.CloseQuestion(ctx, proto.WatchClose{ID: id, Text: text})
	}()
}

func (e *Engine) sourceDecide(name, sum string, ok bool) (proto.WatchResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.sources[name]
	if s == nil {
		return proto.WatchResult{}, noSource(name)
	}
	if s.Proposed != nil && sum != "" && sum != defHash(*s.Proposed) {
		return proto.WatchResult{}, proto.Errorf(proto.CodeConflict, "watch: the proposal of source %q changed; look at it again", name)
	}
	if s.Proposed == nil {
		return proto.WatchResult{}, proto.Errorf(proto.CodeConflict, "watch: source %q has nothing waiting for approval", name)
	}
	if ok {
		e.closeQuestion(s.QID, "(aprobada)")
		e.approve(s)
		e.tell(s, fmt.Sprintf("the user approved source %s", s.Name))
	} else {
		e.closeQuestion(s.QID, "(rechazada)")
		e.reject(s)
	}
	return proto.WatchResult{Sources: []proto.WatchSourceInfo{e.sourceInfo(s, false)}}, nil
}

func (e *Engine) sourceRm(q proto.WatchLinkOpArgs) (proto.WatchResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.sources[q.Args.Source]
	if s == nil {
		return proto.WatchResult{}, noSource(q.Args.Source)
	}
	if q.Session {
		if s.ProposedBy != q.Caller {
			return proto.WatchResult{}, proto.Errorf(proto.CodeForbidden, "watch: source %q belongs to %s", s.Name, s.ProposedBy)
		}
		for _, x := range e.subs {
			if x.Source == s.Name && x.Session != q.Caller && !x.Ended {
				return proto.WatchResult{}, proto.Errorf(proto.CodeConflict, "watch: %s also uses source %q", x.Session, s.Name)
			}
		}
	}
	e.closeQuestion(s.QID, "(fuente retirada)")
	for _, x := range e.subs {
		if x.Source == s.Name && !x.Ended {
			x.Ended = true
			if x.Session != q.Caller {
				x.Notes = append(x.Notes, fmt.Sprintf("source %s was removed, and your subscription %s with it", s.Name, x.ID))
			}
			e.saveSub(x)
		}
	}
	delete(e.sources, s.Name)
	delete(e.rt, s.Name)
	if err := e.st.del("source", s.Name); err != nil {
		return proto.WatchResult{}, err
	}
	e.reconcile()
	e.wake()
	return proto.WatchResult{Note: "removed"}, nil
}

// ---- subscriptions ----

func (e *Engine) subInfo(s *sub) proto.WatchSubInfo {
	i := s.WatchSubInfo
	i.Unread, i.Oldest = s.unread()
	if src := e.sources[s.Source]; i.State == "active" && s.Source != AgentdSource {
		switch {
		case src == nil:
		case src.Active == nil && src.Proposed != nil:
			i.Reason = "waiting for the user to approve the source"
		case src.Active == nil:
			i.Reason = "the user rejected the source"
		case src.Down:
			i.Reason = "source down"
		}
	}
	return i
}

func (e *Engine) subAdd(q proto.WatchLinkOpArgs) (proto.WatchResult, error) {
	a, no := q.Args, proto.WatchResult{}
	sess := a.Session
	if q.Session {
		if sess != "" && sess != q.Caller {
			return no, proto.Errorf(proto.CodeForbidden, "watch: a session subscribes only itself")
		}
		sess = q.Caller
	}
	if sess == "" || strings.HasPrefix(sess, "human:") {
		return no, proto.Errorf(proto.CodeInvalid, "watch: name the session to subscribe (--session)")
	}
	f, err := compile(a.Match, a.Exclude, a.Where)
	if err != nil {
		return no, err
	}
	batch, hour, ttl := a.BatchSec, a.MaxPerHour, time.Duration(a.TTLSec)*time.Second
	if batch == 0 {
		batch = int(DefaultBatch / time.Second)
	}
	if hour == 0 {
		hour = DefaultPerHour
	}
	if ttl == 0 {
		ttl = DefaultTTL
	}
	if batch < 1 || batch > 86400 || hour < 1 || hour > 60 || ttl < time.Minute || ttl > MaxTTL {
		return no, proto.Errorf(proto.CodeInvalid, "watch: batch 1s..24h, max 1..60 per hour, ttl 1m..90d")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if a.Source != AgentdSource {
		if s := e.sources[a.Source]; s == nil {
			return no, noSource(a.Source)
		} else if s.Active == nil && s.Proposed == nil {
			return no, proto.Errorf(proto.CodeConflict, "watch: the user rejected source %q", a.Source)
		}
	}
	n := 0
	for _, s := range e.subs {
		if s.Session == sess && !s.Ended {
			n++
		}
	}
	if n >= MaxSubsPerSess {
		return no, proto.Errorf(proto.CodeBusy, "watch: %s already has %d subscriptions", sess, n)
	}
	e.nextSub++
	if err := e.st.put("meta", "next_sub", e.nextSub); err != nil {
		return no, err
	}
	now := e.o.now()
	s := &sub{CreatedAt: now, f: f, WatchSubInfo: proto.WatchSubInfo{ID: fmt.Sprintf("w%d", e.nextSub), Session: sess, Source: a.Source,
		Match: a.Match, Exclude: a.Exclude, Where: a.Where, BatchSec: batch, MaxPerHour: hour, Once: a.Once, State: "active", ExpiresAt: now.Add(ttl)}}
	if err := e.st.put("sub", s.ID, s); err != nil {
		return no, err
	}
	e.subs[s.ID] = s
	e.reconcile()
	return proto.WatchResult{Subs: []proto.WatchSubInfo{e.subInfo(s)},
		Note: "do not poll this source any more: a message arrives when it matches"}, nil
}

func (e *Engine) subLs(q proto.WatchLinkOpArgs) (proto.WatchResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	res := proto.WatchResult{Subs: []proto.WatchSubInfo{}}
	for _, s := range e.subs {
		if s.Ended || q.Session && s.Session != q.Caller || q.Args.Session != "" && q.Args.Session != s.Session {
			continue
		}
		res.Subs = append(res.Subs, e.subInfo(s))
	}
	sort.Slice(res.Subs, func(i, j int) bool { return e.subs[res.Subs[i].ID].CreatedAt.Before(e.subs[res.Subs[j].ID].CreatedAt) })
	return res, nil
}

func (e *Engine) subChange(q proto.WatchLinkOpArgs) (proto.WatchResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.subs[q.Args.ID]
	if s == nil || s.Ended || q.Session && s.Session != q.Caller {
		return proto.WatchResult{}, proto.Errorf(proto.CodeNotFound, "watch: no subscription %q (agentd watch ls)", q.Args.ID)
	}
	switch q.Args.Action {
	case proto.WatchPause:
		s.State, s.Reason = "paused", "by "+q.Caller
	case proto.WatchResume:
		if s.State == "paused" {
			e.resume(s)
		}
	case proto.WatchRenew:
		ttl := time.Duration(q.Args.TTLSec) * time.Second
		if ttl == 0 {
			ttl = DefaultTTL
		}
		if ttl < time.Minute || ttl > MaxTTL {
			return proto.WatchResult{}, proto.Errorf(proto.CodeInvalid, "watch: ttl 1m..90d")
		}
		s.ExpiresAt = e.o.now().Add(ttl)
	case proto.WatchRm:
		e.closeQuestion(s.QID, "(suscripción retirada)")
		e.drop(s)
		return proto.WatchResult{Note: "removed"}, nil
	}
	e.saveSub(s)
	e.reconcile()
	return proto.WatchResult{Subs: []proto.WatchSubInfo{e.subInfo(s)}}, nil
}

// resume starts afresh: what piled up unread before the pause is not counted
// again (the notices already stored stay in the mailbox).
func (e *Engine) resume(s *sub) {
	s.State, s.Reason = "active", ""
	s.Sent, s.Pending, s.Dropped, s.Inflight, s.QGID, s.QID = nil, nil, 0, nil, "", 0
}

// test runs a filter over the events already read (or, for a command that
// was not read yet, over one run of it now).
func (e *Engine) test(ctx context.Context, a proto.WatchArgs) (proto.WatchResult, error) {
	f, err := compile(a.Match, a.Exclude, a.Where)
	if err != nil {
		return proto.WatchResult{}, err
	}
	e.mu.Lock()
	src := e.sources[a.Source]
	evs := append([]Event{}, e.runtimeOf(a.Source).ring...)
	e.mu.Unlock()
	note := "over the last events read"
	if a.Source != AgentdSource {
		if src == nil {
			return proto.WatchResult{}, noSource(a.Source)
		}
		e.mu.Lock()
		var def proto.WatchSourceDef
		ok := src.Active != nil
		if ok {
			def = *src.Active
		}
		e.mu.Unlock()
		if !ok {
			return proto.WatchResult{}, proto.Errorf(proto.CodeNotReady, "watch: source %q is not approved yet", a.Source)
		}
		if len(evs) == 0 && !def.Stream && def.Type != proto.WatchTypeWebhook && def.Emit != proto.WatchEmitExit && def.Emit != proto.WatchEmitStatus {
			if !sameFiles(hashFiles(def), def.Files) {
				return proto.WatchResult{}, proto.Errorf(proto.CodeConflict, "watch: a file of source %q changed since it was approved", a.Source)
			}
			script, err := e.writeScript(def)
			if err != nil {
				return proto.WatchResult{}, err
			}
			def.TimeoutSec = min(def.TimeoutSec, 20)
			if evs, _, err = e.fetch(ctx, a.Source, def, script, cursor{Primed: true}); err != nil {
				return proto.WatchResult{}, proto.Errorf(proto.CodeInternal, "watch: %v", err)
			}
			note = "over one run made now"
		}
	}
	res := proto.WatchResult{Seen: len(evs), Note: note}
	for _, ev := range evs {
		if f.ok(ev) {
			res.Matched++
			if len(res.Samples) < 10 {
				res.Samples = append(res.Samples, clip(ev.line(), 300))
			}
		}
	}
	return res, nil
}

// Answer applies the human's reply to a question (approval or backlog). It
// returns a warning ("" = applied).
func (e *Engine) Answer(ctx context.Context, a proto.WatchAnswer) (string, error) {
	ans := strings.ToLower(strings.TrimSpace(a.Body))
	e.mu.Lock()
	for _, s := range e.sources {
		if s.QGID != a.GID || s.Proposed == nil {
			continue
		}
		if ans == strings.ToLower(ansApprove) && scriptCut(*s.Proposed) {
			s.QID = -1 // the question is closed, the proposal still waits
			e.saveSource(s)
			name := s.Name
			e.mu.Unlock()
			return "not approved: the question did not show the whole script. Review it in Suscripciones or with: agentd watch source approve " + name, nil
		}
		if ans == strings.ToLower(ansApprove) {
			e.approve(s)
			e.tell(s, fmt.Sprintf("the user approved source %s", s.Name))
		} else {
			e.reject(s)
		}
		e.mu.Unlock()
		return "", nil
	}
	var s *sub
	for _, x := range e.subs {
		if x.QGID == a.GID {
			s = x
		}
	}
	if s == nil {
		e.mu.Unlock()
		return "the question is no longer open: nothing was done", nil
	}
	s.QID = -1 // answered: asked again only after the agent catches up
	launch, d, name := false, e.d, s.Session
	switch ans {
	case strings.ToLower(ansLaunch):
		launch = true
	case strings.ToLower(ansPause):
		s.State, s.Reason = "paused", "by the user"
	case strings.ToLower(ansCancel):
		e.drop(s)
		e.mu.Unlock()
		return "", nil
	}
	e.saveSub(s)
	e.reconcile()
	e.mu.Unlock()
	if launch && d != nil {
		if msg, err := d.Launch(ctx, name); err != nil {
			return "could not start " + name + ": " + err.Error(), nil
		} else if msg != "" {
			return msg, nil
		}
	}
	return "", nil
}
