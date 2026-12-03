package hub

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flynn/noise"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayserver"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

// ---- fixtures ----

func startRelay(t *testing.T) string {
	t.Helper()
	ts := httptest.NewServer(relayserver.New(relayserver.Config{Open: true, ConnectPerMinute: 10000}).Handler())
	t.Cleanup(ts.Close)
	return ts.URL
}

type testHub struct {
	*Server
	dir   string
	relay string
	boot  team.Invite
}

func newHub(t *testing.T, cfg Config) *testHub {
	t.Helper()
	relay := startRelay(t)
	dir := filepath.Join(t.TempDir(), "hub")
	res, err := Init(InitOptions{Dir: dir, Team: "acme", RelayURL: relay})
	if err != nil {
		t.Fatal(err)
	}
	h := &testHub{dir: dir, relay: relay, boot: res.Invite}
	h.open(t, cfg)
	return h
}

func (h *testHub) open(t *testing.T, cfg Config) {
	t.Helper()
	cfg.Dir = h.dir
	cfg.MinBackoff, cfg.MaxBackoff = 20*time.Millisecond, 50*time.Millisecond
	s, err := Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	h.Server = s
	t.Cleanup(func() { _ = s.Close() })
	waitFor(t, "hub online", func() bool { return s.LinkState() == "online" })
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !f() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// member is a fake member daemon (its relay X25519 host key).
type member struct {
	user string
	dh   noise.DHKey
}

func newMember(t *testing.T, user string) *member {
	dh, err := relaywire.GenerateDHKey()
	if err != nil {
		t.Fatal(err)
	}
	return &member{user: user, dh: dh}
}

func (m *member) key() string { return team.EncodeB64(m.dh.Public) }

func (m *member) pair(ctx context.Context, inv team.Invite) (team.PairReply, error) {
	ws, err := relaywire.DialTunnel(ctx, inv.RelayURL, inv.Route)
	if err != nil {
		return team.PairReply{}, err
	}
	defer func() { _ = ws.Close() }()
	hello := relaywire.Hello{Mode: relaywire.ModePair, Invite: inv.ID, Name: m.user, Platform: "agentd-daemon"}
	sec, _, err := relaywire.ClientHandshake(ctx, ws, inv.Route, inv.HubKey, m.dh, hello, inv.Code, nil)
	if err != nil {
		return team.PairReply{}, err
	}
	if err := sec.SendJSON(ctx, team.PairJoin{T: "join", User: m.user, Display: strings.ToUpper(m.user), HostLabel: m.user + "-pc"}); err != nil {
		return team.PairReply{}, err
	}
	var r team.PairReply
	err = sec.RecvJSON(ctx, &r)
	return r, err
}

func (m *member) connect(ctx context.Context, h *testHub) (*relaywire.Mux, error) {
	ws, err := relaywire.DialTunnel(ctx, h.relay, h.Route())
	if err != nil {
		return nil, err
	}
	sec, _, err := relaywire.ClientHandshake(ctx, ws, h.Route(), h.HubKey(), m.dh,
		relaywire.Hello{Mode: relaywire.ModeConnect, Name: m.user, Platform: "agentd-daemon"}, nil, nil)
	if err != nil {
		_ = ws.Close()
		return nil, err
	}
	return relaywire.NewClientMux(sec), nil
}

func mustConnect(t *testing.T, m *member, h *testHub) *relaywire.Mux {
	t.Helper()
	mux, err := m.connect(context.Background(), h)
	if err != nil {
		t.Fatalf("%s connect: %v", m.user, err)
	}
	t.Cleanup(func() { _ = mux.Close() })
	return mux
}

func call(mux *relaywire.Mux, op string, args, out any) error {
	st, err := mux.Open()
	if err != nil {
		return err
	}
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(5 * time.Second))
	c := proto.NewCodec(st)
	req, err := proto.NewRequest(op, args)
	if err != nil {
		return err
	}
	if err := c.WriteRequest(req); err != nil {
		return err
	}
	resp, err := c.ReadResponse()
	if err != nil {
		return err
	}
	return resp.Decode(out)
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if proto.CodeOf(err) != code {
		t.Fatalf("want code %s, got %v", code, err)
	}
}

type subscription struct {
	st  net.Conn
	c   *proto.Codec
	res team.SubscribeResult
}

