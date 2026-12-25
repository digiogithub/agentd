package daemon

// External sessions (AGENTS.md "External sessions", plan
// docs/plans/agentd/plans/external-sessions_plan.md): a process of this user
// that agentd did not start registers as a peer session (op
// external_register). It has a name and a token like a run session, no
// terminal and no child of ours: the daemon watches its pid (and start
// time, so a reused pid does not count) and removes the session when it
// ends. Mail is never delivered by the daemon: the process subscribes to
// mail.queued and fetches with inbox. Identity needs nothing new: the
// ancestry walk matches the registered pid (entry.pid) and the token sits
// in the spec's env like a run session's AGENTD_TOKEN.

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/screen"
	"github.com/digiogithub/agentd/internal/session"
)

// extPoll is how often the watcher checks that the process is still there.
var extPoll = time.Second

// External registration rate limit: extRateMax registers per extRateWindow.
const (
	extRateMax    = 10
	extRateWindow = time.Minute
)

// extSession is the registry part of an external session.
type extSession struct {
	name, cwd, harness, token string
	pid                       int
	pstart                    string // procStart(pid) at registration
	startedAt                 time.Time
	poll                      time.Duration // extPoll when registered

	done     chan struct{}
	doneOnce sync.Once

	mu       sync.Mutex
	status   screen.Status
	reason   string
	reported time.Time     // last external_status
	changed  chan struct{} // closed and replaced on every report
	exitCode int
	exited   bool
}

func (x *extSession) spec() session.Spec {
	cmd := []string{}
	if x.harness != "" {
		cmd = []string{x.harness}
	}
	return session.Spec{Name: x.name, Cwd: x.cwd, Cmd: cmd, Env: map[string]string{EnvToken: x.token, EnvID: x.name}}
}

func (x *extSession) state() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.exited {
		return session.StateExited
	}
	return session.StateRunning
}

func (x *extSession) exitResult() (int, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.exitCode, x.exited
}

// end marks the session exited with code (once) and wakes its watchers.
func (x *extSession) end(code int) {
	x.doneOnce.Do(func() {
		x.mu.Lock()
		x.exited, x.exitCode = true, code
		ch := x.changed
		x.changed = make(chan struct{})
		x.mu.Unlock()
		close(ch)
		close(x.done)
	})
}

// alive reports whether the registered process still runs (same pid, same
// start time).
func (x *extSession) alive() bool {
	st, err := procStart(x.pid)
	return err == nil && st == x.pstart
}

// watch ends the session when its process is gone.
func (x *extSession) watch() {
	t := time.NewTicker(x.poll)
	defer t.Stop()
	for {
		select {
		case <-x.done:
			return
		case <-t.C:
			if !x.alive() {
				x.end(-1)
				return
			}
		}
	}
}

// report sets the reported status (external_status).
func (x *extSession) report(st screen.Status, reason string) {
	x.mu.Lock()
	x.status, x.reason, x.reported = st, reason, time.Now()
	ch := x.changed
	x.changed = make(chan struct{})
	x.mu.Unlock()
	close(ch)
}

// snapshot is the status the view publishes.
func (x *extSession) snapshot() (st screen.Status, reason string, last time.Time, code *int, ch <-chan struct{}) {
	x.mu.Lock()
	defer x.mu.Unlock()
	st, reason, last, ch = x.status, x.reason, x.reported, x.changed
	if x.exited {
		c := x.exitCode
		st, code = screen.StatusExited, &c
	}
	return
}

// signal sends sig to the registered process if it is still the same one.
func (x *extSession) signal(sig os.Signal) error {
	if _, exited := x.exitResult(); exited || !x.alive() {
		return session.ErrExited
	}
	p, err := os.FindProcess(x.pid)
	if err != nil {
		return err
	}
	return p.Signal(sig)
}

// isAncestorOf reports whether anc is pid or one of its ancestors.
func isAncestorOf(anc, pid int) bool {
	for range maxAncestry {
		if pid == anc {
			return true
		}
		ppid, err := parentPID(pid)
		if err != nil || ppid <= 0 || ppid == pid {
			return false
		}
		pid = ppid
	}
	return false
}

