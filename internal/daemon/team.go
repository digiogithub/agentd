package daemon

// Team channels, member daemon side (design docs/design/team-channels.md §3,
// §6, §7, §8): one outbound relay tunnel per linked team to its agentd-hub,
// the accepted roster chain, and the op forwarding helpers. The ops are in
// teamops.go.
//
// A team is linked when $STATE/team/<name>/link.json exists (written by
// team_join_link). For each linked team that is not disabled ([team.<name>]
// enabled = false) or paused ($STATE/team/<name>/paused) one goroutine keeps
// the tunnel up (Noise IK, static = the daemon's relay X25519 host key),
// reconnecting with backoff 1 s -> 60 s. On every connection it sends hello,
// accepts the returned rosters in order with team.Chain (persisted in
// roster.json), then follows the hub's event stream (roster, member.changed).
// Link state is not part of the upgrade handoff: the new daemon re-reads
// link.json and roster.json at start and reconnects.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/flynn/noise"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/team"
)

// Team link timings and names.
const (
	teamMinBackoff   = time.Second
	teamMaxBackoff   = time.Minute
	teamCallTimeout  = 20 * time.Second
	teamPairTimeout  = 30 * time.Second
	teamPlatform     = "agentd-daemon"
	teamPausedName   = "paused"
	teamDisabledNote = "disabled in config.toml ([team.%s] enabled = false)"
)

// teamState is the daemon's team side. Its zero value is usable.
type teamState struct {
	mu     sync.Mutex
	projMu sync.Mutex // projects.json (teamproject.go); never held with mu
	links  map[string]*teamLink
	joins  map[string]*config.TeamJoin // by session (teamchan.go)
	// leaseWait wakes acquires waiting for a queued lease (teamlease.go),
	// by hub lease id; closed when the lease is granted or ends.
	leaseWait map[string]chan struct{}
	stopped   bool
	audit     teamAuditLog
}

// teamLink is one linked team.
type teamLink struct {
	name string

	mu        sync.Mutex
	link      config.TeamLink
	chain     *team.Chain // nil until the first roster is accepted
	state     string
	lastErr   string
	since     time.Time
	tunnel    *relayclient.Tunnel // the live tunnel, nil when down
	cancel    context.CancelFunc  // nil when the goroutine is not running
	done      chan struct{}
	kick      chan struct{}          // wakes the outbox goroutine (teamchan.go)
	boardKick chan struct{}          // wakes the board goroutine (teamboard.go)
	digest    map[string]*teamDigest // digest-mode arrivals by session
	gone      bool                   // unlinked: never write its state or start it again

	// Group ledger (teamgroup.go): every entry fetched from the hub, the
	// fold of the roster head with it (nil until a roster is accepted) and
	// whether the ledger was fetched at least once since the daemon started.
	// groups is mutated in place by Append: read it under mu only.
	ledgerMu     sync.Mutex // serializes ledger fetches
	ledger       []team.LedgerEntry
	groups       *team.GroupState
	ledgerLoaded bool
}

// helloRosters lists the rosters of a hello answer in order (rosters, then
// the single-roster form older hubs may send).
func helloRosters(h team.HelloResult) []team.RosterUpdate {
	out := append([]team.RosterUpdate(nil), h.Rosters...)
	if h.Roster != nil {
		out = append(out, *h.Roster)
	}
	return out
}

func (s *Server) teamBackoff() (time.Duration, time.Duration) {
	lo, hi := s.TeamMinBackoff, s.TeamMaxBackoff
	if lo <= 0 {
		lo = teamMinBackoff
	}
	if hi <= 0 {
		hi = teamMaxBackoff
	}
	return lo, max(lo, hi)
}

// teamStaticKey is the daemon's relay X25519 host key (generated on first use).
func (s *Server) teamStaticKey() (noise.DHKey, error) {
	if err := s.relayInit(); err != nil {
		return noise.DHKey{}, err
	}
	s.relay.mu.Lock()
	defer s.relay.mu.Unlock()
	return s.relay.key.DH, nil
}