func subscribe(t *testing.T, mux *relaywire.Mux, args team.SubscribeArgs) *subscription {
	t.Helper()
	st, err := mux.Open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	c := proto.NewCodec(st)
	req, _ := proto.NewRequest(team.OpSubscribe, args)
	if err := c.WriteRequest(req); err != nil {
		t.Fatal(err)
	}
	resp, err := c.ReadResponse()
	if err != nil {
		t.Fatal(err)
	}
	s := &subscription{st: st, c: c}
	if err := resp.Decode(&s.res); err != nil {
		t.Fatal(err)
	}
	return s
}

// next returns the next event that is not a heartbeat.
func (s *subscription) next(t *testing.T) team.Event {
	t.Helper()
	_ = s.st.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		var ev team.Event
		if err := s.c.ReadJSON(&ev); err != nil {
			t.Fatalf("read event: %v", err)
		}
		if ev.Kind != team.EventHeartbeat {
			return ev
		}
	}
}

func deviceKey(t *testing.T, label string) *ecdsa.PrivateKey {
	t.Helper()
	d := sha256.Sum256([]byte("agentd-hub test key " + label))
	k, err := team.DeviceKeyFromScalar(d[:])
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func pubB64(t *testing.T, k *ecdsa.PrivateKey) string {
	b, err := team.MarshalPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return team.EncodeB64(b)
}

func device(t *testing.T, k *ecdsa.PrivateKey, name string, admin bool) team.Device {
	b, _ := team.MarshalPublicKey(&k.PublicKey)
	return team.Device{KID: team.KeyID(b), Pub: team.EncodeB64(b), Name: name, HW: true, Level: team.LevelTEE, Admin: admin}
}

// propose builds roster version v (prev = hash of the previous statement) signed by k.
func propose(t *testing.T, k *ecdsa.PrivateKey, body team.RosterBody, prev string) team.RosterProposeArgs {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	st := team.RosterStatement{Team: body.Team, Version: body.Version, Prev: prev, Body: team.HashHex(raw),
		IssuedAt: team.FormatTime(time.Now())}
	sig, err := team.SignStatement(k, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.RosterProposeArgs{Roster: team.RosterUpdate{Statement: team.SignedRoster{RosterStatement: st, Signature: sig}, Body: team.EncodeB64(raw)}}
}

func stHash(t *testing.T, a team.RosterProposeArgs) string {
	h, err := team.StatementHash(a.Roster.Statement.RosterStatement)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// ---- tests ----

func TestTeamLifecycle(t *testing.T) {
	ctx := context.Background()
	h := newHub(t, Config{HeartbeatInterval: time.Hour})
	ana, beto := newMember(t, "ana"), newMember(t, "beto")
	anaDev, betoDev := deviceKey(t, "ana"), deviceKey(t, "beto")

	// Bootstrap: ana redeems the init invite and is pending.
	r, err := ana.pair(ctx, h.boot)
	if err != nil || r.T != "pending" || r.Role != team.RoleAdmin || r.Team != "acme" {
		t.Fatalf("bootstrap pair: %+v %v", r, err)
	}
	if _, err := newMember(t, "eve").pair(ctx, h.boot); err == nil {
		t.Fatal("bootstrap invite redeemed twice")
	}
	anaMux := mustConnect(t, ana, h)
	var hr team.HelloResult
	if err := call(anaMux, team.OpHello, team.HelloArgs{V: 1}, &hr); err != nil || !hr.Pending || hr.User != "ana" || len(hr.Rosters) != 0 {
		t.Fatalf("pending hello: %+v %v", hr, err)
	}
	wantCode(t, call(anaMux, team.OpInvite, team.InviteArgs{}, nil), proto.CodeForbidden)
	wantCode(t, call(anaMux, team.OpPending, nil, nil), proto.CodeForbidden)
	var dr team.DeviceAddResult
	if err := call(anaMux, team.OpDeviceAdd, team.DeviceAddArgs{Pub: pubB64(t, anaDev), Name: "desk", HW: true, Level: "tee"}, &dr); err != nil || dr.State != "pending" {
		t.Fatalf("device_add: %+v %v", dr, err)
	}
	sub := subscribe(t, anaMux, team.SubscribeArgs{})

	// A stranger cannot connect.
	if _, err := newMember(t, "eve").connect(ctx, h); err == nil {
		t.Fatal("stranger connected")
	}

	anaM := team.Member{User: "ana", Display: "Ana", Role: team.RoleAdmin,
		Hosts: []team.Host{{Key: ana.key(), Label: "ana-pc"}}, Devices: []team.Device{device(t, anaDev, "desk", true)}}
	v1 := team.RosterBody{Team: "acme", Version: 1, Members: []team.Member{anaM},
		Channels: []team.Channel{{Name: "backend", Members: []string{"*"}, Post: []string{"*"}}}}

	// A genesis that does not list ana's host as admin is refused.
	bad := v1
	bad.Members = []team.Member{anaM}
	bad.Members[0].Hosts = []team.Host{{Key: newMember(t, "x").key()}}
	wantCode(t, call(anaMux, team.OpRosterPropose, propose(t, anaDev, bad, team.GenesisPrev), nil), proto.CodeInvalid)

	g := propose(t, anaDev, v1, team.GenesisPrev)
	var pr team.RosterProposeResult
	if err := call(anaMux, team.OpRosterPropose, g, &pr); err != nil || pr.Version != 1 {
		t.Fatalf("genesis: %+v %v", pr, err)
	}
	genesis := stHash(t, g)
	if h.Genesis() != genesis || h.RosterVersion() != 1 {
		t.Fatalf("genesis %s version %d", h.Genesis(), h.RosterVersion())
	}
	if ev := sub.next(t); ev.Kind != team.EventRoster {
		t.Fatalf("want roster event, got %+v", ev)
	} else {
		var u team.RosterUpdate
		_ = json.Unmarshal(ev.Data, &u)
		if u.Statement.Version != 1 || u.Body != g.Roster.Body {
			t.Fatalf("roster event %+v", u)
		}
	}
	if ev := sub.next(t); ev.Kind != team.EventMemberChanged {
		t.Fatalf("want member.changed, got %+v", ev)
	}
	hr = team.HelloResult{}
	if err := call(anaMux, team.OpHello, team.HelloArgs{V: 1}, &hr); err != nil || hr.Pending || len(hr.Rosters) != 1 || hr.Roster == nil {
		t.Fatalf("member hello: %+v %v", hr, err)
	}
	if err := call(anaMux, team.OpDeviceAdd, team.DeviceAddArgs{Pub: pubB64(t, anaDev)}, &dr); err != nil || dr.State != "active" {
		t.Fatalf("device_add of a listed key: %+v %v", dr, err)
	}

	// Ana invites beto.
	var ir team.InviteResult
	if err := call(anaMux, team.OpInvite, team.InviteArgs{Role: team.RoleMember, TTL: "5m"}, &ir); err != nil {
		t.Fatal(err)
	}
	wantCode(t, call(anaMux, team.OpInvite, team.InviteArgs{TTL: "2h"}, nil), proto.CodeInvalid)
	inv, err := team.ParseInvite(ir.Link)
	if err != nil || inv.Genesis != genesis || inv.Team != "acme" || inv.Route != h.Route() {
		t.Fatalf("invite %+v %v", inv, err)
	}
	if r, err := beto.pair(ctx, inv); err != nil || r.T != "pending" || r.Role != team.RoleMember {
		t.Fatalf("beto pair: %+v %v", r, err)
	}
	if ev := sub.next(t); ev.Kind != team.EventMemberChanged || !strings.Contains(string(ev.Data), `"pending":true`) {
		t.Fatalf("admin pending event: %+v", ev)
	}
	betoMux := mustConnect(t, beto, h)
	betoSub := subscribe(t, betoMux, team.SubscribeArgs{})
	if err := call(betoMux, team.OpHello, team.HelloArgs{V: 1}, &hr); err != nil || !hr.Pending {
		t.Fatalf("beto hello: %+v %v", hr, err)
	}
	wantCode(t, call(betoMux, team.OpRosterPropose, g, nil), proto.CodeForbidden)
	if err := call(betoMux, team.OpDeviceAdd, team.DeviceAddArgs{Pub: pubB64(t, betoDev), Name: "pixel", HW: true}, &dr); err != nil {
		t.Fatal(err)
	}
	if ev := sub.next(t); ev.Kind != team.EventMemberChanged || !strings.Contains(string(ev.Data), dr.KID) {
		t.Fatalf("admin device event: %+v", ev)
	}
	var pend team.PendingResult
	if err := call(anaMux, team.OpPending, nil, &pend); err != nil {
		t.Fatal(err)
	}
	if len(pend.Members) != 1 || pend.Members[0].User != "beto" || pend.Members[0].HostKey != beto.key() ||
		pend.Members[0].HostLabel != "beto-pc" || len(pend.Members[0].Devices) != 1 || len(pend.Devices) != 1 {
		t.Fatalf("pending %+v", pend)
	}

	// Roster v2 adds beto (signed by ana's admin device).
	betoM := team.Member{User: "beto", Role: team.RoleMember, Hosts: []team.Host{{Key: beto.key()}},
		Devices: []team.Device{device(t, betoDev, "pixel", false)}, Areas: []string{"db"}}
	v2 := v1
	v2.Version, v2.Members = 2, []team.Member{anaM, betoM}
	p2 := propose(t, anaDev, v2, genesis)
	if err := call(anaMux, team.OpRosterPropose, p2, &pr); err != nil || pr.Version != 2 {
		t.Fatalf("v2: %+v %v", pr, err)
	}
	if ev := sub.next(t); ev.Kind != team.EventRoster {
		t.Fatalf("ana: want roster v2, got %+v", ev)
	}
	if ev := sub.next(t); ev.Kind != team.EventMemberChanged || !strings.Contains(string(ev.Data), `"beto"`) {
		t.Fatalf("ana: want beto added, got %+v", ev)
	}
	if ev := betoSub.next(t); ev.Kind != team.EventRoster {
		t.Fatalf("beto: want roster, got %+v", ev)
	}
	if err := call(betoMux, team.OpPending, nil, &pend); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("member pending: %v", err)
	}
	hr = team.HelloResult{}
	if err := call(betoMux, team.OpHello, team.HelloArgs{V: 1}, &hr); err != nil || hr.Pending || len(hr.Rosters) != 2 {
		t.Fatalf("beto member hello: %+v %v", hr, err)
	}
	hr = team.HelloResult{}
	if err := call(betoMux, team.OpHello, team.HelloArgs{V: 1, RosterVersion: 1}, &hr); err != nil || len(hr.Rosters) != 1 || hr.Rosters[0].Statement.Version != 2 {
		t.Fatalf("hello after v1: %+v %v", hr, err)
	}
	if err := call(anaMux, team.OpPending, nil, &pend); err != nil || len(pend.Members) != 0 || len(pend.Devices) != 0 {
		t.Fatalf("pending after v2: %+v %v", pend, err)
	}

	// Non-admin proposal, replay, fork and a non-admin signature are refused.
	v3 := v2
	v3.Version, v3.Name = 3, "renamed"
	wantCode(t, call(betoMux, team.OpRosterPropose, propose(t, betoDev, v3, stHash(t, p2)), nil), proto.CodeForbidden)
	wantCode(t, call(anaMux, team.OpRosterPropose, p2, nil), proto.CodeConflict)
	fork := v2
	fork.Name = "fork"
	wantCode(t, call(anaMux, team.OpRosterPropose, propose(t, anaDev, fork, genesis), nil), proto.CodeConflict)
	wantCode(t, call(anaMux, team.OpRosterPropose, propose(t, betoDev, v3, stHash(t, p2)), nil), proto.CodeForbidden)
	wantCode(t, call(anaMux, team.OpRosterPropose, propose(t, anaDev, v3, genesis), nil), proto.CodeConflict)

	// v3 removes beto: his tunnel is closed and he can no longer connect.
	v3 = v1
	v3.Version = 3
	if err := call(anaMux, team.OpRosterPropose, propose(t, anaDev, v3, stHash(t, p2)), &pr); err != nil {
		t.Fatal(err)
	}
	select {
	case <-betoMux.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("removed member's tunnel stayed open")
	}
	if _, err := beto.connect(ctx, h); err == nil {
		t.Fatal("removed member connected")
	}
	if ev := sub.next(t); ev.Kind != team.EventRoster {
		t.Fatalf("want roster v3, got %+v", ev)
	}
	ev := sub.next(t)
	var mc team.MemberChangedEvent
	_ = json.Unmarshal(ev.Data, &mc)
	if ev.Kind != team.EventMemberChanged || mc.User != "beto" || !mc.Removed {
		t.Fatalf("want beto removed, got %+v", ev)
	}

	// Restart: the chain is restored and the subscriber got bye.
	_ = h.Close()
	_ = sub.st.SetReadDeadline(time.Now().Add(5 * time.Second))
	var bye team.Event
	if err := sub.c.ReadJSON(&bye); err != nil || bye.Kind != team.EventBye {
		t.Fatalf("want bye, got %+v %v", bye, err)
	}
	h.open(t, Config{})
	if h.RosterVersion() != 3 || h.Genesis() != genesis {
		t.Fatalf("restored version %d", h.RosterVersion())
	}
	anaMux2 := mustConnect(t, ana, h)
	hr = team.HelloResult{}
	if err := call(anaMux2, team.OpHello, team.HelloArgs{V: 1, RosterVersion: 3}, &hr); err != nil || len(hr.Rosters) != 0 {
		t.Fatalf("hello after restart: %+v %v", hr, err)
	}
	st, err := Status(h.dir)
	if err != nil || st.RosterVersion != 3 || st.Members != 1 || st.Team != "acme" || !st.AuditOK {
		t.Fatalf("status %+v %v", st, err)
	}
	n, err := VerifyAudit(filepath.Join(h.dir, AuditFileName))
	if err != nil || n < 10 {
		t.Fatalf("audit %d %v", n, err)
	}
	b, _ := os.ReadFile(filepath.Join(h.dir, AuditFileName))
	for _, secret := range []string{team.EncodeB64(h.boot.Code), team.EncodeB64(inv.Code), ana.key(), g.Roster.Statement.Sig} {
		if strings.Contains(string(b), secret) {
			t.Fatal("audit log leaks a code, key or signature")
		}
	}
}

func TestBadPSKBurnsInvite(t *testing.T) {
	ctx := context.Background()
	h := newHub(t, Config{})
	inv := h.boot
	wrong := inv
	wrong.Code = make([]byte, 32)
	for i := 0; i < team.InviteFailBurn; i++ {
		if _, err := newMember(t, "ana").pair(ctx, wrong); err == nil {
			t.Fatal("wrong code paired")
		}
	}
	// The hub counts the failure when the join does not arrive: wait for it.
	waitFor(t, "invite burnt", func() bool {
		i, err := h.store.Invite(ctx, inv.ID)
		return err == nil && i.Failures >= team.InviteFailBurn
	})
	if _, err := newMember(t, "ana").pair(ctx, inv); err == nil {
		t.Fatal("burnt invite still redeemable")
	}
	st, _ := Status(h.dir)
	if st.LiveInvites != 0 {
		t.Fatalf("live invites %d", st.LiveInvites)
	}
}

func TestPairingLockout(t *testing.T) {
	ctx := context.Background()
	h := newHub(t, Config{})
	unknown := h.boot
	unknown.ID = "0123456789abcdef"
	for i := 0; i < team.PairFailLimit; i++ {
		_, _ = newMember(t, "x").pair(ctx, unknown)
	}
	if _, err := newMember(t, "ana").pair(ctx, h.boot); err == nil {
		t.Fatal("pairing not locked after too many failures")
	}
}

// bootstrapped returns a hub with ana as the only (admin) member.
func bootstrapped(t *testing.T, cfg Config) (*testHub, *member, *relaywire.Mux, *ecdsa.PrivateKey) {
	t.Helper()
	ctx := context.Background()
	h := newHub(t, cfg)
	ana := newMember(t, "ana")
	if _, err := ana.pair(ctx, h.boot); err != nil {
		t.Fatal(err)
	}
	mux := mustConnect(t, ana, h)
	k := deviceKey(t, "ana")
	body := team.RosterBody{Team: "acme", Version: 1, Members: []team.Member{{User: "ana", Role: team.RoleAdmin,
		Hosts: []team.Host{{Key: ana.key()}}, Devices: []team.Device{device(t, k, "desk", true)}}}}
	if err := call(mux, team.OpRosterPropose, propose(t, k, body, team.GenesisPrev), nil); err != nil {
		t.Fatal(err)
	}
	return h, ana, mux, k
}

func TestSubscribeReplayAndResync(t *testing.T) {
	h, _, mux, _ := bootstrapped(t, Config{EventRing: 8, HeartbeatInterval: time.Hour})
	addDevice := func(label string) {
		t.Helper()
		if err := call(mux, team.OpDeviceAdd, team.DeviceAddArgs{Pub: pubB64(t, deviceKey(t, label))}, nil); err != nil {
			t.Fatal(err)
		}
	}
	first := subscribe(t, mux, team.SubscribeArgs{})
	addDevice("p1")
	addDevice("p2")
	e1, e2 := first.next(t), first.next(t)
	if e2.Seq != e1.Seq+1 || e1.Epoch != h.Epoch() {
		t.Fatalf("seqs %d %d", e1.Seq, e2.Seq)
	}
	// Replay from e1: only e2.
	rep := subscribe(t, mux, team.SubscribeArgs{SinceSeq: e1.Seq, Epoch: h.Epoch()})
	if ev := rep.next(t); ev.Seq != e2.Seq {
		t.Fatalf("replay got %+v", ev)
	}
	addDevice("p3")
	if ev := rep.next(t); ev.Seq != e2.Seq+1 {
		t.Fatalf("live after replay %+v", ev)
	}
	// since_seq without epoch is invalid.
	st, _ := mux.Open()
	c := proto.NewCodec(st)
	req, _ := proto.NewRequest(team.OpSubscribe, team.SubscribeArgs{SinceSeq: 1})
	_ = c.WriteRequest(req)
	resp, _ := c.ReadResponse()
	wantCode(t, resp.Decode(nil), proto.CodeInvalid)
	_ = st.Close()
	// Another epoch: resync.
	if ev := subscribe(t, mux, team.SubscribeArgs{SinceSeq: 1, Epoch: "other"}).next(t); ev.Kind != team.EventResync ||
		!strings.Contains(string(ev.Data), ResyncEpochChanged) {
		t.Fatalf("epoch mismatch: %+v", ev)
	}
	// Out of the ring: resync.
	for i := 0; i < 10; i++ {
		addDevice("q" + string(rune('a'+i)))
	}
	if ev := subscribe(t, mux, team.SubscribeArgs{SinceSeq: 1, Epoch: h.Epoch()}).next(t); ev.Kind != team.EventResync ||
		!strings.Contains(string(ev.Data), ResyncSinceTooOld) {
		t.Fatalf("too old: %+v", ev)
	}
}

func TestHelloVersionAndUnknownOp(t *testing.T) {
	_, _, mux, _ := bootstrapped(t, Config{})
	wantCode(t, call(mux, team.OpHello, team.HelloArgs{V: 2}, nil), proto.CodeInvalid)
	wantCode(t, call(mux, team.OpPost, team.PostArgs{}, nil), proto.CodeInvalid)
	wantCode(t, call(mux, team.OpDeviceAdd, team.DeviceAddArgs{Pub: "bad"}, nil), proto.CodeInvalid)
}

func TestAuditRotationKeepsChain(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, AuditFileName)
	a := openAudit(p, 1000, time.Now)
	for i := 0; i < 20; i++ {
		if err := a.Write("connect", map[string]any{"user": "ana", "i": i}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Fatal("no rotation")
	}
	if _, err := VerifyAudit(p); err != nil {
		t.Fatal(err)
	}
	// Reopening continues the chain.
	a = openAudit(p, 1000, time.Now)
	_ = a.Write("disconnect", nil)
	if _, err := VerifyAudit(p); err != nil {
		t.Fatal(err)
	}
	// Tampering breaks it.
	b, _ := os.ReadFile(p + ".1")
	if strings.Count(string(b), "\n") < 2 {
		t.Fatalf("rotated file too short: %s", b)
	}
	b = []byte(strings.Replace(string(b), `"ana"`, `"eve"`, 1))
	_ = os.WriteFile(p+".1", b, 0o600)
	if _, err := VerifyAudit(p); err == nil {
		t.Fatal("tampered audit verifies")
	}
}

func TestOpenLockAndInitRules(t *testing.T) {
	h := newHub(t, Config{})
	if _, err := Open(Config{Dir: h.dir}); err == nil {
		t.Fatal("second hub on the same state dir")
	}
	if _, err := Init(InitOptions{Dir: h.dir, Team: "other", RelayURL: h.relay}); err == nil {
		t.Fatal("init with another team")
	}
	// Re-init before any roster: a new bootstrap invite (the old one stays live, max 3).
	if _, err := Init(InitOptions{Dir: h.dir, Team: "acme", RelayURL: h.relay}); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(Config{Dir: filepath.Join(t.TempDir(), "none")}); err == nil {
		t.Fatal("open of an uninitialised dir")
	}
	fi, _ := os.Stat(h.dir)
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", fi.Mode().Perm())
	}
	for _, f := range []string{HostKeyFileName, DBFileName} {
		fi, err := os.Stat(filepath.Join(h.dir, f))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode %v %v", f, fi, err)
		}
	}
}
