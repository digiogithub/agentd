package daemon_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/relayserver"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

const teamJoinToken = "0123456789abcdef-token"

// fakeHub is an in-process stand-in for agentd-hub: it registers on a real
// relay and serves pairing plus the hub ops the member daemon uses, with
// canned answers and a roster chain signed by a test admin device.
type fakeHub struct {
	t        *testing.T
	key      relaywire.HostKey
	relayURL string
	inviteID string
	code     []byte
	admin    *ecdsa.PrivateKey

	mu        sync.Mutex
	rosters   []team.RosterUpdate // rosters[i] is version i+1
	memberKey []byte              // X25519 key of the daemon that paired
	join      team.PairJoin
	subs      map[chan team.Event]struct{}
	muxes     map[*relaywire.Mux]struct{}
	connects  int
	seq       uint64
	events    []team.Event // all of them: seq n is events[n-1]
	calls     []string
	stop      func()
	// Groups (teamgroup_test.go): the hub's ledger, the last join record
	// per session, board queries and the canned board answer.
	ledger []team.LedgerEntry
	joins  map[string]team.JoinArgs
	boards []team.BoardArgs
	board  team.BoardResult
}

func testDeviceKey(t *testing.T, label string) *ecdsa.PrivateKey {
	t.Helper()
	d := sha256.Sum256([]byte("agentd daemon team test " + label))
	k, err := team.DeviceKeyFromScalar(d[:])
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func deviceEntry(t *testing.T, k *ecdsa.PrivateKey, name string, admin bool) team.Device {
	t.Helper()
	spki, err := team.MarshalPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return team.Device{KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: name, HW: true, Level: team.LevelTEE, Admin: admin}
}

func startTeamRelay(t *testing.T) string {
	t.Helper()
	rs := relayserver.New(relayserver.Config{JoinTokens: []string{teamJoinToken}})
	ts := httptest.NewServer(rs.Handler())
	t.Cleanup(ts.Close)
	return ts.URL
}

func startFakeHub(t *testing.T, relayURL string) *fakeHub {
	t.Helper()
	key, err := relaywire.GenerateHostKey()
	if err != nil {
		t.Fatal(err)
	}
	h := &fakeHub{t: t, key: key, relayURL: relayURL, inviteID: "0123456789abcdef", code: bytes.Repeat([]byte{7}, 32),
		admin: testDeviceKey(t, "ana"), subs: map[chan team.Event]struct{}{}, muxes: map[*relaywire.Mux]struct{}{}}
	h.rosters = []team.RosterUpdate{h.sign(1, team.GenesisPrev, h.body(1, nil))}
	ctx, cancel := context.WithCancel(context.Background())
	states := make(chan string, 64)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		relaywire.RunHostLink(ctx, relaywire.HostLinkConfig{URL: relayURL, Key: key, JoinToken: teamJoinToken,
			MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond,
			OnState: func(s string, err error) {
				select {
				case states <- s:
				default:
				}
			},
			Serve: h.serve})
	}()
	h.stop = func() { cancel(); h.dropAll(); wg.Wait() }
	t.Cleanup(h.stop)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case s := <-states:
			if s == "online" {
				return h
			}
		case <-deadline:
			t.Fatal("fake hub never online")
		}
	}
}

// body builds roster version v: ana (admin) plus the extra members.
func (h *fakeHub) body(v uint64, extra []team.Member) team.RosterBody {
	members := []team.Member{{User: "ana", Display: "Ana", Role: team.RoleAdmin,
		Hosts:   []team.Host{{Key: team.EncodeB64(bytes.Repeat([]byte{1}, 32)), Label: "ana-laptop"}},
		Devices: []team.Device{deviceEntry(h.t, h.admin, "ana-desktop", true)}}}
	return team.RosterBody{Team: "acme", Version: v, Name: "Acme", Members: append(members, extra...),
		Channels: []team.Channel{{Name: "backend", Members: []string{"*"}}}}
}

func (h *fakeHub) sign(v uint64, prev string, b team.RosterBody) team.RosterUpdate {
	return h.signWith(h.admin, v, prev, b)
}

