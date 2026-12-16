package hub

// Channels (design §8 join/leave/post/ack, §9, §11, §14), story AGED-US-0057.
//
// Membership: a member daemon records which of its user's sessions joined
// which channels, with caps and a delivery mode (op join replaces the
// session's record, op leave removes channels or the whole record). Joins are
// kept per user + session, remember the tunnel host key that made them (copies
// for that session are routed to that host only) and are pruned when a roster
// removes the member or the channel.
//
// Posts: `from` must be a session the caller joined (namespace rule), the
// target is team-relative (#channel, <user>/<session>, @user). Every recipient
// copy gets a hub seq and gid "h<epoch>-<seq>", is stored in hubstore until
// acked (and until retention after that, so a reply_to can be mapped back to
// the original poster's client gid) and is announced by a msg event to the
// recipient user's tunnels. Daemons fetch what they missed with pending_msgs
// (pinned by implementation) and ack with ack {seqs}.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// Rate windows.
const (
	rateWindow     = time.Minute
	purgeInterval  = time.Hour
	maxSeqsPerAck  = 1000
	maxChannelsPer = team.MaxChannels
)

// hubJoin is one joined session.
type hubJoin struct {
	user, session, hostKey string
	channels               []string
	caps                   []string
	delivery               string
	group                  string // the one group the session joined ("" = none; design §18.7)
	joinedAt               time.Time
}

func (j *hubJoin) has(cap string) bool { return cap == team.CapRead || slices.Contains(j.caps, cap) }

func (j *hubJoin) in(channel string) bool { return slices.Contains(j.channels, channel) }

func (j *hubJoin) result() team.JoinResult {
	return team.JoinResult{Session: j.session, Channels: append([]string{}, j.channels...),
		Caps: append([]string{}, j.caps...), Delivery: j.delivery, Group: j.group}
}

func (j *hubJoin) record() hubstore.Join {
	return hubstore.Join{User: j.user, Session: j.session, HostKey: j.hostKey, Channels: j.channels, Caps: j.caps,
		Delivery: j.delivery, Group: j.group, JoinedAt: j.joinedAt}
}

// chanState is the channel side of the server (its own lock: never held
// together with Server.mu).
type chanState struct {
	mu       sync.Mutex
	joins    map[string]map[string]*hubJoin // user -> session
	sessRate map[string][]time.Time         // "user/session" -> post times
	userRate map[string][]time.Time
	pairs    map[string][]time.Time // pairKey -> message times
	paused   map[string]time.Time   // pairKey -> until
}

func (cs *chanState) init() {
	if cs.joins == nil {
		cs.joins = map[string]map[string]*hubJoin{}
		cs.sessRate = map[string][]time.Time{}
		cs.userRate = map[string][]time.Time{}
		cs.pairs = map[string][]time.Time{}
		cs.paused = map[string]time.Time{}
	}
}

func (cs *chanState) get(user, session string) *hubJoin {
	if m := cs.joins[user]; m != nil {
		return m[session]
	}
	return nil
}

func pairKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "|" + b
}

// prune keeps the times not older than window.
func prune(ts []time.Time, now time.Time, window time.Duration) []time.Time {
	keep := ts[:0]
	for _, t := range ts {
		if now.Sub(t) < window {
			keep = append(keep, t)
		}
	}
	return keep
}

// loadJoins restores the joins (Open).
func (s *Server) loadJoins(ctx context.Context) error {
	js, err := s.store.Joins(ctx)
	if err != nil {
		return err
	}
	s.ch.mu.Lock()
	defer s.ch.mu.Unlock()
	s.ch.init()
	for _, j := range js {
		if s.ch.joins[j.User] == nil {
			s.ch.joins[j.User] = map[string]*hubJoin{}
		}
		s.ch.joins[j.User][j.Session] = &hubJoin{user: j.User, session: j.Session, hostKey: j.HostKey,
			channels: j.Channels, caps: j.Caps, delivery: j.Delivery, group: j.Group, joinedAt: j.JoinedAt}
	}
	return nil
}

// head returns the roster head body (nil before the genesis).
func (s *Server) head() *team.RosterBody {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chain == nil {
		return nil
	}
	b := s.chain.Head().Body
	return &b
}