// teamHostKey is the B64 of the daemon's X25519 public key (roster hosts[].key).
func (s *Server) teamHostKey() string {
	k, err := s.teamStaticKey()
	if err != nil {
		return ""
	}
	return team.EncodeB64(k.Public)
}

// teamUser maps the daemon's user name to [a-z0-9._-]{1,32}.
func teamUser() string {
	name := strings.TrimPrefix(humanAddr(os.Getuid()), HumanPrefix)
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return '-'
	}, name)
	if len(name) > 32 {
		name = name[:32]
	}
	if !team.ValidUser(name) {
		return "user"
	}
	return name
}

// teamRoot is the team state root: Server.TeamRoot, else $STATE/team.
func (s *Server) teamRoot() (string, error) {
	if s.TeamRoot != "" {
		return s.TeamRoot, nil
	}
	return config.TeamRootDir()
}

func (s *Server) teamPausedPath(name string) (string, error) {
	root, err := s.teamRoot()
	if err != nil {
		return "", err
	}
	d, err := config.TeamDirIn(root, name)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, teamPausedName), nil
}

func (s *Server) teamIsPaused(name string) bool {
	p, err := s.teamPausedPath(name)
	if err != nil {
		return false
	}
	_, err = os.Lstat(p)
	return err == nil
}