func (h *fakeHub) signWith(k *ecdsa.PrivateKey, v uint64, prev string, b team.RosterBody) team.RosterUpdate {
	h.t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		h.t.Fatal(err)
	}
	st := team.RosterStatement{Team: "acme", Version: v, Prev: prev, Body: team.HashHex(raw),
		IssuedAt: team.FormatTime(time.Now())}
	sig, err := team.SignStatement(k, st)
	if err != nil {
		h.t.Fatal(err)
	}
	return team.RosterUpdate{Statement: team.SignedRoster{RosterStatement: st, Signature: sig}, Body: team.EncodeB64(raw)}
}

func hashOf(t *testing.T, u team.RosterUpdate) string {
	t.Helper()
	hs, err := team.StatementHash(u.Statement.RosterStatement)
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

func (h *fakeHub) genesis() string { return hashOf(h.t, h.rosters[0]) }

func (h *fakeHub) invite() string {
	return team.Invite{RelayURL: h.relayURL, Route: h.key.Route(), HubKey: h.key.DH.Public, ID: h.inviteID, Code: h.code,
		Team: "acme", Genesis: h.genesis()}.String()
}

// beto is the daemon's member entry (its paired host key).
func (h *fakeHub) beto(role string) team.Member {
	h.mu.Lock()
	k := h.memberKey
	h.mu.Unlock()
	return team.Member{User: "beto", Role: role, Hosts: []team.Host{{Key: team.EncodeB64(k), Label: "box"}}}
}

// publish appends a version to the hub's chain and pushes it.
func (h *fakeHub) publish(u team.RosterUpdate) {
	h.mu.Lock()
	h.rosters = append(h.rosters, u)
	h.mu.Unlock()
	h.push(team.EventRoster, u)
}

func (h *fakeHub) push(kind string, data any) {
	raw, _ := json.Marshal(data)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	ev := team.Event{Seq: h.seq, Epoch: "e1", Time: time.Now(), Kind: kind, Data: raw}
	h.events = append(h.events, ev)
	for ch := range h.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

func (h *fakeHub) dropAll() {
	h.mu.Lock()
	ms := make([]*relaywire.Mux, 0, len(h.muxes))
	for m := range h.muxes {
		ms = append(ms, m)
	}
	h.mu.Unlock()
	for _, m := range ms {
		_ = m.Close()
	}
}

func (h *fakeHub) counts() (connects, subs int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.connects, len(h.subs)
}

func (h *fakeHub) called(op string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.calls {
		if c == op {
			return true
		}
	}
	return false
}

func (h *fakeHub) serve(ctx context.Context, c relaywire.MsgConn) {
	defer func() { _ = c.Close() }()
	var mode string
	sec, pub, _, err := relaywire.ServerHandshake(ctx, c, h.key.Route(), h.key.DH, nil, func(pub []byte, hl relaywire.Hello) relaywire.Decision {
		mode = hl.Mode
		if hl.Mode == relaywire.ModePair {
			if hl.Invite != h.inviteID || hl.Platform != "agentd-daemon" {
				return relaywire.Decision{Welcome: relaywire.Welcome{Code: "forbidden", Error: "unknown invite"}}
			}
			return relaywire.Decision{PSK: h.code, Welcome: relaywire.Welcome{OK: true, Pending: true, Host: "acme"}}
		}
		return relaywire.Decision{Welcome: relaywire.Welcome{OK: true, Host: "acme"}}
	})
	if err != nil {
		return
	}
	if mode == relaywire.ModePair {
		var j team.PairJoin
		if err := sec.RecvJSON(ctx, &j); err != nil {
			return
		}
		h.mu.Lock()
		h.memberKey, h.join = pub, j
		h.mu.Unlock()
		_ = sec.SendJSON(ctx, team.PairReply{T: "pending", Team: "acme", Role: team.RoleMember})
		return
	}
	m := relaywire.NewServerMux(sec)
	h.mu.Lock()
	h.muxes[m] = struct{}{}
	h.connects++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.muxes, m)
		h.mu.Unlock()
		_ = m.Close()
	}()
	for {
		st, err := m.Accept(ctx)
		if err != nil {
			return
		}
		go h.stream(m, st)
	}
}