// member returns the caller's roster entry.
func (s *Server) member(c caller) (*team.RosterBody, *team.Member, error) {
	b := s.head()
	if b == nil {
		return nil, nil, proto.Errorf(proto.CodeNotReady, "the team has no roster yet")
	}
	m, ok := b.MemberByUser(c.user)
	if !ok || m.Expired(s.now()) {
		return nil, nil, proto.Errorf(proto.CodeForbidden, "not a member of this team")
	}
	return b, m, nil
}

func normCaps(in []string) ([]string, error) {
	if len(in) == 0 {
		in = team.DefaultCaps
	}
	set := map[string]bool{team.CapRead: true}
	for _, c := range in {
		if !team.ValidCap(c) {
			return nil, proto.Errorf(proto.CodeInvalid, "join: unknown cap %q", c)
		}
		set[c] = true
	}
	out := make([]string, 0, len(set))
	for c := range set {
		out = append(out, c)
	}
	sort.Strings(out)
	return out, nil
}

// ---- join / leave ----

func (s *Server) join(ctx context.Context, c caller, a team.JoinArgs) (team.JoinResult, error) {
	_, m, err := s.member(c)
	if err != nil {
		return team.JoinResult{}, err
	}
	if !team.ValidSession(a.Session) {
		return team.JoinResult{}, proto.Errorf(proto.CodeInvalid, "join: bad session name %q", a.Session)
	}
	if len(a.Channels) == 0 || len(a.Channels) > maxChannelsPer {
		return team.JoinResult{}, proto.Errorf(proto.CodeInvalid, "join: 1..%d channels", maxChannelsPer)
	}
	if a.Group != "" && !team.ValidName(a.Group) {
		return team.JoinResult{}, proto.Errorf(proto.CodeInvalid, "join: bad group name %q", a.Group)
	}
	var chans []string
	for _, name := range a.Channels {
		if !slices.Contains(chans, name) {
			chans = append(chans, name)
		}
	}
	sort.Strings(chans)
	// Channels (implicit group channels included) and the group (§18.7).
	var jerr error
	s.withGroups(func(gs *team.GroupState) {
		if gs == nil {
			jerr = proto.Errorf(proto.CodeNotReady, "join: the team has no roster yet")
			return
		}
		if err := gs.CheckSessionJoin(c.user, a.Group, chans); err != nil {
			jerr = groupErr("join", err)
		}
	})
	if jerr != nil {
		return team.JoinResult{}, jerr
	}
	caps, err := normCaps(a.Caps)
	if err != nil {
		return team.JoinResult{}, err
	}
	if !m.CanAct() {
		for _, cp := range caps {
			if cp != team.CapRead && cp != team.CapBoard {
				return team.JoinResult{}, proto.Errorf(proto.CodeForbidden, "join: an %s cannot have cap %s", m.Role, cp)
			}
		}
	}
	switch a.Delivery {
	case "", team.DeliveryMentions, team.DeliveryDigest, team.DeliveryAll:
	default:
		return team.JoinResult{}, proto.Errorf(proto.CodeInvalid, "join: unknown delivery %q", a.Delivery)
	}
	j := &hubJoin{user: c.user, session: a.Session, hostKey: c.hostKey, channels: chans, caps: caps,
		delivery: a.Delivery, group: a.Group, joinedAt: s.now()}
	s.ch.mu.Lock()
	s.ch.init()
	if s.ch.joins[c.user] == nil {
		s.ch.joins[c.user] = map[string]*hubJoin{}
	}
	if _, ok := s.ch.joins[c.user][a.Session]; !ok && len(s.ch.joins[c.user]) >= team.MaxJoinedSessions {
		s.ch.mu.Unlock()
		return team.JoinResult{}, proto.Errorf(proto.CodeBusy, "join: at most %d joined sessions per member", team.MaxJoinedSessions)
	}
	s.ch.mu.Unlock()
	if err := s.store.PutJoin(ctx, j.record()); err != nil {
		return team.JoinResult{}, err
	}
	s.ch.mu.Lock()
	if s.ch.joins[c.user] == nil {
		s.ch.joins[c.user] = map[string]*hubJoin{}
	}
	s.ch.joins[c.user][a.Session] = j
	s.ch.mu.Unlock()
	s.leasesJoined(ctx, c.user, a.Session, c.hostKey, j.has(team.CapResources))
	s.boardGC(ctx)
	fields := map[string]any{"user": c.user, "host": c.host, "session": a.Session, "channels": chans, "caps": caps}
	if a.Group != "" {
		fields["group"] = a.Group
	}
	s.auditf("join", fields)
	return j.result(), nil
}