// externalRegister answers op external_register.
func (s *Server) externalRegister(ctx context.Context, p peerInfo, who caller, a proto.ExternalRegisterArgs) (proto.ExternalRegisterResult, error) {
	if who.dev != nil || who.session {
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeForbidden,
			"external_register: only a process of this user outside agentd sessions may register (the caller is %s)", who.id)
	}
	if p.pid <= 0 {
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeForbidden, "external_register: the daemon cannot see the caller's pid")
	}
	if a.Pid <= 1 || !isAncestorOf(a.Pid, p.pid) {
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeForbidden,
			"external_register: pid %d is neither the calling process nor one of its ancestors", a.Pid)
	}
	// The daemon itself is never a session. An ancestor of the daemon is
	// allowed (the program that auto-started it is its parent): the ancestry
	// walk takes the nearest session, so processes inside run sessions keep
	// their own identity.
	if a.Pid == os.Getpid() {
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeInvalid, "external_register: pid %d is the daemon", a.Pid)
	}
	pstart, err := procStart(a.Pid)
	if err != nil {
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeInvalid, "external_register: pid %d: %v", a.Pid, err)
	}
	if a.Cwd != "" && !filepath.IsAbs(a.Cwd) {
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeInvalid, "external_register: cwd must be absolute")
	}
	if a.Harness != "" && config.ValidName(a.Harness) != nil {
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeInvalid, "external_register: invalid harness %q", a.Harness)
	}
	labels, err := mergeLabels(nil, a.Labels)
	if err != nil {
		return proto.ExternalRegisterResult{}, err
	}

	// The same process registering again gets its registration back.
	if e := s.externalByPid(a.Pid, pstart); e != nil {
		return s.externalResult(e), nil
	}
	if !s.extRateOK(time.Now()) {
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeBusy, "external_register: too many registrations, retry in a minute")
	}

	base := a.Name
	if base == "" {
		h := a.Harness
		if h == "" {
			h = "external"
		}
		label := "external"
		if a.Cwd != "" {
			label = filepath.Base(a.Cwd)
		}
		base = h + "@" + label
	}
	if config.ValidName(base) != nil {
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeInvalid, "external_register: invalid session name %q", base)
	}

	x := &extSession{
		cwd: a.Cwd, harness: a.Harness, token: newToken(), pid: a.Pid, pstart: pstart,
		startedAt: time.Now(), poll: extPoll, done: make(chan struct{}), changed: make(chan struct{}), status: screen.StatusIdle,
	}
	profile := s.Cfg.Profile(a.Harness)
	e := &entry{ext: x, profile: profile, exitPub: make(chan struct{}), labels: labels}
	e.selfDelivery.Store(true)

	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeNotReady, "daemon is shutting down")
	}
	live := 0
	for _, o := range s.sessions {
		if o.ext != nil && o.state() == session.StateRunning {
			live++
		}
	}
	if live >= proto.MaxExternalSessions {
		s.mu.Unlock()
		return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeBusy, "external_register: at most %d external sessions", proto.MaxExternalSessions)
	}
	name := base
	if s.nameTakenLocked(name) {
		if a.Exact {
			s.mu.Unlock()
			return proto.ExternalRegisterResult{}, proto.Errorf(proto.CodeExists, "external_register: session %q already exists", name)
		}
		for i := 2; ; i++ {
			if n := base + strconv.Itoa(i); !s.nameTakenLocked(n) {
				name = n
				break
			}
		}
	}
	x.name = name
	e.view = newViewState(s, e, name)
	s.sessions[name] = e
	info := s.extInfoLocked(e)
	s.publish(proto.EvSessionCreated, name, info)
	s.publish(proto.EvSessionStarted, name, info)
	e.view.start()
	s.mu.Unlock()

	s.Log.Info("external session registered", "name", name, "pid", a.Pid, "harness", a.Harness, "cwd", a.Cwd, "caller", who.id)
	go x.watch()
	go s.watchExit(e, name)
	go s.removeWhenGone(e, name)
	return s.externalResult(e), nil
}

