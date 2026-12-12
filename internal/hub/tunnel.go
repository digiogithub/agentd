package hub

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

// caller is who speaks on a tunnel, resolved from its Noise static key
// against the current roster and the pending list.
type caller struct {
	hostKey   string // B64 X25519
	host      string // short id for logs and audit (relaywire.DeviceID), never the key
	user      string
	role      string
	pending   bool
	bootstrap bool // pending entry created by the bootstrap invite
}

func (c caller) admin() bool { return !c.pending && c.role == team.RoleAdmin }

func hostID(key string) string {
	b, err := team.DecodeB64(key)
	if err != nil {
		return "?"
	}
	return relaywire.DeviceID(b)
}

// identifyLocked resolves a host key (s.mu held): a roster host of a member
// that has not expired, else a pending member.
func (s *Server) identifyLocked(key string) (caller, bool) {
	c := caller{hostKey: key, host: hostID(key)}
	if s.chain != nil {
		if m, ok := s.chain.Head().Body.MemberByHostKey(key); ok {
			if m.Expired(s.now()) {
				return c, false
			}
			c.user, c.role = m.User, m.Role
			return c, true
		}
	}
	if p, ok := s.pending[key]; ok {
		c.user, c.role, c.pending, c.bootstrap = p.User, p.Role, true, p.Bootstrap
		return c, true
	}
	return c, false
}

// rosterHostLocked returns the user whose host key is listed in the roster
// head.
func (s *Server) rosterHostLocked(key string) (string, bool) {
	if s.chain == nil {
		return "", false
	}
	m, ok := s.chain.Head().Body.MemberByHostKey(key)
	if !ok {
		return "", false
	}
	return m.User, true
}

func (s *Server) identify(key string) (caller, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.identifyLocked(key)
}

// ServeTunnel runs one client tunnel (relaywire.HostLinkConfig.Serve):
// handshake, then the pairing exchange or the connected stream loop.
func (s *Server) ServeTunnel(ctx context.Context, c relaywire.MsgConn) {
	if !s.track() {
		_ = c.Close()
		return
	}
	defer s.wg.Done()
	var inv hubstore.Invite
	var code []byte
	hctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	sec, pub, hello, err := relaywire.ServerHandshake(hctx, c, s.key.Route(), s.key.DH, nil,
		func(pub []byte, h relaywire.Hello) relaywire.Decision {
			if h.Mode == relaywire.ModePair {
				var d relaywire.Decision
				inv, code, d = s.decidePair(ctx, h)
				return d
			}
			return s.decideConnect(team.EncodeB64(pub))
		})
	cancel()
	clear(code)
	if err != nil {
		var re *relaywire.RemoteError
		if errors.As(err, &re) {
			s.log.Info("hub: tunnel refused", "mode", hello.Mode, "host", relaywire.DeviceID(pub), "reason", re.Msg)
			if hello.Mode == relaywire.ModeConnect {
				s.auditf("connect_refused", map[string]any{"host": relaywire.DeviceID(pub), "reason": re.Msg})
			}
		}
		_ = c.Close()
		return
	}
	if hello.Mode == relaywire.ModePair {
		s.pair(ctx, sec, inv, team.EncodeB64(pub), hello)
		_ = sec.Close()
		return
	}
	s.serveConnected(ctx, sec, team.EncodeB64(pub))
}

func (s *Server) auditf(event string, fields map[string]any) {
	if err := s.audit.Write(event, fields); err != nil {
		s.log.Error("hub: audit", "err", err)
	}
}

func refuse(code, msg string) relaywire.Decision {
	return relaywire.Decision{Welcome: relaywire.Welcome{Code: code, Error: msg}}
}

// lockedOutLocked reports whether pairing is locked (s.mu held).
func (s *Server) lockedOutLocked(now time.Time) bool {
	keep := s.pairFailures[:0]
	for _, t := range s.pairFailures {
		if now.Sub(t) < team.PairFailWindow {
			keep = append(keep, t)
		}
	}
	s.pairFailures = keep
	return len(s.pairFailures) >= team.PairFailLimit
}