func (s *Server) leave(ctx context.Context, c caller, a team.LeaveArgs) (team.JoinResult, error) {
	if !team.ValidSession(a.Session) {
		return team.JoinResult{}, proto.Errorf(proto.CodeInvalid, "leave: bad session name %q", a.Session)
	}
	s.ch.mu.Lock()
	s.ch.init()
	j := s.ch.get(c.user, a.Session)
	var keep *hubJoin
	if j != nil && len(a.Channels) > 0 {
		cp := *j
		cp.channels = slices.DeleteFunc(slices.Clone(j.channels), func(ch string) bool { return slices.Contains(a.Channels, ch) })
		if len(cp.channels) > 0 {
			keep = &cp
		}
	}
	s.ch.mu.Unlock()
	if j == nil {
		return team.JoinResult{Session: a.Session, Channels: []string{}, Caps: []string{}}, nil
	}
	var err error
	if keep != nil {
		err = s.store.PutJoin(ctx, keep.record())
	} else {
		err = s.store.DeleteJoin(ctx, c.user, a.Session)
	}
	if err != nil {
		return team.JoinResult{}, err
	}
	s.ch.mu.Lock()
	if keep != nil {
		s.ch.joins[c.user][a.Session] = keep
	} else if m := s.ch.joins[c.user]; m != nil {
		delete(m, a.Session)
		if len(m) == 0 {
			delete(s.ch.joins, c.user)
		}
	}
	s.ch.mu.Unlock()
	if keep == nil {
		s.asksSessionGone(ctx, c.user, a.Session)
		s.leasesSessionGone(ctx, c.user, a.Session, "session left")
	}
	s.boardGC(ctx)
	s.auditf("leave", map[string]any{"user": c.user, "host": c.host, "session": a.Session, "channels": a.Channels})
	if keep != nil {
		return keep.result(), nil
	}
	return team.JoinResult{Session: a.Session, Channels: []string{}, Caps: []string{}}, nil
}