// removeWhenGone removes an external session from the registry once it has
// ended and session.exited was published.
func (s *Server) removeWhenGone(e *entry, name string) {
	<-e.exitPub
	s.mu.Lock()
	same := s.sessions[name] == e
	s.mu.Unlock()
	if same {
		_ = s.rm(name)
	}
}

func (s *Server) externalResult(e *entry) proto.ExternalRegisterResult {
	x := e.ext
	return proto.ExternalRegisterResult{Name: x.name, Token: x.token, Epoch: s.epoch, Pid: x.pid,
		Mode: proto.RunModeExternal, Delivery: proto.DeliverySelf}
}

// externalByPid is the running external session of process pid (pstart).
func (s *Server) externalByPid(pid int, pstart string) *entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.sessions {
		if e.ext != nil && e.ext.pid == pid && e.ext.pstart == pstart && e.state() == session.StateRunning {
			return e
		}
	}
	return nil
}

func (s *Server) nameTakenLocked(n string) bool {
	_, a := s.sessions[n]
	_, b := s.starting[n]
	return a || b
}

// extRateOK counts a registration against the rate limit.
func (s *Server) extRateOK(now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := s.extRegs[:0]
	for _, t := range s.extRegs {
		if now.Sub(t) < extRateWindow {
			kept = append(kept, t)
		}
	}
	s.extRegs = kept
	if len(kept) >= extRateMax {
		return false
	}
	s.extRegs = append(s.extRegs, now)
	return true
}

// externalTarget resolves the external session an op is about: the caller
// itself, or for a human the session named.
func (s *Server) externalTarget(op string, who caller, name string) (*entry, string, error) {
	switch {
	case who.dev != nil:
		return nil, "", proto.Errorf(proto.CodeForbidden, "%s: not available to relay devices", op)
	case who.session:
		if name != "" && name != who.id {
			return nil, "", proto.Errorf(proto.CodeForbidden, "%s: a session may act only on itself", op)
		}
		name = who.id
	case name == "":
		return nil, "", proto.Errorf(proto.CodeInvalid, "%s: name required", op)
	}
	e, err := s.lookup(name)
	if err != nil {
		return nil, "", err
	}
	return e, name, nil
}

// externalUnregister answers op external_unregister.
func (s *Server) externalUnregister(who caller, a proto.ExternalUnregisterArgs) (proto.ExternalUnregisterResult, error) {
	e, name, err := s.externalTarget("external_unregister", who, a.Name)
	if err != nil {
		return proto.ExternalUnregisterResult{}, err
	}
	if e.ext == nil {
		return proto.ExternalUnregisterResult{}, proto.Errorf(proto.CodeInvalid, "external_unregister: %q is not an external session", name)
	}
	e.ext.end(0)
	select { // removeWhenGone removes it once session.exited is out
	case <-e.exitPub:
	case <-time.After(5 * time.Second):
	}
	s.Log.Info("external session unregistered", "name", name, "caller", who.id)
	_ = s.rm(name) // usually already done by removeWhenGone
	return proto.ExternalUnregisterResult{Name: name}, nil
}

// externalStatus answers op external_status.
func (s *Server) externalStatus(who caller, a proto.ExternalStatusArgs) (proto.ExternalStatusResult, error) {
	if !who.session {
		return proto.ExternalStatusResult{}, proto.Errorf(proto.CodeForbidden, "external_status: only the external session itself reports its status")
	}
	e, err := s.lookup(who.id)
	if err != nil {
		return proto.ExternalStatusResult{}, err
	}
	if e.ext == nil {
		return proto.ExternalStatusResult{}, proto.Errorf(proto.CodeInvalid, "external_status: %q is not an external session", who.id)
	}
	st := screen.Status(a.Status)
	switch st {
	case screen.StatusIdle, screen.StatusWorking, screen.StatusWaiting:
	default:
		return proto.ExternalStatusResult{}, proto.Errorf(proto.CodeInvalid, "external_status: status must be idle, working or waiting, got %q", a.Status)
	}
	reason := screen.Sanitize(a.Reason, proto.MaxExternalReasonLen)
	e.ext.report(st, reason)
	v := e.view
	v.mu.Lock()
	v.refreshLocked(time.Now())
	rev := v.rev
	v.mu.Unlock()
	return proto.ExternalStatusResult{Status: string(st), Revision: rev}, nil
}