func (h *fakeHub) stream(m *relaywire.Mux, st *relaywire.Stream) {
	defer func() { _ = st.Close() }()
	codec := proto.NewCodec(st)
	req, err := codec.ReadRequest()
	if err != nil {
		return
	}
	h.mu.Lock()
	h.calls = append(h.calls, req.Op)
	h.mu.Unlock()
	reply := func(v any, err error) {
		var resp proto.Response
		if err != nil {
			resp = proto.ErrorResponse(err)
		} else {
			resp, _ = proto.OKResponse(v)
		}
		_ = codec.WriteResponse(resp)
	}
	switch req.Op {
	case team.OpHello:
		var a team.HelloArgs
		_ = json.Unmarshal(req.Args, &a)
		h.mu.Lock()
		var after []team.RosterUpdate
		if int(a.RosterVersion) < len(h.rosters) {
			after = append(after, h.rosters[a.RosterVersion:]...)
		}
		seq := h.seq
		h.mu.Unlock()
		reply(team.HelloResult{V: 1, User: "beto", Rosters: after, Epoch: "e1", Seq: seq}, nil)
	case team.OpSubscribe:
		var a team.SubscribeArgs
		_ = json.Unmarshal(req.Args, &a)
		ch := make(chan team.Event, 64)
		h.mu.Lock()
		var missed []team.Event // like the hub: what came after hello
		if a.Epoch == "e1" && a.SinceSeq <= h.seq {
			missed = append(missed, h.events[a.SinceSeq:]...)
		}
		h.subs[ch] = struct{}{}
		seq := h.seq
		h.mu.Unlock()
		defer func() {
			h.mu.Lock()
			delete(h.subs, ch)
			h.mu.Unlock()
		}()
		reply(team.SubscribeResult{Epoch: "e1", Seq: seq}, nil)
		for _, ev := range missed {
			if err := codec.WriteJSON(ev); err != nil {
				return
			}
		}
		for {
			select {
			case ev := <-ch:
				if err := codec.WriteJSON(ev); err != nil {
					return
				}
			case <-m.Done():
				return
			}
		}
	case team.OpInvite:
		var a team.InviteArgs
		_ = json.Unmarshal(req.Args, &a)
		link := team.Invite{RelayURL: h.relayURL, Route: h.key.Route(), HubKey: h.key.DH.Public, ID: "fedcba9876543210",
			Code: bytes.Repeat([]byte{9}, 32), Team: "acme", Genesis: h.genesis()}.String()
		reply(team.InviteResult{ID: "fedcba9876543210", Link: link, Expires: team.FormatTime(time.Now().Add(10 * time.Minute))}, nil)
	case team.OpPending:
		dev := deviceEntry(h.t, testDeviceKey(h.t, "carla-phone"), "Pixel", false)
		pd := team.PendingDevice{User: "carla", KID: dev.KID, Pub: dev.Pub, Name: "Pixel", HW: true, Level: team.LevelTEE, Since: "2026-12-02T10:00:00Z"}
		reply(team.PendingResult{Members: []team.PendingMember{{User: "carla", Display: "Carla", HostLabel: "carla-pc",
			HostKey: team.EncodeB64(bytes.Repeat([]byte{3}, 32)), Devices: []team.PendingDevice{pd}, Since: "2026-12-02T10:00:00Z"}},
			Devices: []team.PendingDevice{pd}}, nil)
	case team.OpRosterPropose:
		var a team.RosterProposeArgs
		if err := json.Unmarshal(req.Args, &a); err != nil {
			reply(nil, proto.Errorf(proto.CodeInvalid, "bad args"))
			return
		}
		h.publish(a.Roster)
		reply(team.RosterProposeResult{Version: a.Roster.Statement.Version}, nil)
	case team.OpDeviceAdd:
		var a team.DeviceAddArgs
		_ = json.Unmarshal(req.Args, &a)
		spki, _ := team.DecodeB64(a.Pub)
		reply(team.DeviceAddResult{KID: team.KeyID(spki), State: "pending"}, nil)
	default:
		if h.groupOp(req, reply) { // teamgroup_test.go
			return
		}
		reply(nil, proto.Errorf(proto.CodeInvalid, "unknown op %s", req.Op))
	}
}

// syncBuf is a goroutine-safe log sink.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func startTeamDaemon(t *testing.T, logs *syncBuf) *env {
	t.Helper()
	return startServer(t, config.Default(), func(s *daemon.Server) {
		s.TeamMinBackoff, s.TeamMaxBackoff = 20*time.Millisecond, 100*time.Millisecond
		if logs != nil {
			s.Log = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		}
	})
}

func waitTeam(t *testing.T, c *client.Client, what string, cond func(proto.TeamStatus) bool) proto.TeamStatus {
	t.Helper()
	var last proto.TeamStatus
	testutil.WaitFor(t, 10*time.Second, func() bool {
		res, err := c.TeamStatus("acme")
		if err != nil || len(res.Teams) != 1 {
			return false
		}
		last = res.Teams[0]
		return cond(last)
	}, what, func() string { return fmt.Sprintf("%+v", last) })
	return last
}