// teamLinkedNames lists the teams with a link.json.
func (s *Server) teamLinkedNames() []string {
	root, err := s.teamRoot()
	if err != nil {
		return nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() || config.ValidTeamName(e.Name()) != nil {
			continue
		}
		if p, err := config.LinkFileIn(root, e.Name()); err == nil {
			if _, err := os.Stat(p); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	return out
}

// teamLoad reads link.json and restores the chain from roster.json.
func (s *Server) teamLoad(name string) (*teamLink, error) {
	root, err := s.teamRoot()
	if err != nil {
		return nil, err
	}
	lk, err := config.LoadTeamLinkIn(root, name)
	if err != nil {
		return nil, err
	}
	if lk.Route == "" || lk.RelayURL == "" || lk.HubKey == "" {
		return nil, fmt.Errorf("team %s: link.json is incomplete", name)
	}
	l := &teamLink{name: name, link: lk, state: proto.TeamOffline, since: time.Now()}
	raw, err := config.LoadTeamRosterIn(root, name)
	if err != nil {
		s.Log.Warn("team: cannot read the stored roster; fetching it again", "team", name, "err", err)
		return l, nil
	}
	if raw != nil {
		var u team.RosterUpdate
		body, derr := []byte(nil), json.Unmarshal(raw, &u)
		if derr == nil {
			body, derr = team.DecodeB64(u.Body)
		}
		if derr == nil && lk.Genesis != "" {
			l.chain, derr = team.RestoreChain(lk.Genesis, u.Statement, body)
		}
		if derr != nil {
			s.Log.Warn("team: stored roster refused; fetching it again", "team", name, "err", derr)
			l.chain = nil
		}
		l.refoldLocked()
	}
	return l, nil
}

// startTeam starts the link of every linked team (Serve).
func (s *Server) startTeam() {
	s.teamJoinsLoad()
	for _, name := range s.teamLinkedNames() {
		l, err := s.teamLoad(name)
		if err != nil {
			s.Log.Error("team: link not started", "team", name, "err", err)
			continue
		}
		s.team.mu.Lock()
		if s.team.stopped {
			s.team.mu.Unlock()
			return
		}
		if s.team.links == nil {
			s.team.links = map[string]*teamLink{}
		}
		s.team.links[name] = l
		s.team.mu.Unlock()
		s.teamMaybeStart(l)
	}
}

// teamMaybeStart starts l's goroutine unless the team is disabled or paused.
func (s *Server) teamMaybeStart(l *teamLink) {
	if tc, ok := s.Cfg.Team[l.name]; ok && !tc.IsEnabled() {
		s.teamSetState(l, proto.TeamPaused, fmt.Sprintf(teamDisabledNote, l.name))
		return
	}
	if s.teamIsPaused(l.name) {
		s.teamSetState(l, proto.TeamPaused, "")
		return
	}
	s.team.mu.Lock()
	stopped := s.team.stopped
	s.team.mu.Unlock()
	if stopped {
		return
	}
	l.mu.Lock()
	if l.cancel != nil || l.gone {
		l.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel, l.done = cancel, make(chan struct{})
	done := l.done
	l.mu.Unlock()
	go s.teamDigestLoop(ctx, l)
	go func() {
		defer close(done)
		s.teamRun(ctx, l)
	}()
}

// stop stops l's goroutine and closes its tunnel (blocks until done).
func (l *teamLink) stop() {
	l.mu.Lock()
	cancel, done, tun := l.cancel, l.done, l.tunnel
	l.cancel = nil
	l.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	if tun != nil {
		_ = tun.Close()
	}
	<-done
}

// stopTeam stops every link (Shutdown and upgrade, before the bus closes).
func (s *Server) stopTeam() {
	s.team.mu.Lock()
	s.team.stopped = true
	links := make([]*teamLink, 0, len(s.team.links))
	for _, l := range s.team.links {
		links = append(links, l)
	}
	s.team.mu.Unlock()
	var wg sync.WaitGroup
	for _, l := range links {
		wg.Add(1)
		go func() { defer wg.Done(); l.stop() }()
	}
	wg.Wait()
}

// teamSetState records a state change and publishes team.status.
func (s *Server) teamSetState(l *teamLink, state, errText string) {
	l.mu.Lock()
	changed := l.state != state
	if changed {
		l.state, l.since = state, time.Now()
	}
	l.lastErr = errText
	l.mu.Unlock()
	if changed {
		s.publish(proto.EvTeamStatus, "", proto.TeamEventData{Team: l.name, State: state})
	}
}

// teamRun keeps l's tunnel up until ctx ends.
func (s *Server) teamRun(ctx context.Context, l *teamLink) {
	lo, hi := s.teamBackoff()
	backoff := lo
	for ctx.Err() == nil {
		s.teamSetState(l, proto.TeamConnecting, l.errText())
		connected, err := s.teamConnectOnce(ctx, l)
		if ctx.Err() != nil {
			return
		}
		msg := ""
		if err != nil {
			msg = err.Error()
			s.Log.Info("team: link down", "team", l.name, "err", err)
		}
		s.teamSetState(l, proto.TeamOffline, msg)
		if connected {
			backoff = lo
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, hi)
	}
}

func (l *teamLink) errText() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastErr
}

// teamConnectOnce runs one connection: tunnel, hello, rosters, then the event
// stream until it ends. connected reports whether hello succeeded.
func (s *Server) teamConnectOnce(ctx context.Context, l *teamLink) (connected bool, err error) {
	dh, err := s.teamStaticKey()
	if err != nil {
		return false, err
	}
	l.mu.Lock()
	lk := l.link
	l.mu.Unlock()
	hubKey, err := team.DecodeB64(lk.HubKey)
	if err != nil || len(hubKey) != 32 {
		return false, errors.New("link.json: bad hub key")
	}
	cctx, cancel := context.WithTimeout(ctx, teamCallTimeout)
	tun, err := relayclient.Connect(cctx, relayclient.Target{RelayURL: lk.RelayURL, Route: lk.Route, HostKey: hubKey,
		Device: dh, Name: lk.User, Platform: teamPlatform})
	cancel()
	if err != nil {
		return false, err
	}
	defer func() { _ = tun.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = tun.Close() })
	defer stop()
	l.mu.Lock()
	l.tunnel = tun
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		if l.tunnel == tun {
			l.tunnel = nil
		}
		l.mu.Unlock()
	}()

	hello, err := s.teamHello(ctx, l, tun)
	if err != nil {
		return false, err
	}
	s.teamSetState(l, s.teamLinkState(l), "")
	s.Log.Info("team: link up", "team", l.name, "state", s.teamLinkState(l), "roster_version", l.version())
	actx, acancel := context.WithCancel(ctx)
	defer acancel()
	// Joins, missed messages and the outbox start once per connection, as
	// soon as the daemon is listed (now, or after a roster or member event).
	started := false
	afterConnect := func() {
		if !started && s.teamLinkState(l) == proto.TeamOnline {
			started = true
			s.teamAfterConnect(actx, l, tun)
		}
	}
	afterConnect()

	st, err := tun.Open()
	if err != nil {
		return true, err
	}
	defer func() { _ = st.Close() }()
	codec := proto.NewCodec(st)
	sa := team.SubscribeArgs{}
	if hello.Epoch != "" {
		sa = team.SubscribeArgs{SinceSeq: hello.Seq, Epoch: hello.Epoch}
	}
	req, _ := proto.NewRequest(team.OpSubscribe, sa)
	_ = st.SetDeadline(time.Now().Add(teamCallTimeout))
	if err := codec.WriteRequest(req); err != nil {
		return true, err
	}
	resp, err := codec.ReadResponse()
	if err != nil {
		return true, err
	}
	if !resp.OK {
		return true, teamHubError(team.OpSubscribe, resp)
	}
	_ = st.SetDeadline(time.Time{})
	for {
		var ev team.Event
		if err := codec.ReadJSON(&ev); err != nil {
			if ctx.Err() != nil {
				return true, nil
			}
			return true, fmt.Errorf("event stream: %w", err)
		}
		switch ev.Kind {
		case team.EventRoster:
			var u team.RosterUpdate
			if err := json.Unmarshal(ev.Data, &u); err != nil {
				s.Log.Warn("team: bad roster event", "team", l.name, "err", err)
				continue
			}
			if _, err := s.teamAccept(l, u); errors.Is(err, team.ErrRosterGap) || errors.Is(err, team.ErrGenesis) && l.version() == 0 {
				// We missed versions: fetch them in order.
				if _, err := s.teamHello(ctx, l, tun); err != nil {
					s.Log.Info("team: refresh failed", "team", l.name, "err", err)
				}
			}
			s.teamSetState(l, s.teamLinkState(l), "")
			afterConnect()
		case team.EventMemberChanged, team.EventResync:
			// A member was added or removed, or we missed events: fetch
			// whatever roster is newer than ours.
			if ev.Kind == team.EventMemberChanged {
				s.teamPendingEvent(l, ev.Data)
			}
			wasStarted := started
			if _, err := s.teamHello(ctx, l, tun); err != nil {
				s.Log.Info("team: refresh failed", "team", l.name, "err", err)
			}
			s.teamSetState(l, s.teamLinkState(l), "")
			afterConnect()
			if wasStarted && ev.Kind == team.EventResync {
				s.teamFetchPending(actx, l, tun)
			}
		case team.EventMsg:
			var m team.MsgEvent
			if err := json.Unmarshal(ev.Data, &m); err != nil {
				s.Log.Warn("team: bad msg event", "team", l.name, "err", err)
				continue
			}
			s.teamInbound(actx, l, tun, m)
		case team.EventLoopPaused:
			var lp team.LoopPausedEvent
			if json.Unmarshal(ev.Data, &lp) == nil {
				s.Log.Warn("team: loop guard paused two sessions", "team", l.name, "a", lp.A, "b", lp.B, "until", lp.Until)
				s.teamAudit("loop_paused", map[string]any{"team": l.name, "a": lp.A, "b": lp.B, "until": lp.Until})
				s.publish(proto.EvTeamLoop, "", proto.TeamLoopEventData{Team: l.name, A: lp.A, B: lp.B, Until: lp.Until})
			}
		case team.EventBoardChanged:
			s.teamBoardEvent(l, ev.Data)
		case team.EventGroup:
			s.teamGroupEvent(actx, l, tun, ev.Data) // teamgroup.go
		case team.EventAskCreated, team.EventAskAnswered, team.EventAskConfirmed, team.EventAskRejected,
			team.EventAskCancelled, team.EventAskExpired:
			s.teamAskEvent(actx, l, tun, ev.Kind, ev.Data) // teamask.go
		case team.EventLeaseGranted, team.EventLeaseQueued, team.EventLeaseRequested, team.EventLeaseReleased,
			team.EventLeaseExpired, team.EventLeaseForced:
			s.teamLeaseEvent(actx, l, ev.Kind, ev.Data) // teamlease.go
		case team.EventBye:
			return true, errors.New("hub closed the stream")
		}
	}
}

