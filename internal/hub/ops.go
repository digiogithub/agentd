package hub

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

// streamWriteTimeout bounds one response or event write on a stream.
const streamWriteTimeout = 10 * time.Second

// pendingOps are the only ops a pending member may call (design §7); the
// bootstrap pending member may also propose the genesis roster.
var pendingOps = map[string]bool{team.OpHello: true, team.OpSubscribe: true, team.OpDeviceAdd: true}

// serveStream answers requests on one mux stream, newline JSON like the
// daemon socket. subscribe turns the stream into an event stream.
func (s *Server) serveStream(ctx context.Context, st net.Conn, key string) {
	defer st.Close()
	codec := proto.NewCodec(st)
	for {
		req, err := codec.ReadRequest()
		if err != nil {
			return
		}
		c, ok := s.identify(key)
		if !ok {
			_ = st.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
			_ = codec.WriteResponse(proto.ErrorResponse(proto.Errorf(proto.CodeForbidden, "not a member of this team")))
			return
		}
		if req.Op == team.OpSubscribe {
			s.subscribe(st, codec, req, key)
			return
		}
		data, err := s.dispatch(ctx, c, req)
		var resp proto.Response
		if err == nil {
			resp, err = proto.OKResponse(data)
		}
		if err != nil {
			resp = proto.ErrorResponse(classify(err))
		}
		_ = st.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
		if codec.WriteResponse(resp) != nil {
			return
		}
	}
}

// classify gives an uncoded error the internal code (details stay in logs).
func classify(err error) error {
	var ce *proto.CodedError
	if errors.As(err, &ce) {
		return err
	}
	return &proto.CodedError{Code: proto.CodeInternal, Msg: "internal error", Err: err}
}

func (s *Server) dispatch(ctx context.Context, c caller, req proto.Request) (any, error) {
	if c.pending && !pendingOps[req.Op] && !(req.Op == team.OpRosterPropose && c.bootstrap) {
		return nil, proto.Errorf(proto.CodeForbidden, "%s: not available until an admin-signed roster lists this host", req.Op)
	}
	var (
		out any
		err error
	)
	switch req.Op {
	case team.OpHello:
		var a team.HelloArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.hello(ctx, c, a)
		}
	case team.OpInvite:
		var a team.InviteArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.invite(ctx, c, a)
		}
	case team.OpPending:
		out, err = s.pendingList(ctx, c)
	case team.OpRosterPropose:
		var a team.RosterProposeArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.rosterPropose(ctx, c, a)
		}
	case team.OpDeviceAdd:
		var a team.DeviceAddArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.deviceAdd(ctx, c, a)
		}
	case team.OpJoin:
		var a team.JoinArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.join(ctx, c, a)
		}
	case team.OpLeave:
		var a team.LeaveArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.leave(ctx, c, a)
		}
	case team.OpPost:
		var a team.PostArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.post(ctx, c, a)
		}
	case team.OpAck:
		var a team.AckArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.ack(ctx, c, a)
		}
	case team.OpPendingMsgs:
		var a team.PendingMsgsArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.pendingMsgs(ctx, c, a)
		}
	case team.OpPublish:
		var a team.PublishArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.publish(ctx, c, a)
		}
	case team.OpBoard:
		var a team.BoardArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.board(ctx, c, a)
		}
	case team.OpAgents:
		var a team.AgentsArgs
		if err = req.DecodeArgs(&a); err == nil {
			out, err = s.agents(ctx, c, a)
		}
	default:
		var ok bool
		if out, ok, err = s.asksDispatch(ctx, c, req); !ok { // asks.go
			if out, ok, err = s.leasesDispatch(ctx, c, req); !ok { // leases.go
				if out, ok, err = s.groupsDispatch(ctx, c, req); !ok { // groups.go
					return nil, proto.Errorf(proto.CodeInvalid, "unknown op %q", req.Op)
				}
			}
		}
	}
	if err != nil {
		if proto.CodeOf(err) == "" {
			s.log.Error("hub: op failed", "op", req.Op, "user", c.user, "err", err)
		}
		return nil, err
	}
	return out, nil
}

// ---- hello ----

