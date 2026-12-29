package daemon

// Watch subscriptions (plan docs/plans/agentd/plans/watch-subscriptions_plan.md).
// The agentd-watch service owns sources, filters and subscriptions; the
// daemon owns identity, the mailbox and delivery. The service opens a link
// (op watch_link), the daemon forwards op watch over it with the caller it
// resolved, and the service stores its notices and questions through it.

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/delivery"
	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/session"
	"github.com/digiogithub/agentd/internal/watchlink"
)

// watchService is the sender of a watch question about no session.
const watchService = delivery.WatchSender + "agentd-watch"

type watchState struct {
	mu   sync.Mutex
	link *watchlink.Conn
}

func (w *watchState) get() *watchlink.Conn {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.link
}

func errNoWatch() error {
	return proto.Errorf(proto.CodeNotReady, "watch: the agentd-watch service is not running (start it: systemctl --user enable --now agentd-watch, or agentd-watch serve)")
}

// handleWatchLink upgrades a connection of the agentd-watch service. A new
// link replaces the previous one (a restarted service).
func (s *Server) handleWatchLink(conn net.Conn, codec *proto.Codec, req proto.Request, peer peerInfo) bool {
	fail := func(err error) bool {
		_ = codec.WriteResponse(proto.ErrorResponse(classifyError(err)))
		return false
	}
	who, err := s.resolveCaller(peer, req.Auth)
	if err != nil {
		return fail(err)
	}
	if who.session || who.dev != nil {
		return fail(proto.Errorf(proto.CodeForbidden, "watch_link: only the agentd-watch service, outside any session"))
	}
	if s.Store == nil {
		return fail(proto.Errorf(proto.CodeNotReady, "watch_link: no mailbox"))
	}
	resp, err := proto.OKResponse(s.ping())
	if err != nil {
		return fail(err)
	}
	l := watchlink.New(conn, codec.Reader(), s.watchServe)
	s.watch.mu.Lock()
	old := s.watch.link
	if err := codec.WriteResponse(resp); err != nil {
		s.watch.mu.Unlock()
		return true
	}
	s.watch.link = l
	s.watch.mu.Unlock()
	if old != nil {
		old.Close()
	}
	s.Log.Info("watch: service linked", "pid", peer.pid)
	s.watchChanged()
	err = l.Run()
	s.watch.mu.Lock()
	if s.watch.link == l {
		s.watch.link = nil
	}
	s.watch.mu.Unlock()
	s.watchChanged()
	s.Log.Info("watch: service link closed", "err", err)
	return true
}

func (s *Server) watchChanged() {
	s.publish(proto.EvWatchChanged, "", proto.WatchChangedData{Linked: s.watch.get() != nil})
}

// watchDeviceActions is what a relay device may do (relayGate checked its
// kind and scope). source_add is not here: a source added by the human is
// approved, so it would run any command; proposals can be approved.
var watchDeviceActions = map[string]bool{ // true = recorded in the relay audit
	proto.WatchStatus: false, proto.WatchExts: false, proto.WatchSources: false, proto.WatchSourceShow: false, proto.WatchLs: false,
	proto.WatchTest: true, proto.WatchAdd: true, proto.WatchPause: true, proto.WatchResume: true, proto.WatchRenew: true, proto.WatchRm: true,
	proto.WatchSourceApprove: true, proto.WatchSourceReject: true, proto.WatchSourceRm: true,
}

// watchDevice is watchOp for a relay device.
func (s *Server) watchDevice(ctx context.Context, who caller, a proto.WatchArgs) (proto.WatchResult, error) {
	audit, ok := watchDeviceActions[a.Action]
	if !ok {
		return proto.WatchResult{}, proto.Errorf(proto.CodeForbidden, "watch %s: not allowed over the relay; do it on the host", a.Action)
	}
	if (a.Action == proto.WatchSourceApprove || a.Action == proto.WatchSourceReject) && a.Hash == "" {
		return proto.WatchResult{}, proto.Errorf(proto.CodeInvalid, "watch %s: hash required (the proposal the user looked at)", a.Action)
	}
	dev := who.dev
	who.dev = nil
	res, err := s.watchOp(ctx, who, a)
	for i := range res.Sources {
		res.Sources[i].HookToken = ""
	}
	if audit {
		f := map[string]any{"device": dev.ID, "op": proto.OpWatch, "action": a.Action, "source": a.Source, "id": a.ID, "session": a.Session}
		if err != nil {
			f["code"] = proto.CodeOf(err)
		}
		s.relayAudit("op", f)
	}
	return res, err
}