// pruneJoins applies the roster head b and the group state to the joins:
// removed members lose everything (joins and queued copies); a session whose
// owner is no longer an effective member of its group loses the group and
// that group's channels (team-wide channels stay, design §18.7); channels gone,
// no longer readable or of another group leave the join; a join left with no
// channel is removed. Called after every accepted roster version and after a
// group statement that ended a membership.
func (s *Server) pruneJoins(ctx context.Context, b *team.RosterBody) {
	type change struct {
		old, j  *hubJoin // j nil = removed
		removed bool
	}
	// Snapshot, decide with the group state, then apply what did not change
	// meanwhile (the locks are never nested, see groups.go).
	s.ch.mu.Lock()
	s.ch.init()
	var snap []*hubJoin
	for _, sessions := range s.ch.joins {
		for _, j := range sessions {
			snap = append(snap, j)
		}
	}
	s.ch.mu.Unlock()
	var changes []change
	gone := map[string]bool{}
	s.withGroups(func(gs *team.GroupState) {
		for _, j := range snap {
			m, ok := b.MemberByUser(j.user)
			if !ok {
				gone[j.user] = true
				continue
			}
			group := j.group
			if group != "" && (gs == nil || !gs.IsMember(j.user, group)) {
				group = ""
			}
			keep := slices.DeleteFunc(slices.Clone(j.channels), func(ch string) bool {
				if gs == nil {
					c, ok := b.ChannelByName(ch)
					return !ok || c.Group != "" || !c.CanRead(j.user)
				}
				c, ok := gs.ChannelByName(ch)
				return !ok || (c.Group != "" && c.Group != group) || !gs.CanRead(j.user, ch)
			})
			caps := j.caps
			if !m.CanAct() {
				caps = slices.DeleteFunc(slices.Clone(caps), func(cp string) bool { return cp != team.CapRead && cp != team.CapBoard })
			}
			switch {
			case len(keep) == 0:
				changes = append(changes, change{old: j, removed: true})
			case len(keep) != len(j.channels) || len(caps) != len(j.caps) || group != j.group:
				cp := *j
				cp.channels, cp.caps, cp.group = keep, caps, group
				changes = append(changes, change{old: j, j: &cp})
			}
		}
	})
	var applied []change
	var goneUsers []string
	s.ch.mu.Lock()
	for u := range gone {
		if _, ok := s.ch.joins[u]; ok {
			delete(s.ch.joins, u)
		}
		goneUsers = append(goneUsers, u)
	}
	for _, ch := range changes {
		sessions := s.ch.joins[ch.old.user]
		if sessions == nil || sessions[ch.old.session] != ch.old {
			continue // replaced or left meanwhile: that write already used the current state
		}
		if ch.removed {
			delete(sessions, ch.old.session)
			if len(sessions) == 0 {
				delete(s.ch.joins, ch.old.user)
			}
		} else {
			sessions[ch.old.session] = ch.j
		}
		applied = append(applied, ch)
	}
	s.ch.mu.Unlock()
	sort.Strings(goneUsers)
	for _, u := range goneUsers {
		if err := s.store.DeleteUser(ctx, u); err != nil {
			s.log.Error("hub: drop removed member's joins", "user", u, "err", err)
		}
		s.auditf("member_dropped", map[string]any{"user": u})
	}
	for _, ch := range applied {
		var err error
		if ch.removed {
			err = s.store.DeleteJoin(ctx, ch.old.user, ch.old.session)
			s.asksSessionGone(ctx, ch.old.user, ch.old.session)
			s.leasesSessionGone(ctx, ch.old.user, ch.old.session, "session left")
		} else {
			err = s.store.PutJoin(ctx, ch.j.record())
		}
		if err != nil {
			s.log.Error("hub: prune join", "user", ch.old.user, "session", ch.old.session, "err", err)
		}
		if ch.removed || ch.j.group != ch.old.group {
			s.auditf("join_pruned", map[string]any{"user": ch.old.user, "session": ch.old.session, "group": ch.old.group,
				"removed": ch.removed})
		}
	}
	s.boardGC(ctx)
}

// ---- post ----

type recipient struct {
	user, session, hostKey string
}

func (r recipient) addr(teamName string) string {
	if r.session == "" {
		return team.UserAddress(teamName, r.user).String()
	}
	return team.SessionAddress(teamName, r.user, r.session).String()
}