func (s *Server) pairFailure() {
	s.mu.Lock()
	s.pairFailures = append(s.pairFailures, s.now())
	s.mu.Unlock()
}

func (s *Server) decidePair(ctx context.Context, h relaywire.Hello) (hubstore.Invite, []byte, relaywire.Decision) {
	s.mu.Lock()
	locked := s.lockedOutLocked(s.now())
	hasRoster := s.chain != nil
	s.mu.Unlock()
	if locked {
		return hubstore.Invite{}, nil, refuse(proto.CodeBusy, "pairing locked after too many failures")
	}
	bad := func() (hubstore.Invite, []byte, relaywire.Decision) {
		s.pairFailure()
		return hubstore.Invite{}, nil, refuse(proto.CodeInvalid, "unknown, used or expired invite")
	}
	if !relaywire.ValidInviteID(h.Invite) {
		return bad()
	}
	inv, err := s.store.Invite(ctx, h.Invite)
	if err != nil || !inv.Live(s.now(), team.InviteFailBurn) || inv.Bootstrap == hasRoster {
		return bad()
	}
	code, err := openCode(s.key.DH.Private, inv.ID, inv.CodeSealed)
	if err != nil {
		s.log.Error("hub: invite code does not unseal (host key changed?)", "invite", inv.ID)
		return bad()
	}
	return inv, code, relaywire.Decision{PSK: code, Welcome: relaywire.Welcome{OK: true, Pending: true, Host: s.team}}
}

func (s *Server) decideConnect(key string) relaywire.Decision {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.identifyLocked(key)
	switch {
	case !ok:
		return refuse(proto.CodeForbidden, "not a member of this team")
	case len(s.tunnels[key]) >= TunnelsPerHost:
		return refuse(proto.CodeBusy, "too many connections from this host")
	}
	return relaywire.Decision{Welcome: relaywire.Welcome{OK: true, Pending: c.pending, Host: s.team}}
}

// clean keeps printable runes, at most n.
func clean(v string, n int) string {
	out := make([]rune, 0, len(v))
	for _, r := range v {
		if len(out) >= n {
			break
		}
		if unicode.IsPrint(r) {
			out = append(out, r)
		}
	}
	return strings.TrimSpace(string(out))
}