// teamPendingEvent publishes team.pending when a member.changed event says
// the pending lists changed (the hub sends those to admins only), so apps
// refresh team_pending without polling.
func (s *Server) teamPendingEvent(l *teamLink, data json.RawMessage) {
	var mc team.MemberChangedEvent
	if json.Unmarshal(data, &mc) != nil || !mc.Pending {
		return
	}
	s.publish(proto.EvTeamPending, "", proto.TeamPendingEventData{Team: l.name, User: mc.User, Device: mc.Device})
}

// teamHello sends hello and accepts the returned rosters in order, asking
// again while the hub says more (answers are cut at 4 MiB).
func (s *Server) teamHello(ctx context.Context, l *teamLink, tun *relayclient.Tunnel) (team.HelloResult, error) {
	for range 64 {
		var res team.HelloResult
		before := l.version()
		if err := teamHubCall(ctx, tun, team.OpHello, team.HelloArgs{V: team.ProtocolVersion, RosterVersion: before}, &res); err != nil {
			return res, err
		}
		for _, u := range helloRosters(res) {
			if _, err := s.teamAccept(l, u); err != nil {
				return res, nil // the rest cannot chain onto a refused version
			}
		}
		if !res.More || l.version() == before {
			return res, nil
		}
	}
	return team.HelloResult{}, errors.New("hello: too many partial answers")
}