func (s *Server) hello(ctx context.Context, c caller, a team.HelloArgs) (team.HelloResult, error) {
	if a.V != team.ProtocolVersion {
		return team.HelloResult{}, proto.Errorf(proto.CodeInvalid, "hello: unsupported protocol version %d (this hub speaks %d)", a.V, team.ProtocolVersion)
	}
	res := team.HelloResult{V: team.ProtocolVersion, User: c.user, Pending: c.pending, Epoch: s.epoch, Seq: s.bus.lastSeq()}
	if c.pending {
		return res, nil // no roster content before the roster lists this host
	}
	rows, err := s.store.Rosters(ctx, a.RosterVersion)
	if err != nil {
		return res, err
	}
	size := 0
	for i, r := range rows {
		if i > 0 && size+len(r.Body) > helloBudget {
			res.More = true
			break
		}
		u, err := rosterUpdate(r)
		if err != nil {
			return res, err
		}
		size += len(r.Body)
		res.Rosters = append(res.Rosters, u)
	}
	if n := len(res.Rosters); n > 0 {
		res.Roster = &res.Rosters[n-1]
	}
	return res, nil
}

func rosterUpdate(r hubstore.Roster) (team.RosterUpdate, error) {
	var st team.SignedRoster
	if err := json.Unmarshal(r.Statement, &st); err != nil {
		return team.RosterUpdate{}, err
	}
	return team.RosterUpdate{Statement: st, Body: team.EncodeB64(r.Body)}, nil
}

// ---- subscribe ----

// matcher selects the events a tunnel's caller may see, resolved at publish
// time (roster changes apply at once). Pending callers only see member.changed
// about themselves (the one that tells them they were listed).
func (s *Server) matcher(key string) func(ringEntry) bool {
	return func(e ringEntry) bool {
		c, ok := s.identify(key)
		switch {
		case !ok:
			return false
		case e.admins && !c.admin():
			return false
		case e.to != "" && e.to != c.user:
			return false
		case e.host != "" && e.host != key:
			return false
		case c.pending:
			return e.ev.Kind == team.EventMemberChanged && !e.admins && e.about == c.user
		}
		return true
	}
}

func (s *Server) subscribe(st net.Conn, codec *proto.Codec, req proto.Request, key string) {
	write := func(v any, d time.Duration) bool {
		_ = st.SetWriteDeadline(time.Now().Add(d))
		return codec.WriteJSON(v) == nil
	}
	fail := func(err error) { write(proto.ErrorResponse(err), streamWriteTimeout) }
	var a team.SubscribeArgs
	if err := req.DecodeArgs(&a); err != nil {
		fail(err)
		return
	}
	if a.SinceSeq > 0 && a.Epoch == "" {
		fail(proto.Errorf(proto.CodeInvalid, "subscribe: since_seq needs epoch"))
		return
	}
	sub, seq := s.bus.subscribe(s.matcher(key), a.SinceSeq, a.Epoch)
	if sub == nil {
		fail(proto.Errorf(proto.CodeNotReady, "hub is shutting down"))
		return
	}
	defer s.bus.unsubscribe(sub)
	ok, err := proto.OKResponse(team.SubscribeResult{Epoch: s.epoch, Seq: seq})
	if err != nil || !write(ok, streamWriteTimeout) {
		return
	}
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		buf := make([]byte, 512)
		for {
			if _, err := codec.Reader().Read(buf); err != nil {
				return
			}
		}
	}()
	defer func() { _ = st.Close(); <-gone }()
	if sub.firstResync != "" && !write(s.bus.control(team.EventResync, team.ResyncEvent{Reason: sub.firstResync}), streamWriteTimeout) {
		return
	}
	for _, ev := range sub.replay {
		if !write(ev, streamWriteTimeout) {
			return
		}
	}
	hb := s.cfg.HeartbeatInterval
	if hb <= 0 {
		hb = DefaultHeartbeat
	}
	tick := time.NewTicker(hb)
	defer tick.Stop()
	for {
		select {
		case ev := <-sub.ch:
			if ev.Seq != 0 && ev.Seq <= seq {
				continue // already reported by the replay or before the subscription
			}
			if !write(ev, streamWriteTimeout) {
				return
			}
		case <-tick.C:
			if !write(s.bus.control(team.EventHeartbeat, nil), streamWriteTimeout) {
				return
			}
		case <-sub.quit:
			for drained := false; !drained; {
				select {
				case ev := <-sub.ch:
					if ev.Seq > seq && !write(ev, byeTimeout) {
						return
					}
				default:
					drained = true
				}
			}
			write(s.bus.control(team.EventBye, nil), byeTimeout)
			return
		case <-gone:
			return
		}
	}
}