func TestTeamJoinPendingOnlineAndOps(t *testing.T) {
	url := startTeamRelay(t)
	hub := startFakeHub(t, url)
	logs := &syncBuf{}
	e := startTeamDaemon(t, logs)
	c := e.dial(t)

	if res, err := c.TeamStatus(""); err != nil || len(res.Teams) != 0 {
		t.Fatalf("status before join: %+v %v", res, err)
	}
	// Events: team.* reach humans.
	sc := e.dial(t)
	sub, err := sc.Subscribe(proto.SubscribeArgs{Kinds: []string{"team"}}, 64)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	if _, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: "agentd://team?v=1"}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("bad link: %v", err)
	}
	res, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: hub.invite(), User: "beto", Display: "Beto"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Team != "acme" || res.State != proto.TeamPending || res.User != "beto" {
		t.Fatalf("join: %+v", res)
	}
	hub.mu.Lock()
	pj := hub.join
	hub.mu.Unlock()
	if pj.User != "beto" || pj.Display != "Beto" || pj.T != "join" {
		t.Fatalf("pair join %+v", pj)
	}
	lk, err := config.LoadTeamLink("acme")
	if err != nil || lk.Genesis != hub.genesis() || lk.User != "beto" || lk.Route != hub.key.Route() {
		t.Fatalf("link.json %+v %v", lk, err)
	}
	if _, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: hub.invite()}); client.ErrorCode(err) != proto.CodeExists {
		t.Fatalf("second join: %v", err)
	}

	// v1 does not list us: pending.
	waitTeam(t, c, "pending with v1", func(s proto.TeamStatus) bool {
		return s.State == proto.TeamPending && s.RosterVersion == 1
	})
	// Admin ops are refused while we are not an admin.
	if _, err := c.TeamInvite(proto.TeamInviteArgs{}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("invite while pending: %v", err)
	}

	// v2 lists us as a member: online.
	v2 := hub.sign(2, hashOf(t, hub.rosters[0]), hub.body(2, []team.Member{hub.beto(team.RoleMember)}))
	hub.publish(v2)
	st := waitTeam(t, c, "online with v2", func(s proto.TeamStatus) bool {
		return s.State == proto.TeamOnline && s.RosterVersion == 2
	})
	if st.Role != team.RoleMember || st.Members != 2 || st.User != "beto" || st.HubRoute != hub.key.Route() {
		t.Fatalf("status %+v", st)
	}
	mem, err := c.TeamMembers("")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := team.DecodeB64(mem.Body)
	if mem.Version != 2 || mem.Statement.KID != v2.Statement.KID || team.HashHex(body) != mem.Statement.Body || mem.Body != v2.Body {
		t.Fatalf("members %+v", mem)
	}
	if raw, err := config.LoadTeamRoster("acme"); err != nil || !strings.Contains(string(raw), v2.Statement.Sig) {
		t.Fatalf("roster.json not persisted: %v", err)
	}

	// A fork (prev of v1) and a gap (v4) are refused and logged.
	hub.push(team.EventRoster, hub.sign(3, hashOf(t, hub.rosters[0]), hub.body(3, []team.Member{hub.beto(team.RoleAdmin)})))
	hub.push(team.EventRoster, hub.sign(4, hashOf(t, v2), hub.body(4, []team.Member{hub.beto(team.RoleAdmin)})))
	// A v3 signed by a device that is not an admin is refused too.
	hub.push(team.EventRoster, hub.signWith(testDeviceKey(t, "eve"), 3, hashOf(t, v2), hub.body(3, []team.Member{hub.beto(team.RoleAdmin)})))
	testutil.WaitFor(t, 5*time.Second, func() bool {
		l := logs.String()
		return strings.Count(l, "roster refused") >= 3 && strings.Contains(l, "forks") && strings.Contains(l, "skips")
	}, "fork, gap and non-admin refusals logged", logs.String)
	if st := waitTeam(t, c, "still v2", func(s proto.TeamStatus) bool { return true }); st.RosterVersion != 2 {
		t.Fatalf("version moved: %+v", st)
	}

	// v3 makes us admin: admin ops are forwarded.
	v3 := hub.sign(3, hashOf(t, v2), hub.body(3, []team.Member{hub.beto(team.RoleAdmin)}))
	hub.publish(v3)
	waitTeam(t, c, "admin with v3", func(s proto.TeamStatus) bool { return s.RosterVersion == 3 && s.Role == team.RoleAdmin })

	inv, err := c.TeamInvite(proto.TeamInviteArgs{Role: "observer", TTL: "5m"})
	if err != nil {
		t.Fatal(err)
	}
	if p, err := team.ParseInvite(inv.Link); err != nil || p.Team != "acme" || inv.Expires == "" {
		t.Fatalf("invite %+v %v", inv, err)
	}
	if _, err := c.TeamInvite(proto.TeamInviteArgs{Role: "boss"}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("bad role: %v", err)
	}
	pend, err := c.TeamPending("acme")
	if err != nil || len(pend.Members) != 1 || pend.Members[0].User != "carla" || pend.Members[0].RequestedAt == "" || pend.Members[0].HostLabel != "carla-pc" ||
		len(pend.Devices) != 1 || pend.Devices[0].User != "carla" || pend.Devices[0].Name != "Pixel" {
		t.Fatalf("pending %+v %v", pend, err)
	}

	phone := deviceEntry(t, testDeviceKey(t, "beto-phone"), "beto-phone", false)
	da, err := c.TeamDeviceAdd(proto.TeamDeviceAddArgs{Pub: phone.Pub, Name: "Pixel", HW: true, Level: team.LevelTEE})
	if err != nil || da.KID != phone.KID || da.State != "pending" {
		t.Fatalf("device_add %+v %v", da, err)
	}
	if _, err := c.TeamDeviceAdd(proto.TeamDeviceAddArgs{Pub: "AAAA"}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("bad pub: %v", err)
	}

	// roster_propose: a bad signature fails fast (never reaches the hub)...
	betoWithPhone := hub.beto(team.RoleAdmin)
	betoWithPhone.Devices = []team.Device{phone}
	bad := hub.signWith(testDeviceKey(t, "eve"), 4, hashOf(t, v3), hub.body(4, []team.Member{betoWithPhone}))
	if _, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(bad), Body: bad.Body}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("propose by non-admin device: %v", err)
	}
	if hub.called(team.OpRosterPropose) {
		t.Fatal("refused propose reached the hub")
	}
	// ...a good one is forwarded and accepted.
	v4 := hub.sign(4, hashOf(t, v3), hub.body(4, []team.Member{betoWithPhone}))
	pr, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(v4), Body: v4.Body})
	if err != nil || pr.Version != 4 {
		t.Fatalf("propose %+v %v", pr, err)
	}
	waitTeam(t, c, "v4", func(s proto.TeamStatus) bool { return s.RosterVersion == 4 })
	if da, err := c.TeamDeviceAdd(proto.TeamDeviceAddArgs{Pub: phone.Pub, HW: true}); err != nil || da.State != "active" {
		t.Fatalf("device_add after roster %+v %v", da, err)
	}

	// A change of the pending lists (member.changed {pending}) becomes
	// team.pending; a plain member change does not.
	hub.push(team.EventMemberChanged, team.MemberChangedEvent{User: "beto"})
	hub.push(team.EventMemberChanged, team.MemberChangedEvent{User: "carla", Pending: true, Device: "kcarla"})

	// The bus carried team.status, team.roster and team.pending events.
	seen := map[string]bool{}
	var pendingEv proto.TeamPendingEventData
	pendings := 0
	timeout := time.After(5 * time.Second)
	for !(seen[proto.EvTeamStatus] && seen[proto.EvTeamRoster] && seen[proto.EvTeamPending]) {
		select {
		case ev := <-sub.Events:
			seen[ev.Kind] = true
			if ev.Kind == proto.EvTeamPending {
				pendings++
				_ = json.Unmarshal(ev.Data, &pendingEv)
			}
		case <-timeout:
			t.Fatalf("events seen %v", seen)
		}
	}
	if pendings != 1 || pendingEv != (proto.TeamPendingEventData{Team: "acme", User: "carla", Device: "kcarla"}) {
		t.Fatalf("team.pending %d %+v", pendings, pendingEv)
	}
	if !strings.Contains(logs.String(), "team: link up") {
		t.Fatalf("no link up log:\n%s", logs.String())
	}
	if strings.Contains(logs.String(), team.EncodeB64(hub.code)) {
		t.Fatal("the invite code was logged")
	}
}