// sessionDelivery answers op session_delivery.
func (s *Server) sessionDelivery(who caller, a proto.SessionDeliveryArgs) (proto.SessionDeliveryResult, error) {
	e, name, err := s.externalTarget("session_delivery", who, a.Name)
	if err != nil {
		return proto.SessionDeliveryResult{}, err
	}
	var self bool
	switch a.Delivery {
	case proto.DeliverySelf:
		self = true
	case proto.DeliveryDaemon:
		if e.ext != nil {
			return proto.SessionDeliveryResult{}, proto.Errorf(proto.CodeInvalid, "session_delivery: external session %q takes its mail itself (delivery self only)", name)
		}
	default:
		return proto.SessionDeliveryResult{}, proto.Errorf(proto.CodeInvalid, "session_delivery: delivery must be %q or %q, got %q", proto.DeliveryDaemon, proto.DeliverySelf, a.Delivery)
	}
	if e.selfDelivery.Swap(self) != self {
		s.publish(proto.EvSessionDelivery, name, proto.SessionDeliveryData{Delivery: a.Delivery})
		s.Log.Info("session delivery", "name", name, "delivery", a.Delivery, "caller", who.id)
		if !self {
			s.kick(name) // deliver what queued up meanwhile
		}
	}
	return proto.SessionDeliveryResult{Name: name, Delivery: a.Delivery}, nil
}

// deliveryOf is SessionInfo.Delivery of e.
func deliveryOf(e *entry) string {
	if e.selfDelivery.Load() {
		return proto.DeliverySelf
	}
	return ""
}

// extInfo is SessionInfo for an external session.
func (s *Server) extInfo(ctx context.Context, e *entry) proto.SessionInfo {
	info := s.extInfoLocked(e)
	info.Team = s.teamSessionInfo(info.Name)
	if e.view != nil {
		info.Status, info.Attention, info.Revision, info.Preview, info.Turn = e.view.summary()
	}
	if n, err := s.Store.UnreadCount(ctx, info.Name); err == nil {
		info.Unread = n
	}
	return info
}

// extInfoLocked is the part of extInfo that takes no other lock than the
// entry's (safe under s.mu).
func (s *Server) extInfoLocked(e *entry) proto.SessionInfo {
	x := e.ext
	sp := x.spec()
	_, _, last, code, _ := x.snapshot()
	info := proto.SessionInfo{
		Name: x.name, State: x.state(), Pid: x.pid, Cwd: x.cwd, Cmd: sp.Cmd, Profile: e.profile.Name,
		StartedAt: x.startedAt, LastOutput: last, Labels: e.labelsCopy(), Tasks: e.taskSummary(),
		Mode: proto.RunModeExternal, Delivery: proto.DeliverySelf, ExitCode: code,
	}
	if code == nil {
		info.InputState = screen.InputEmpty
	}
	from := last
	if from.IsZero() {
		from = x.startedAt
	}
	info.IdleMS = time.Since(from).Milliseconds()
	return info
}

// watchExternal is watch for an external session: refresh on every report.
func (v *viewState) watchExternal() {
	x := v.e.ext
	for {
		_, _, _, _, ch := x.snapshot()
		v.refresh()
		select {
		case <-ch:
		case <-x.done:
			v.refresh()
			return
		case <-v.stop:
			return
		case <-time.After(viewMaxWake):
		}
	}
}