func validGID(g string) bool {
	if g == "" || len(g) > team.MaxGIDLen {
		return false
	}
	for _, r := range g {
		if r <= ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

func (s *Server) post(ctx context.Context, c caller, a team.PostArgs) (team.PostResult, error) {
	b, m, err := s.member(c)
	if err != nil {
		return team.PostResult{}, err
	}
	bad := func(format string, args ...any) (team.PostResult, error) {
		return team.PostResult{}, proto.Errorf(proto.CodeInvalid, "post: "+format, args...)
	}
	if !validGID(a.GID) {
		return bad("gid must be 1..%d printable bytes without spaces", team.MaxGIDLen)
	}
	if a.Kind != "" && a.Kind != team.MsgKind {
		return bad("kind must be %q", team.MsgKind)
	}
	if strings.TrimSpace(a.Body) == "" {
		return bad("empty body")
	}
	if n := b.Policy.EffectiveMaxMsgBytes(); len(a.Body) > n {
		return bad("body longer than %d bytes (policy max_msg_bytes)", n)
	}
	if utf8.RuneCountInString(a.Subject) > team.MaxSubjectRunes || strings.ContainsAny(a.Subject, "\n\r\x00") {
		return bad("subject: one line of at most %d characters", team.MaxSubjectRunes)
	}
	if len(a.ReplyTo) > team.MaxGIDLen {
		return bad("reply_to too long")
	}
	// Same gid = same answer, no second fan-out (also after a lost answer).
	if prev, ok, err := s.store.PostLookup(ctx, c.user, a.GID); err != nil {
		return team.PostResult{}, err
	} else if ok {
		var r team.PostResult
		_ = json.Unmarshal(prev, &r)
		return r, nil
	}
	s.ch.mu.Lock()
	s.ch.init()
	from := s.ch.get(c.user, a.From)
	var fromCopy hubJoin
	if from != nil {
		fromCopy = *from
	}
	s.ch.mu.Unlock()
	if from == nil {
		return team.PostResult{}, proto.Errorf(proto.CodeForbidden, "post: session %q of %s is not joined to a channel", a.From, c.user)
	}
	if !m.CanAct() {
		return team.PostResult{}, proto.Errorf(proto.CodeForbidden, "post: an %s cannot post", m.Role)
	}
	to, err := team.ParseTarget(s.team, a.To)
	if err != nil {
		return bad("%v", err)
	}
	// reply_to: a hub gid of a copy delivered to this very session maps back
	// to the original poster (user, session) and its client gid. A copy
	// addressed to the person (session "", an @user message) may be answered
	// by any joined session of that person (AGED-US-0080).
	var replyOf *hubstore.MsgCopy
	if a.ReplyTo != "" {
		if cp, err := s.store.MsgByGID(ctx, a.ReplyTo); err == nil && cp.User == c.user && (cp.Session == a.From || cp.Session == "") {
			replyOf = &cp
		}
	}
	var acl chanACL
	if to.Kind == team.AddrChannel {
		s.withGroups(func(gs *team.GroupState) {
			if gs == nil {
				return
			}
			acl.ch, acl.ok = gs.ChannelByName(to.Channel)
			acl.canPost = gs.CanPost(c.user, to.Channel)
		})
	}
	recips, err := s.recipients(b, c, &fromCopy, to, replyOf, acl)
	if err != nil {
		return team.PostResult{}, err
	}
	now := s.now()
	self := team.SessionAddress(s.team, c.user, a.From).String()
	// Rate limits (§14).
	s.ch.mu.Lock()
	sk := c.user + "/" + a.From
	s.ch.sessRate[sk] = prune(s.ch.sessRate[sk], now, rateWindow)
	s.ch.userRate[c.user] = prune(s.ch.userRate[c.user], now, rateWindow)
	if len(s.ch.sessRate[sk]) >= team.PostsPerMinuteSession || len(s.ch.userRate[c.user]) >= team.PostsPerMinuteUser {
		s.ch.mu.Unlock()
		return team.PostResult{}, proto.Errorf(proto.CodeBusy, "post: rate limit (%d/min per session, %d/min per member)",
			team.PostsPerMinuteSession, team.PostsPerMinuteUser)
	}
	// Loop guard: count every session-to-session pair; a pair over the limit
	// is paused (both directions) and its copy dropped.
	var keep []recipient
	var tripped []string // pair partners just paused
	pausedUntil := time.Time{}
	for _, r := range recips {
		if r.session == "" {
			keep = append(keep, r)
			continue
		}
		pk := pairKey(self, r.addr(s.team))
		if until, ok := s.ch.paused[pk]; ok {
			if now.Before(until) {
				pausedUntil = until
				continue
			}
			delete(s.ch.paused, pk)
		}
		s.ch.pairs[pk] = append(prune(s.ch.pairs[pk], now, team.LoopGuardWindow), now)
		if len(s.ch.pairs[pk]) > team.LoopGuardMessages {
			until := now.Add(team.LoopGuardPause)
			s.ch.paused[pk], pausedUntil = until, until
			delete(s.ch.pairs, pk)
			tripped = append(tripped, r.addr(s.team))
			continue
		}
		keep = append(keep, r)
	}
	if len(recips) > 0 && len(keep) == 0 {
		s.ch.mu.Unlock()
		s.loopEvents(c.user, self, tripped, pausedUntil)
		return team.PostResult{}, proto.Errorf(proto.CodeBusy, "post: loop guard: messages between these sessions are paused until %s",
			team.FormatTime(pausedUntil))
	}
	s.ch.sessRate[sk] = append(s.ch.sessRate[sk], now)
	s.ch.userRate[c.user] = append(s.ch.userRate[c.user], now)
	s.ch.mu.Unlock()
	s.loopEvents(c.user, self, tripped, pausedUntil)

	ev := team.MsgEvent{From: self, To: to.Target(), Kind: team.MsgKind, Subject: a.Subject, Body: a.Body, Time: now.UTC()}
	if to.Kind == team.AddrChannel {
		ev.Channel = to.Channel
	}
	if replyOf != nil {
		ev.ReplyTo = replyOf.SrcGID
	}
	copies := make([]hubstore.MsgCopy, 0, len(keep))
	for _, r := range keep {
		e := ev
		e.Session = r.session
		data, _ := json.Marshal(e)
		copies = append(copies, hubstore.MsgCopy{SrcGID: a.GID, User: r.user, Session: r.session, HostKey: r.hostKey, Data: data})
	}
	stored, res, dup, err := s.store.Post(ctx, c.user, a.GID, s.epoch, copies, func(cs []hubstore.MsgCopy) []byte {
		r := team.PostResult{GID: a.GID}
		if n := len(cs); n > 0 {
			r.Seq = cs[n-1].Seq
		}
		out, _ := json.Marshal(r)
		return out
	})
	if err != nil {
		return team.PostResult{}, err
	}
	var out team.PostResult
	_ = json.Unmarshal(res, &out)
	if dup {
		return out, nil
	}
	for _, cp := range stored {
		s.publishCopy(cp)
	}
	s.auditf("post", map[string]any{"user": c.user, "host": c.host, "from": a.From, "to": to.Target(), "gid": a.GID,
		"copies": len(stored), "body": team.HashHex([]byte(a.Body))})
	return out, nil
}

// chanACL is a channel post target as the group state resolved it (implicit
// group channels included; design §18.6), computed before chanState.mu.
type chanACL struct {
	ch      team.Channel
	ok      bool // the channel exists
	canPost bool // GroupState.CanPost for the poster
}

// recipients resolves a post's target into copies (checks caps and ACLs).
func (s *Server) recipients(b *team.RosterBody, c caller, from *hubJoin, to team.Address, replyOf *hubstore.MsgCopy, acl chanACL) ([]recipient, error) {
	forbid := func(format string, args ...any) ([]recipient, error) {
		return nil, proto.Errorf(proto.CodeForbidden, "post: "+format, args...)
	}
	s.ch.mu.Lock()
	defer s.ch.mu.Unlock()
	switch to.Kind {
	case team.AddrChannel:
		if !from.has(team.CapPost) {
			return forbid("session %s lacks cap post", from.session)
		}
		if !from.in(to.Channel) {
			return forbid("session %s is not joined to #%s", from.session, to.Channel)
		}
		if !acl.ok {
			return nil, proto.Errorf(proto.CodeNotFound, "post: no channel #%s", to.Channel)
		}
		if acl.ch.Frozen {
			return forbid("#%s is frozen", to.Channel)
		}
		if !acl.canPost {
			return forbid("%s may not post to #%s", c.user, to.Channel)
		}
		var out []recipient
		users := make([]string, 0, len(s.ch.joins))
		for u := range s.ch.joins {
			users = append(users, u)
		}
		sort.Strings(users)
		for _, u := range users {
			names := make([]string, 0, len(s.ch.joins[u]))
			for n := range s.ch.joins[u] {
				names = append(names, n)
			}
			sort.Strings(names)
			for _, n := range names {
				j := s.ch.joins[u][n]
				if (u == c.user && n == from.session) || !j.in(to.Channel) {
					continue
				}
				out = append(out, recipient{user: u, session: n, hostKey: j.hostKey})
			}
		}
		return out, nil
	case team.AddrSession:
		tj := s.ch.get(to.User, to.Session)
		if tj == nil {
			return nil, proto.Errorf(proto.CodeNotFound, "post: %s/%s is not joined to a channel", to.User, to.Session)
		}
		if to.User == c.user && to.Session == from.session {
			return nil, proto.Errorf(proto.CodeInvalid, "post: a session cannot message itself")
		}
		reply := replyOf != nil && s.copyFrom(replyOf, to)
		switch {
		case reply && (from.has(team.CapPost) || from.has(team.CapDirect)):
		case !from.has(team.CapDirect):
			return forbid("session %s lacks cap direct", from.session)
		case !team.SharedChannel(from.channels, tj.channels):
			return forbid("%s/%s shares no channel with %s", to.User, to.Session, from.session)
		}
		return []recipient{{user: to.User, session: to.Session, hostKey: tj.hostKey}}, nil
	case team.AddrUser:
		if !from.has(team.CapDirect) {
			return forbid("session %s lacks cap direct", from.session)
		}
		if _, ok := b.MemberByUser(to.User); !ok {
			return nil, proto.Errorf(proto.CodeNotFound, "post: no member @%s", to.User)
		}
		return []recipient{{user: to.User}}, nil
	case team.AddrArea:
		return nil, proto.Errorf(proto.CodeInvalid, "post: areas take asks, not messages")
	}
	return nil, proto.Errorf(proto.CodeInvalid, "post: bad target")
}

// copyFrom reports whether copy cp was posted by the session at addr.
func (s *Server) copyFrom(cp *hubstore.MsgCopy, addr team.Address) bool {
	var e team.MsgEvent
	if json.Unmarshal(cp.Data, &e) != nil {
		return false
	}
	return e.From == team.SessionAddress(s.team, addr.User, addr.Session).String()
}

// publishCopy announces a stored copy to its recipient's tunnels.
func (s *Server) publishCopy(cp hubstore.MsgCopy) {
	e, err := copyEvent(cp)
	if err != nil {
		s.log.Error("hub: bad stored message", "seq", cp.Seq, "err", err)
		return
	}
	s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventMsg}, to: cp.User, host: cp.HostKey}, e)
}