func protoStmt(u team.RosterUpdate) proto.TeamRosterStatement {
	s := u.Statement
	return proto.TeamRosterStatement{Team: s.Team, Version: s.Version, Prev: s.Prev, Body: s.Body, IssuedAt: s.IssuedAt, KID: s.KID, Sig: s.Sig}
}

func TestTeamReconnectAndPause(t *testing.T) {
	url := startTeamRelay(t)
	hub := startFakeHub(t, url)
	e := startTeamDaemon(t, nil)
	c := e.dial(t)
	if _, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: hub.invite(), User: "beto"}); err != nil {
		t.Fatal(err)
	}
	hub.publish(hub.sign(2, hub.genesis(), hub.body(2, []team.Member{hub.beto(team.RoleMember)})))
	waitTeam(t, c, "online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })
	n0, _ := hub.counts()

	// The hub drops every tunnel: the daemon reconnects.
	hub.dropAll()
	testutil.WaitFor(t, 10*time.Second, func() bool {
		n, subs := hub.counts()
		return n > n0 && subs == 1
	}, "reconnected", nil)
	waitTeam(t, c, "online again", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline })

	// Pause drops the link and persists; resume brings it back.
	st, err := c.TeamPause("")
	if err != nil || st.State != proto.TeamPaused {
		t.Fatalf("pause %+v %v", st, err)
	}
	dir, _ := config.TeamDir("acme")
	if _, err := os.Stat(dir + "/paused"); err != nil {
		t.Fatalf("paused flag: %v", err)
	}
	testutil.WaitFor(t, 5*time.Second, func() bool { _, subs := hub.counts(); return subs == 0 }, "tunnel closed on pause", nil)
	n1, _ := hub.counts()
	time.Sleep(300 * time.Millisecond)
	if n, _ := hub.counts(); n != n1 {
		t.Fatal("paused link reconnected")
	}
	if _, err := c.TeamInvite(proto.TeamInviteArgs{}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("invite by a member: %v", err)
	}
	if _, err := c.TeamResume("acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/paused"); !os.IsNotExist(err) {
		t.Fatalf("paused flag kept: %v", err)
	}
	waitTeam(t, c, "online after resume", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline })
	if _, err := c.TeamPause("other"); client.ErrorCode(err) != proto.CodeNotFound {
		t.Fatalf("unknown team: %v", err)
	}
}