// teamLinkState is online when our host key is in the roster (and the member
// has not expired), else pending.
func (s *Server) teamLinkState(l *teamLink) string {
	if _, ok := l.member(s.teamHostKey()); ok {
		return proto.TeamOnline
	}
	return proto.TeamPending
}

func (l *teamLink) version() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.chain == nil {
		return 0
	}
	return l.chain.Head().Statement.Version
}

// member returns our member entry (by host key) in the head roster.
func (l *teamLink) member(hostKey string) (team.Member, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.chain == nil || hostKey == "" {
		return team.Member{}, false
	}
	m, ok := l.chain.Head().Body.MemberByHostKey(hostKey)
	if !ok || m.Expired(time.Now()) {
		return team.Member{}, false
	}
	return *m, true
}

// teamAccept verifies u against the chain (or the genesis) and persists the
// new head. A version already held is ignored; anything else refused is
// logged and returned.
func (s *Server) teamAccept(l *teamLink, u team.RosterUpdate) (bool, error) {
	body, err := team.DecodeB64(u.Body)
	if err != nil {
		s.Log.Warn("team: roster refused", "team", l.name, "version", u.Statement.Version, "err", "body is not base64url")
		return false, fmt.Errorf("roster body is not base64url: %w", err)
	}
	ours := s.teamHostKey()
	l.mu.Lock()
	if l.gone {
		l.mu.Unlock()
		return false, errTeamUnlinked(l.name)
	}
	var saveLink bool
	if l.chain == nil {
		var c *team.Chain
		c, saveLink, err = teamGenesis(l.link.Genesis, u.Statement, body, ours)
		if err == nil {
			l.chain = c
			if saveLink {
				l.link.Genesis = c.Genesis()
			}
		}
	} else {
		err = l.chain.Accept(u.Statement, body)
	}
	if err == nil {
		// Persist while holding l.mu: a concurrent accept of the same
		// version (hub event vs. propose answer) must not report it before
		// it is on disk.
		root, rerr := s.teamRoot()
		if saveLink && rerr == nil {
			if serr := config.SaveTeamLinkIn(root, l.name, l.link); serr != nil {
				s.Log.Error("team: save link", "team", l.name, "err", serr)
			}
		}
		raw, _ := json.Marshal(team.RosterUpdate{Statement: u.Statement, Body: team.EncodeB64(body)})
		if rerr != nil {
			s.Log.Error("team: state dir", "err", rerr)
		} else if serr := config.SaveTeamRosterIn(root, l.name, raw); serr != nil {
			s.Log.Error("team: save roster", "team", l.name, "err", serr)
		}
		// The fold depends on the head: refold from scratch (design §18.4).
		l.refoldLocked()
	}
	l.mu.Unlock()
	if errors.Is(err, team.ErrRosterEqual) || errors.Is(err, team.ErrRosterOlder) {
		return false, nil
	}
	if err != nil {
		s.Log.Warn("team: roster refused", "team", l.name, "version", u.Statement.Version, "err", err)
		return false, err
	}
	s.Log.Info("team: roster accepted", "team", l.name, "version", u.Statement.Version)
	s.publish(proto.EvTeamRoster, "", proto.TeamEventData{Team: l.name, Version: u.Statement.Version})
	s.teamGroupsPrune(context.Background(), l) // teamgroup.go
	return true, nil
}