func copyEvent(cp hubstore.MsgCopy) (team.MsgEvent, error) {
	var e team.MsgEvent
	if err := json.Unmarshal(cp.Data, &e); err != nil {
		return e, err
	}
	e.Seq, e.GID = cp.Seq, cp.GID
	return e, nil
}

// loopEvents tells both owners that a pair was paused.
func (s *Server) loopEvents(user, self string, partners []string, until time.Time) {
	for _, p := range partners {
		ev := team.LoopPausedEvent{A: self, B: p, Until: team.FormatTime(until)}
		s.log.Warn("hub: loop guard paused a pair", "a", self, "b", p, "until", ev.Until)
		s.auditf("loop_paused", map[string]any{"a": self, "b": p, "until": ev.Until})
		s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventLoopPaused}, to: user}, ev)
		if a, err := team.ParseAddress(p); err == nil && a.User != user {
			s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventLoopPaused}, to: a.User}, ev)
		}
	}
}

// ---- ack / pending_msgs ----

func (s *Server) ack(ctx context.Context, c caller, a team.AckArgs) (team.AckResult, error) {
	if len(a.Seqs) > maxSeqsPerAck {
		return team.AckResult{}, proto.Errorf(proto.CodeInvalid, "ack: at most %d seqs", maxSeqsPerAck)
	}
	n, err := s.store.AckMsgs(ctx, c.user, a.Seqs)
	if err != nil {
		return team.AckResult{}, err
	}
	return team.AckResult{Acked: n}, nil
}