// ---- invite / pending ----

func (s *Server) invite(ctx context.Context, c caller, a team.InviteArgs) (team.InviteResult, error) {
	if !c.admin() {
		return team.InviteResult{}, proto.Errorf(proto.CodeForbidden, "invite: only admins invite")
	}
	role := a.Role
	if role == "" {
		role = team.RoleMember
	}
	switch role {
	case team.RoleAdmin, team.RoleMember, team.RoleObserver, team.RoleGuest:
	default:
		return team.InviteResult{}, proto.Errorf(proto.CodeInvalid, "invite: bad role %q", role)
	}
	ttl := DefaultInviteTTL
	if a.TTL != "" {
		d, err := team.ParseDuration(a.TTL)
		if err != nil || d <= 0 || d > MaxInviteTTL {
			return team.InviteResult{}, proto.Errorf(proto.CodeInvalid, "invite: ttl must be a duration in (0, %s]", MaxInviteTTL)
		}
		ttl = d
	}
	if err := relaywire.CheckRelayURL(s.relayURL); err != nil {
		return team.InviteResult{}, proto.Errorf(proto.CodeNotReady, "invite: the hub has no usable relay URL")
	}
	genesis := s.Genesis()
	inv, exp, err := newInvite(ctx, s.store, s.key, s.relayURL, s.team, genesis, role, ttl, false, s.now())
	if err != nil {
		return team.InviteResult{}, err
	}
	s.log.Info("hub: invite created", "by", c.user, "invite", inv.ID, "role", role)
	s.auditf("invite", map[string]any{"by": c.user, "host": c.host, "id": inv.ID, "role": role, "expires": team.FormatTime(exp)})
	return team.InviteResult{ID: inv.ID, Link: inv.String(), Expires: team.FormatTime(exp)}, nil
}

func (s *Server) pendingList(ctx context.Context, c caller) (team.PendingResult, error) {
	if !c.admin() {
		return team.PendingResult{}, proto.Errorf(proto.CodeForbidden, "pending: admins only")
	}
	pm, err := s.store.PendingMembers(ctx)
	if err != nil {
		return team.PendingResult{}, err
	}
	pd, err := s.store.PendingDevices(ctx)
	if err != nil {
		return team.PendingResult{}, err
	}
	res := team.PendingResult{Members: []team.PendingMember{}, Devices: []team.PendingDevice{}}
	byUser := map[string][]team.PendingDevice{}
	for _, d := range pd {
		w := team.PendingDevice{User: d.User, KID: d.KID, Pub: d.Pub, Name: d.Name, HW: d.HW, Level: d.Level,
			Since: team.FormatTime(d.RequestedAt)}
		res.Devices = append(res.Devices, w)
		byUser[d.User] = append(byUser[d.User], w)
	}
	for _, m := range pm {
		res.Members = append(res.Members, team.PendingMember{User: m.User, Display: m.Display, HostLabel: m.HostLabel,
			Platform: m.Platform, Role: m.Role, HostKey: m.HostKey, Devices: byUser[m.User], Since: team.FormatTime(m.RequestedAt)})
	}
	return res, nil
}

// ---- roster_propose ----

func rosterCode(err error) string {
	switch {
	case errors.Is(err, team.ErrRosterOlder), errors.Is(err, team.ErrRosterEqual),
		errors.Is(err, team.ErrRosterFork), errors.Is(err, team.ErrRosterGap):
		return proto.CodeConflict
	case errors.Is(err, team.ErrNotAdmin), errors.Is(err, team.ErrBadSignature), errors.Is(err, team.ErrUnknownKID):
		return proto.CodeForbidden
	}
	return proto.CodeInvalid
}