// pair reads the daemon's PairJoin, records the pending member and answers.
// A join that does not decrypt (wrong code) counts against the invite (burnt
// after team.InviteFailBurn) and the global pairing lock.
func (s *Server) pair(ctx context.Context, sec *relaywire.Secure, inv hubstore.Invite, key string, h relaywire.Hello) {
	host := hostID(key)
	rctx, cancel := context.WithTimeout(ctx, pairReadTimeout)
	var j team.PairJoin
	err := sec.RecvJSON(rctx, &j)
	cancel()
	if err != nil {
		s.pairFailure()
		n, ferr := s.store.FailInvite(context.Background(), inv.ID)
		burnt := ferr == nil && n >= team.InviteFailBurn
		s.log.Info("hub: pairing attempt failed", "invite", inv.ID, "burnt", burnt)
		s.auditf("pair_failed", map[string]any{"invite": inv.ID, "host": host, "burnt": burnt})
		return
	}
	deny := func(msg string) {
		_ = sec.SendJSON(ctx, team.PairReply{T: "denied", Team: s.team, Error: msg})
		s.auditf("pair_denied", map[string]any{"invite": inv.ID, "host": host, "reason": msg})
	}
	if j.T != "join" || !team.ValidUser(j.User) {
		deny("bad join: user must match [a-z0-9._-]{1,32}")
		return
	}
	display, label := clean(j.Display, 128), clean(j.HostLabel, 64)
	s.mu.Lock()
	memberUser, member := s.rosterHostLocked(key)
	_, alreadyPending := s.pending[key]
	full := !alreadyPending && len(s.pending) >= MaxPendingMembers
	s.mu.Unlock()
	switch {
	case member && memberUser != j.User:
		deny("this host is already a member of the team as @" + memberUser)
		return
	case full:
		deny("too many pending members")
		return
	}
	if _, err := s.store.UseInvite(ctx, inv.ID, team.InviteFailBurn); err != nil {
		deny("invite already used or expired")
		return
	}
	if member {
		// The host unlinked its daemon (team_unlink) while the roster still
		// lists it: it is admitted again as the member it already is, with
		// nothing for an admin to approve.
		s.log.Info("hub: member linked again", "user", j.User, "host", host)
		s.auditf("pair_again", map[string]any{"invite": inv.ID, "host": host, "user": j.User})
		_ = sec.SendJSON(ctx, team.PairReply{T: "pending", Team: s.team})
		return
	}
	pm := hubstore.PendingMember{HostKey: key, User: j.User, Display: display, HostLabel: label,
		Platform: clean(h.Platform, 32), Role: inv.Role, InviteID: inv.ID, RequestedAt: s.now(), Bootstrap: inv.Bootstrap}
	if err := s.store.PutPendingMember(ctx, pm); err != nil {
		s.log.Error("hub: store pending member", "err", err)
		deny("internal error")
		return
	}
	s.mu.Lock()
	s.pending[key] = pm
	s.mu.Unlock()
	s.log.Info("hub: pending member", "user", j.User, "host", host, "role", inv.Role, "bootstrap", inv.Bootstrap)
	s.auditf("pair", map[string]any{"invite": inv.ID, "host": host, "user": j.User, "role": inv.Role, "bootstrap": inv.Bootstrap})
	_ = sec.SendJSON(ctx, team.PairReply{T: "pending", Team: s.team, Role: inv.Role})
	s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventMemberChanged}, admins: true, about: j.User},
		team.MemberChangedEvent{User: j.User, Pending: true})
}

// serveConnected runs the stream loop of a connected tunnel.
func (s *Server) serveConnected(ctx context.Context, sec *relaywire.Secure, key string) {
	m := relaywire.NewServerMux(sec)
	s.mu.Lock()
	c, ok := s.identifyLocked(key)
	if ok {
		if s.tunnels[key] == nil {
			s.tunnels[key] = map[*relaywire.Mux]struct{}{}
		}
		s.tunnels[key][m] = struct{}{}
	}
	s.mu.Unlock()
	if !ok { // removed between the handshake and now
		_ = m.Close()
		return
	}
	s.leaseHostUp(key)
	s.log.Info("hub: member connected", "user", c.user, "host", c.host, "pending", c.pending)
	s.auditf("connect", map[string]any{"user": c.user, "host": c.host, "pending": c.pending})
	defer func() {
		_ = m.Close()
		s.mu.Lock()
		delete(s.tunnels[key], m)
		gone := len(s.tunnels[key]) == 0
		if gone {
			delete(s.tunnels, key)
		}
		s.mu.Unlock()
		if gone {
			s.leaseHostDown(key)
		}
		s.log.Info("hub: member disconnected", "user", c.user, "host", c.host)
		s.auditf("disconnect", map[string]any{"user": c.user, "host": c.host})
	}()
	go func() {
		select {
		case <-ctx.Done():
			_ = m.Close()
		case <-m.Done():
		}
	}()
	for {
		st, err := m.Accept(ctx)
		if err != nil {
			return
		}
		if !s.track() {
			_ = st.Close()
			return
		}
		go func() {
			defer s.wg.Done()
			s.serveStream(ctx, st, key)
		}()
	}
}

// closeRemovedLocked collects the tunnels of host keys that are neither
// roster hosts nor pending any more (s.mu held).
func (s *Server) closeRemovedLocked() []*relaywire.Mux {
	var out []*relaywire.Mux
	for key, set := range s.tunnels {
		if _, ok := s.identifyLocked(key); ok {
			continue
		}
		for m := range set {
			out = append(out, m)
		}
	}
	return out
}