func (s *Server) pendingMsgs(ctx context.Context, c caller, a team.PendingMsgsArgs) (team.PendingMsgsResult, error) {
	cs, more, err := s.store.PendingMsgs(ctx, c.user, c.hostKey, a.AfterSeq, team.MaxPendingFetch)
	if err != nil {
		return team.PendingMsgsResult{}, err
	}
	res := team.PendingMsgsResult{Msgs: make([]team.MsgEvent, 0, len(cs)), More: more}
	for _, cp := range cs {
		e, err := copyEvent(cp)
		if err != nil {
			continue
		}
		res.Msgs = append(res.Msgs, e)
	}
	return res, nil
}

// ---- retention ----

// Purge deletes message copies older than the policy retention (default 30
// days) and post dedupe rows older than 24 h.
func (s *Server) Purge(ctx context.Context) error {
	ret := team.DefaultRetention
	if b := s.head(); b != nil {
		ret = b.Policy.EffectiveRetention()
	}
	now := s.now()
	n, err := s.store.PurgeMsgs(ctx, now.Add(-ret), now.Add(-team.GIDDedupeWindow))
	if err != nil {
		return err
	}
	if n > 0 {
		s.log.Info("hub: retention purge", "messages", n)
	}
	return nil
}

func (s *Server) purgeLoop(ctx context.Context) {
	if !s.track() {
		return
	}
	defer s.wg.Done()
	t := time.NewTicker(purgeInterval)
	defer t.Stop()
	for {
		if err := s.Purge(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.log.Error("hub: retention purge", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