func TestTeamOpsRefuseSessions(t *testing.T) {
	e := startTeamDaemon(t, nil)
	c := e.dial(t)
	mustRun(t, c, "ag", "cat")
	as := dialAs(t, e, "ag")
	checks := map[string]func() error{
		"status":    func() error { _, err := as.TeamStatus(""); return err },
		"join_link": func() error { _, err := as.TeamJoinLink(proto.TeamJoinLinkArgs{Link: "x"}); return err },
		"members":   func() error { _, err := as.TeamMembers(""); return err },
		"invite":    func() error { _, err := as.TeamInvite(proto.TeamInviteArgs{}); return err },
		"pending":   func() error { _, err := as.TeamPending(""); return err },
		"propose":   func() error { _, err := as.TeamRosterPropose(proto.TeamRosterProposeArgs{}); return err },
		"device":    func() error { _, err := as.TeamDeviceAdd(proto.TeamDeviceAddArgs{}); return err },
		"pause":     func() error { _, err := as.TeamPause(""); return err },
		"resume":    func() error { _, err := as.TeamResume(""); return err },
	}
	for name, f := range checks {
		if err := f(); client.ErrorCode(err) != proto.CodeForbidden {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A session never sees team events, even with kinds=team.
	sub, err := dialAs(t, e, "ag").Subscribe(proto.SubscribeArgs{Kinds: []string{"team"}}, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	e.srv.PublishForTest(proto.EvTeamStatus, "", proto.TeamEventData{Team: "acme", State: "online"})
	select {
	case ev, ok := <-sub.Events:
		if ok && strings.HasPrefix(ev.Kind, "team.") {
			t.Errorf("session saw %+v", ev)
		}
	case <-time.After(200 * time.Millisecond):
	}
}

func TestTeamOpsOverRelayGate(t *testing.T) {
	e, _ := relayEnv(t)
	c := e.dial(t)
	check := func(name string, args proto.RelayArgs, wantAllowed bool) {
		t.Helper()
		tg, _ := pairDevice(t, c, args, true)
		d := &relayclient.Dialer{Target: tg}
		defer func() { _ = d.Close() }()
		rc := remoteClient(t, d)
		_, err := rc.TeamStatus("")
		_, perr := rc.TeamPause("acme")
		if wantAllowed {
			if err != nil {
				t.Errorf("%s: team_status: %v", name, err)
			}
			if client.ErrorCode(perr) != proto.CodeNotFound {
				t.Errorf("%s: team_pause: %v", name, perr)
			}
			return
		}
		if client.ErrorCode(err) != proto.CodeForbidden || client.ErrorCode(perr) != proto.CodeForbidden {
			t.Errorf("%s: %v / %v", name, err, perr)
		}
	}
	check("view", proto.RelayArgs{Scope: "view"}, false)
	check("limited operate", proto.RelayArgs{Scope: "operate", Sessions: []string{"codex@*"}}, false)
	check("guest", proto.RelayArgs{Scope: "operate", Guest: true, Sessions: []string{"codex@*"}}, false)
	check("owner operate", proto.RelayArgs{Scope: "operate"}, true)
}

func TestTeamBootstrapGenesis(t *testing.T) {
	url := startTeamRelay(t)
	hub := startFakeHub(t, url)
	hub.mu.Lock()
	hub.rosters = nil
	hub.mu.Unlock()
	e := startTeamDaemon(t, nil)
	c := e.dial(t)
	link := team.Invite{RelayURL: url, Route: hub.key.Route(), HubKey: hub.key.DH.Public, ID: hub.inviteID, Code: hub.code, Team: "acme"}.String()
	if _, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: link, User: "beto"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, c, "pending without roster", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending && s.RosterVersion == 0 })
	if _, err := c.TeamMembers("acme"); client.ErrorCode(err) != proto.CodeNotReady {
		t.Fatalf("members without roster: %v", err)
	}
	// A genesis that does not make us an admin is refused locally (propose)
	// and when pushed.
	notAdmin := hub.sign(1, team.GenesisPrev, hub.body(1, []team.Member{hub.beto(team.RoleMember)}))
	if _, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(notAdmin), Body: notAdmin.Body}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("propose non-admin genesis: %v", err)
	}
	hub.push(team.EventRoster, notAdmin)
	time.Sleep(200 * time.Millisecond)
	if st := waitTeam(t, c, "still no roster", func(s proto.TeamStatus) bool { return true }); st.RosterVersion != 0 {
		t.Fatalf("accepted %+v", st)
	}
	// The genesis proposed by our app (an admin device of ours) is
	// accepted and its hash saved as the team's genesis.
	g := hub.sign(1, team.GenesisPrev, hub.body(1, []team.Member{hub.beto(team.RoleAdmin)}))
	if _, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g), Body: g.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, c, "online admin", func(s proto.TeamStatus) bool {
		return s.State == proto.TeamOnline && s.RosterVersion == 1 && s.Role == team.RoleAdmin
	})
	if lk, err := config.LoadTeamLink("acme"); err != nil || lk.Genesis != hashOf(t, g) {
		t.Fatalf("genesis not saved: %+v %v", lk, err)
	}
}