// teamGenesis verifies roster version 1. With a genesis hash (from the invite
// link) it must match; without one (the bootstrap invite) the first genesis is
// trusted on first use only if it is validly self-signed by an admin device
// and lists this daemon's host key under an admin member. newGenesis reports
// that the hash must be saved in link.json.
func teamGenesis(genesis string, st team.SignedRoster, body []byte, ourHostKey string) (c *team.Chain, newGenesis bool, err error) {
	if genesis != "" {
		c, err = team.VerifyGenesis(st, body, genesis)
		return c, false, err
	}
	h, err := team.StatementHash(st.RosterStatement)
	if err != nil {
		return nil, false, err
	}
	if c, err = team.VerifyGenesis(st, body, h); err != nil {
		return nil, false, err
	}
	m, ok := c.Head().Body.MemberByHostKey(ourHostKey)
	if !ok || !m.IsAdmin() {
		return nil, false, fmt.Errorf("%w: the bootstrap genesis does not make this daemon's member an admin", team.ErrGenesis)
	}
	return c, true, nil
}

// teamHubCall runs one request on a fresh stream of the team tunnel.
func teamHubCall(ctx context.Context, tun *relayclient.Tunnel, op string, args, out any) error {
	st, err := tun.Open()
	if err != nil {
		return proto.Errorf(proto.CodeNotReady, "team: hub link is down: %v", err)
	}
	defer func() { _ = st.Close() }()
	dl := time.Now().Add(teamCallTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	_ = st.SetDeadline(dl)
	stop := context.AfterFunc(ctx, func() { _ = st.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	codec := proto.NewCodec(st)
	req, err := proto.NewRequest(op, args)
	if err != nil {
		return err
	}
	if err := codec.WriteRequest(req); err != nil {
		return proto.Errorf(proto.CodeNotReady, "team: hub %s: %v", op, err)
	}
	resp, err := codec.ReadResponse()
	if err != nil {
		return proto.Errorf(proto.CodeTimeout, "team: hub %s: no answer: %v", op, err)
	}
	if !resp.OK {
		return teamHubError(op, resp)
	}
	if out != nil && len(resp.Data) > 0 {
		if err := json.Unmarshal(resp.Data, out); err != nil {
			return proto.Errorf(proto.CodeInternal, "team: hub %s: bad answer: %v", op, err)
		}
	}
	return nil
}

// teamHubError maps a hub error onto a daemon error: known proto codes pass
// through, anything else is internal.
func teamHubError(op string, resp proto.Response) error {
	code := resp.Code
	switch code {
	case proto.CodeInvalid, proto.CodeNotFound, proto.CodeExists, proto.CodeForbidden, proto.CodeConflict,
		proto.CodeBusy, proto.CodeNotReady, proto.CodeTimeout:
	default:
		code = proto.CodeInternal
	}
	msg := resp.Error
	if msg == "" {
		msg = "error"
	}
	return proto.Errorf(code, "team: hub %s: %s", op, msg)
}