// refreshExternalLocked builds the view of an external session: the status
// it reported, no lines, no input, no options.
func (v *viewState) refreshExternalLocked(now time.Time) {
	x := v.e.ext
	st, reason, last, code, _ := x.snapshot()
	v.att = screen.Next(v.att, screen.StatusResult{Status: st, Now: now})
	if reason == "" {
		reason = "external"
	}
	from := last
	if from.IsZero() {
		from = x.startedAt
	}
	view := proto.View{
		Name: v.name, Epoch: v.srv.epoch, Status: string(st), StatusReason: reason,
		Attention: proto.ViewAttention{Set: v.att.Set, Reason: v.att.Reason, Since: v.att.Since},
		Title:     x.harness, Cwd: x.cwd,
		Input:    proto.ViewInput{State: screen.InputEmpty},
		Options:  []proto.ViewOption{},
		Hints:    []proto.ViewHint{},
		ExitCode: code,
		IdleMS:   now.Sub(from).Milliseconds(),
	}
	v.applyACPView(view, "")
}

// errExternalNoTerminal refuses a terminal or chat op on an external session.
func errExternalNoTerminal(op, name string) error {
	return proto.Errorf(proto.CodeInvalid, "%s: session %q is an external session: it has no terminal or chat in agentd (message it with agentd send)", op, name)
}

// handoffExternal is the external part of a handoffSession (in-place
// upgrade): the registration, token included (the handoff file is private).
type handoffExternal struct {
	Name      string    `json:"name"`
	Pid       int       `json:"pid"`
	PStart    string    `json:"pstart"`
	Token     string    `json:"token"`
	Cwd       string    `json:"cwd,omitempty"`
	Harness   string    `json:"harness,omitempty"`
	StartedAt time.Time `json:"started_at"`
	Status    string    `json:"status,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	Reported  time.Time `json:"reported"`
}

// extHandoffEntry captures an external session for the next daemon. An
// exited one is left out (it is being removed).
func (s *Server) extHandoffEntry(e *entry) handoffSession {
	x := e.ext
	st, reason, last, _, _ := x.snapshot()
	hs := s.handoffEntry(e, session.State{Spec: session.Spec{Name: x.name}}, -1)
	hs.External = &handoffExternal{Name: x.name, Pid: x.pid, PStart: x.pstart, Token: x.token, Cwd: x.cwd,
		Harness: x.harness, StartedAt: x.startedAt, Status: string(st), Reason: reason, Reported: last}
	return hs
}

// adoptExternal registers a handed-over external session again, unless its
// process is gone meanwhile.
func (s *Server) adoptExternal(hs handoffSession) {
	h := hs.External
	x := &extSession{name: h.Name, cwd: h.Cwd, harness: h.Harness, token: h.Token, pid: h.Pid, pstart: h.PStart,
		startedAt: h.StartedAt, poll: extPoll, done: make(chan struct{}), changed: make(chan struct{}),
		status: screen.Status(h.Status), reason: h.Reason, reported: h.Reported}
	if x.status == "" || x.status == screen.StatusExited {
		x.status = screen.StatusIdle
	}
	if !x.alive() {
		s.Log.Info("upgrade: external session gone", "name", h.Name, "pid", h.Pid)
		return
	}
	e := &entry{ext: x, profile: s.Cfg.Profile(hs.Profile), exitPub: make(chan struct{}), labels: hs.Labels}
	e.selfDelivery.Store(true)
	e.tasks = taskList{tasks: hs.Tasks, rev: hs.TasksRev}
	e.turns.records = hs.Turns
	e.view = newViewState(s, e, h.Name)
	e.view.att, e.view.turn = hs.Attention, hs.Turn
	s.mu.Lock()
	s.sessions[h.Name] = e
	e.view.start()
	s.mu.Unlock()
	go x.watch()
	go s.watchExit(e, h.Name)
	go s.removeWhenGone(e, h.Name)
	s.Log.Info("session adopted", "name", h.Name, "pid", h.Pid, "mode", proto.RunModeExternal)
}