// TestTeamDisabledInConfigKeepsLinkDown: [team.<name>] enabled = false keeps
// the hub link down (state paused with the config note) and resume refuses.
func TestTeamDisabledInConfigKeepsLinkDown(t *testing.T) {
	url := startTeamRelay(t)
	hub := startFakeHub(t, url)
	off := false
	cfg := config.Default()
	cfg.Team = map[string]config.TeamConfig{"acme": {Enabled: &off}}
	e := startServer(t, cfg, func(s *daemon.Server) {
		s.TeamMinBackoff, s.TeamMaxBackoff = 20*time.Millisecond, 100*time.Millisecond
	})
	c := e.dial(t)
	if _, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: hub.invite(), User: "beto"}); err != nil {
		t.Fatal(err)
	}
	st := waitTeam(t, c, "paused by config", func(s proto.TeamStatus) bool { return s.State == proto.TeamPaused })
	if !strings.Contains(st.LastError, "enabled = false") {
		t.Fatalf("status %+v", st)
	}
	time.Sleep(400 * time.Millisecond)
	if n, subs := hub.counts(); n != 0 || subs != 0 {
		t.Fatalf("disabled team connected: %d %d", n, subs)
	}
	if _, err := c.TeamResume("acme"); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("resume of a disabled team: %v", err)
	}
}