func (s *Server) rosterPropose(ctx context.Context, c caller, a team.RosterProposeArgs) (team.RosterProposeResult, error) {
	st := a.Roster.Statement
	refused := func(code, msg string) (team.RosterProposeResult, error) {
		s.log.Info("hub: roster refused", "by", c.user, "version", st.Version, "reason", msg)
		s.auditf("roster_refused", map[string]any{"by": c.user, "host": c.host, "version": st.Version, "code": code, "reason": msg})
		return team.RosterProposeResult{}, proto.Errorf(code, "roster_propose: %s", msg)
	}
	body, err := team.DecodeB64(a.Roster.Body)
	if err != nil || len(body) == 0 || len(body) > team.MaxRosterBytes {
		return refused(proto.CodeInvalid, "body is not base64url of 1..1 MiB")
	}
	if st.Team != s.team {
		return refused(proto.CodeInvalid, "roster is for another team")
	}
	s.proposeMu.Lock()
	defer s.proposeMu.Unlock()
	s.mu.Lock()
	cur := s.chain
	s.mu.Unlock()

	var next *team.Chain
	if cur == nil {
		if !c.pending || !c.bootstrap {
			return refused(proto.CodeForbidden, "no roster yet: only the daemon that redeemed the bootstrap invite proposes the genesis")
		}
		genesis, err := team.StatementHash(st.RosterStatement)
		if err != nil {
			return refused(proto.CodeInvalid, err.Error())
		}
		ch, err := team.VerifyGenesis(st, body, genesis)
		if err != nil {
			return refused(rosterCode(err), err.Error())
		}
		hb := ch.Head().Body
		m, ok := hb.MemberByHostKey(c.hostKey)
		if !ok || !m.IsAdmin() || m.User != c.user {
			return refused(proto.CodeInvalid, "the genesis must list this daemon's host key under user "+c.user+" with role admin")
		}
		if signer, _, ok := hb.DeviceByKID(st.KID); !ok || signer.User != m.User {
			return refused(proto.CodeInvalid, "the genesis must be signed by an admin device of "+c.user)
		}
		next = ch
	} else {
		if !c.admin() {
			return refused(proto.CodeForbidden, "only admins propose roster updates")
		}
		cp := *cur // Accept replaces the head pointer: work on a copy
		if err := cp.Accept(st, body); err != nil {
			return refused(rosterCode(err), err.Error())
		}
		next = &cp
	}
	head := next.Head()

	// Pending entries the new roster now lists.
	var dropKeys, dropKIDs []string
	s.mu.Lock()
	for k := range s.pending {
		if _, ok := head.Body.MemberByHostKey(k); ok {
			dropKeys = append(dropKeys, k)
		}
	}
	s.mu.Unlock()
	pd, err := s.store.PendingDevices(ctx)
	if err != nil {
		return team.RosterProposeResult{}, err
	}
	for _, d := range pd {
		if _, _, ok := head.Body.DeviceByKID(d.KID); ok {
			dropKIDs = append(dropKIDs, d.KID)
		}
	}
	stJSON, err := json.Marshal(st)
	if err != nil {
		return team.RosterProposeResult{}, err
	}
	if err := s.store.AcceptRoster(ctx, hubstore.Roster{Version: st.Version, Statement: stJSON, Body: head.Raw},
		next.Genesis(), dropKeys, dropKIDs); err != nil {
		if errors.Is(err, hubstore.ErrConflict) {
			return refused(proto.CodeConflict, err.Error())
		}
		return team.RosterProposeResult{}, err
	}

	s.mu.Lock()
	var old *team.RosterBody
	if cur != nil {
		old = &cur.Head().Body
	}
	s.chain = next
	for _, k := range dropKeys {
		delete(s.pending, k)
	}
	closing := s.closeRemovedLocked()
	s.mu.Unlock()
	for _, m := range closing {
		_ = m.Close()
	}
	s.groupsRoster(ctx, &head.Body) // before pruneJoins: joins follow the new memberships
	s.pruneJoins(ctx, &head.Body)
	s.asksRoster(ctx, &head.Body)
	s.leasesRoster(ctx, &head.Body)
	s.log.Info("hub: roster accepted", "by", c.user, "version", st.Version, "members", len(head.Body.Members), "closed_tunnels", len(closing))
	s.auditf("roster_accepted", map[string]any{"by": c.user, "host": c.host, "version": st.Version, "kid": st.KID,
		"hash": head.Hash(), "members": len(head.Body.Members)})

	upd := team.RosterUpdate{Statement: st, Body: team.EncodeB64(head.Raw)}
	s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventRoster}}, upd)
	for _, ch := range memberChanges(old, &head.Body) {
		s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventMemberChanged}, about: ch.User}, ch)
	}
	return team.RosterProposeResult{Version: st.Version}, nil
}