// watchOp forwards op watch.
func (s *Server) watchOp(ctx context.Context, who caller, a proto.WatchArgs) (proto.WatchResult, error) {
	if who.dev != nil {
		return s.watchDevice(ctx, who, a)
	}
	var res proto.WatchResult
	l := s.watch.get()
	if l == nil {
		return res, errNoWatch()
	}
	if a.Action == proto.WatchAdd {
		name := a.Session
		if name == "" && who.session {
			name = who.id
		}
		if name != "" && !s.isSession(name) {
			return res, proto.Errorf(proto.CodeNotFound, "watch: no such session %q", name)
		}
	}
	err := l.Call(ctx, proto.WatchLinkOp, proto.WatchLinkOpArgs{Caller: who.id, Session: who.session, Args: a}, &res)
	if errors.Is(err, watchlink.ErrClosed) {
		err = errNoWatch()
	}
	if a.Action != proto.WatchLs && a.Action != proto.WatchSources && a.Action != proto.WatchStatus {
		s.Log.Info("watch", "action", a.Action, "caller", who.id, "source", a.Source, "id", a.ID, "session", a.Session, "code", proto.CodeOf(err))
	}
	return res, err
}

// watchServe answers the service's calls.
func (s *Server) watchServe(ctx context.Context, method string, data json.RawMessage) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	v, err := s.watchCall(ctx, method, data)
	return v, classifyError(err)
}

func (s *Server) watchCall(ctx context.Context, method string, data json.RawMessage) (any, error) {
	dec := func(v any) error {
		if err := json.Unmarshal(data, v); err != nil {
			return proto.Errorf(proto.CodeInvalid, "%s: %v", method, err)
		}
		return nil
	}
	switch method {
	case proto.WatchLinkDeliver:
		var a proto.WatchDeliver
		if err := dec(&a); err != nil {
			return nil, err
		}
		return s.watchDeliver(ctx, a)
	case proto.WatchLinkAsk:
		var a proto.WatchAsk
		if err := dec(&a); err != nil {
			return nil, err
		}
		return s.watchAsk(ctx, a)
	case proto.WatchLinkStates:
		var ids []int64
		if err := dec(&ids); err != nil {
			return nil, err
		}
		out := make(map[int64]string, len(ids))
		for _, id := range ids {
			m, err := s.Store.Get(ctx, id)
			if errors.Is(err, mailbox.ErrNotFound) {
				out[id] = "gone"
			} else if err != nil {
				return nil, err
			} else {
				out[id] = string(m.State)
			}
		}
		return out, nil
	case proto.WatchLinkSessions:
		ls, err := s.ls(ctx, "", true)
		if err != nil {
			return nil, err
		}
		out := []proto.WatchSession{}
		for _, i := range ls.Sessions {
			w := proto.WatchSession{Name: i.Name, State: i.State, Status: i.Status, Revision: i.Revision, ExitCode: i.ExitCode}
			if i.Tasks != nil {
				w.Blocked = i.Tasks.Counts.Blocked
			}
			out = append(out, w)
		}
		return out, nil
	case proto.WatchLinkLaunch:
		var name string
		if err := dec(&name); err != nil {
			return nil, err
		}
		return s.watchLaunch(ctx, name)
	case proto.WatchLinkChanged:
		s.watchChanged()
		return nil, nil
	case proto.WatchLinkClose:
		var a proto.WatchClose
		if err := dec(&a); err != nil {
			return nil, err
		}
		if m, err := s.Store.Get(ctx, a.ID); err == nil && s.isWatchQuestion(ctx, m) {
			s.teamProjectCloseQuiet([]int64{a.ID}, a.Text)
		}
		return nil, nil
	}
	return nil, proto.Errorf(proto.CodeInvalid, "unknown method %q", method)
}

// watchDeliver stores a notice for a registered session and kicks delivery.
func (s *Server) watchDeliver(ctx context.Context, a proto.WatchDeliver) (proto.WatchDelivered, error) {
	if !s.isSession(a.To) {
		return proto.WatchDelivered{}, proto.Errorf(proto.CodeNotFound, "deliver: no such session %q", a.To)
	}
	from := delivery.WatchSender + a.Source
	if !s.Cfg.Allowed(from, a.To) {
		return proto.WatchDelivered{}, proto.Errorf(proto.CodeForbidden, "deliver: %q is not allowed to message %q", from, a.To)
	}
	if a.ReplaceID != 0 {
		m, ok, err := s.Store.ReplaceWatch(ctx, a.ReplaceID, a.To, a.Subject, a.Body)
		if errors.Is(err, mailbox.ErrNotFound) {
			return proto.WatchDelivered{ID: a.ReplaceID, State: "gone"}, nil
		}
		return proto.WatchDelivered{ID: m.ID, State: string(m.State), Replaced: ok}, err
	}
	m, fresh, err := s.Store.InsertWatch(ctx, mailbox.WatchInsert{From: from, To: a.To, GID: a.GID, Subject: a.Subject, Body: a.Body, Kind: mailbox.KindWatch})
	if err != nil {
		return proto.WatchDelivered{}, err
	}
	if fresh {
		s.Log.Info("watch: notice queued", "id", m.ID, "from", from, "to", a.To)
		s.publishMailKind(proto.EvMailQueued, m.ID, m.Sender, m.Recipient, m.Kind)
		s.kick(m.Recipient)
	}
	return proto.WatchDelivered{ID: m.ID, State: string(m.State)}, nil
}