// memberChanges lists added, changed and removed members between two rosters.
func memberChanges(old, cur *team.RosterBody) []team.MemberChangedEvent {
	var out []team.MemberChangedEvent
	prev := map[string][]byte{}
	if old != nil {
		for _, m := range old.Members {
			b, _ := json.Marshal(m)
			prev[m.User] = b
		}
	}
	for _, m := range cur.Members {
		b, _ := json.Marshal(m)
		if p, ok := prev[m.User]; !ok || string(p) != string(b) {
			out = append(out, team.MemberChangedEvent{User: m.User})
		}
		delete(prev, m.User)
	}
	if old != nil {
		for _, m := range old.Members {
			if _, gone := prev[m.User]; gone {
				out = append(out, team.MemberChangedEvent{User: m.User, Removed: true})
			}
		}
	}
	return out
}

// ---- device_add ----

func (s *Server) deviceAdd(ctx context.Context, c caller, a team.DeviceAddArgs) (team.DeviceAddResult, error) {
	spki, err := team.DecodeB64(a.Pub)
	if err != nil {
		return team.DeviceAddResult{}, proto.Errorf(proto.CodeInvalid, "device_add: pub is not base64url")
	}
	if _, err := team.ParsePublicKey(spki); err != nil {
		return team.DeviceAddResult{}, proto.Errorf(proto.CodeInvalid, "device_add: %v", err)
	}
	switch a.Level {
	case "", team.LevelStrongBox, team.LevelTEE, team.LevelSE, team.LevelSoftware:
	default:
		return team.DeviceAddResult{}, proto.Errorf(proto.CodeInvalid, "device_add: bad level %q", a.Level)
	}
	kid := team.KeyID(spki)
	s.mu.Lock()
	var owner string
	if s.chain != nil {
		if m, _, ok := s.chain.Head().Body.DeviceByKID(kid); ok {
			owner = m.User
		}
	}
	s.mu.Unlock()
	switch {
	case owner == c.user:
		return team.DeviceAddResult{KID: kid, State: "active"}, nil
	case owner != "":
		return team.DeviceAddResult{}, proto.Errorf(proto.CodeConflict, "device_add: this key belongs to another member")
	}
	pd, err := s.store.PendingDevices(ctx)
	if err != nil {
		return team.DeviceAddResult{}, err
	}
	known := false
	for _, d := range pd {
		known = known || d.KID == kid
	}
	if !known && len(pd) >= MaxPendingDevices {
		return team.DeviceAddResult{}, proto.Errorf(proto.CodeBusy, "device_add: too many pending devices")
	}
	err = s.store.PutPendingDevice(ctx, hubstore.PendingDevice{KID: kid, User: c.user, Pub: team.EncodeB64(spki),
		Name: clean(a.Name, 64), HW: a.HW, Level: a.Level, HostKey: c.hostKey, RequestedAt: s.now()})
	if errors.Is(err, hubstore.ErrConflict) {
		return team.DeviceAddResult{}, proto.Errorf(proto.CodeConflict, "device_add: this key is pending for another user")
	}
	if err != nil {
		return team.DeviceAddResult{}, err
	}
	s.log.Info("hub: pending device", "user", c.user, "kid", kid, "hw", a.HW)
	s.auditf("device_add", map[string]any{"user": c.user, "host": c.host, "kid": kid, "hw": a.HW, "level": a.Level})
	s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventMemberChanged}, admins: true, about: c.user},
		team.MemberChangedEvent{User: c.user, Pending: true, Device: kid})
	return team.DeviceAddResult{KID: kid, State: "pending"}, nil
}