// watchAsk stores a question (or a plain message) for the human. It comes
// from the session it is about, so the Panel and the phone show it there.
func (s *Server) watchAsk(ctx context.Context, a proto.WatchAsk) (proto.WatchDelivered, error) {
	w := mailbox.WatchInsert{From: a.From, To: humanAddr(os.Getuid()), GID: a.GID, Subject: a.Subject, Body: a.Body, Options: a.Options}
	if !s.isSession(a.From) {
		w.From = watchService
	}
	if len(a.Options) > 0 {
		w.Kind = mailbox.KindQuestion
	}
	m, fresh, err := s.Store.InsertWatch(ctx, w)
	if err != nil {
		return proto.WatchDelivered{}, err
	}
	if fresh {
		s.publishMailKind(proto.EvMailQueued, m.ID, m.Sender, m.Recipient, m.Kind)
	}
	return proto.WatchDelivered{ID: m.ID, State: string(m.State)}, nil
}

// isWatchQuestion: a question the service stored (its gid is in the watch scope).
func (s *Server) isWatchQuestion(ctx context.Context, m mailbox.Message) bool {
	if m.Kind != mailbox.KindQuestion || m.GID == "" {
		return false
	}
	q, err := s.Store.ByGID(ctx, mailbox.WatchScope, m.GID)
	return err == nil && q.ID == m.ID
}

// watchAnswer hands the human's answer to the service; the returned warning
// tells them when it was not applied.
func (s *Server) watchAnswer(ctx context.Context, q mailbox.Message, body string) string {
	l := s.watch.get()
	if l == nil {
		return "agentd-watch is not running: the answer was not applied"
	}
	var warn string
	if err := l.Call(ctx, proto.WatchLinkAnswer, proto.WatchAnswer{GID: q.GID, Body: body}, &warn); err != nil {
		return "agentd-watch did not apply the answer: " + err.Error()
	}
	return warn
}

// watchLaunch starts a subscriber again because the human asked for it:
// an exited session is relaunched like op restore does (same command,
// conversation resumed when possible), a missing one comes from the saved
// list. A running one is left alone.
func (s *Server) watchLaunch(ctx context.Context, name string) (string, error) {
	if e, err := s.lookup(name); err == nil {
		if e.state() != session.StateExited {
			return name + " is already running: it gets the notices when it is idle", nil
		}
		if e.isExternal() {
			return "", proto.Errorf(proto.CodeInvalid, "%s is an external session: agentd cannot start it", name)
		}
		if s.LastSessionsFile == "" {
			return "", proto.Errorf(proto.CodeNotReady, "session restore is off")
		}
		l := s.lastSessionOf(e, time.Now())
		s.restoreMu.Lock()
		file, err := readLastSessions(s.LastSessionsFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			s.restoreMu.Unlock()
			return "", err
		}
		file.Version, file.StoppedAt = lastSessionsVersion, l.StoppedAt
		file.Sessions = slices.DeleteFunc(file.Sessions, func(x LastSession) bool { return x.Name == name })
		file.Sessions = append(file.Sessions, l)
		err = writeLastSessions(s.LastSessionsFile, file)
		s.restoreMu.Unlock()
		if err != nil {
			return "", err
		}
		if err := s.rm(name); err != nil {
			return "", err
		}
	}
	res, err := s.restoreOp(ctx, caller{id: humanAddr(os.Getuid()), via: viaUID}, proto.RestoreArgs{Names: []string{name}})
	if err != nil {
		return "", err
	}
	if len(res.Sessions) == 0 {
		return "", proto.Errorf(proto.CodeNotFound, "agentd does not know how to start %q", name)
	}
	if r := res.Sessions[0]; !r.Started {
		return "", proto.Errorf(r.Code, "%s", r.Error)
	}
	s.Log.Info("watch: session launched", "session", name)
	return "", nil
}
