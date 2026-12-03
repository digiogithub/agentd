package core_test

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/core"
	"github.com/digiogithub/agentd/internal/desktopui/devicekey"
	"github.com/digiogithub/agentd/internal/desktopui/teamask"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// askRoster is a roster of acme listing jose (this daemon's user) with the
// given device keys, and ana.
func askRoster(t *testing.T, keys ...*ecdsa.PrivateKey) (*proto.TeamMembersResult, *team.RosterBody) {
	t.Helper()
	var devs []team.Device
	for _, k := range keys {
		spki, _ := team.MarshalPublicKey(&k.PublicKey)
		devs = append(devs, team.Device{KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: "pc", Admin: true})
	}
	hk := func(b byte) []team.Host {
		raw := make([]byte, 32)
		raw[0] = b
		return []team.Host{{Key: team.EncodeB64(raw), Label: "h"}}
	}
	other, _ := team.GenerateDeviceKey()
	ospki, _ := team.MarshalPublicKey(&other.PublicKey)
	body := team.RosterBody{Team: "acme", Version: 1, Name: "acme", Members: []team.Member{
		{User: "jose", Role: team.RoleAdmin, Hosts: hk(1), Devices: devs},
		{User: "ana", Role: team.RoleMember, Hosts: hk(2), Devices: []team.Device{{KID: team.KeyID(ospki), Pub: team.EncodeB64(ospki)}}},
	}}
	if err := body.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(body)
	return &proto.TeamMembersResult{Team: "acme", Version: 1, Body: team.EncodeB64(raw), Statement: proto.TeamRosterStatement{
		Team: "acme", Version: 1, Prev: team.GenesisPrev, Body: team.HashHex(raw), IssuedAt: team.FormatTime(time.Now()), KID: "k", Sig: "s"}}, &body
}

func askFor(id, from, owner, state string, reviewers ...string) team.AskInfo {
	st := team.AskStatement{Team: "acme", Ask: id, From: from, To: "@jose", Question: "¿Migro?", Options: []string{"Sí", "No"},
		Created: team.FormatTime(time.Now().Add(-time.Minute))}
	q, _ := st.QHash()
	return team.AskInfo{AskStatement: st, Owner: owner, QHash: q, State: state, Reviewers: reviewers,
		Expires: team.FormatTime(time.Now().Add(time.Hour))}
}

func newAskBackend(t *testing.T, fd *fakeDaemon, key devicekey.Store) *core.Backend {
	t.Helper()
	opts := sshOpts(isolate(t), fd.sock)
	opts.BoardDebounce = 20 * time.Millisecond
	opts.DeviceKey = key
	return newBackend(t, opts)
}

func memKey(t *testing.T) (*devicekey.Memory, *ecdsa.PrivateKey) {
	t.Helper()
	m := devicekey.NewMemory()
	k, _, err := m.Create("test")
	if err != nil {
		t.Fatal(err)
	}
	return m, k
}

func (f *fakeDaemon) askOpsSent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.askOps...)
}

func TestTeamAskAnswerSignsWithDeviceKey(t *testing.T) {
	fd := newFakeDaemon(t)
	store, key := memKey(t)
	res, body := askRoster(t, key)
	ask := askFor("a1", "ana/claude@db", "ana", team.AskPendingReviewer, "jose")
	fd.mu.Lock()
	fd.members, fd.asks = res, map[string][]team.AskInfo{backend.AskRoleReviewer: {ask}}
	fd.mu.Unlock()
	b := newAskBackend(t, fd, store)
	ctx := context.Background()

	if _, err := b.TeamAskAnswer(ctx, backend.LocalHostID, "acme", "a1", backend.ReviewChanges, "ojo con el índice"); err != nil {
		t.Fatal(err)
	}
	ops := fd.askOpsSent()
	if len(ops) != 1 || !strings.HasPrefix(ops[0], proto.OpTeamAskAnswer+" ") {
		t.Fatalf("ops %q", ops)
	}
	var args proto.TeamAskAnswerArgs
	if err := json.Unmarshal([]byte(strings.TrimPrefix(ops[0], proto.OpTeamAskAnswer+" ")), &args); err != nil {
		t.Fatal(err)
	}
	var review team.SignedReview
	if err := json.Unmarshal(args.Review, &review); err != nil {
		t.Fatal(err)
	}
	if args.Team != "acme" || args.Ask != "a1" || args.Text != "ojo con el índice" ||
		review.Decision != team.DecisionChanges || review.Reviewer != "jose" {
		t.Fatalf("args %+v review %+v", args, review.ReviewStatement)
	}
	// What the hub does with it: verifies against the roster head.
	if err := team.CheckReview(&ask, review, args.Text, body, time.Now()); err != nil {
		t.Fatalf("the hub would refuse the review: %v", err)
	}
}

func TestTeamAskConfirmAndPre(t *testing.T) {
	fd := newFakeDaemon(t)
	store, key := memKey(t)
	res, body := askRoster(t, key)
	// An owner's ask with a review of ana's.
	owned := askFor("a2", "jose/pando@agentd", "jose", team.AskPendingOwner, "ana")
	rv := team.ReviewStatement{Team: "acme", Ask: "a2", QHash: owned.QHash, Reviewer: "ana", Decision: team.DecisionApprove,
		Text: team.TextHash("vale"), At: team.FormatTime(time.Now()), Expires: owned.Expires}
	owned.Review = &team.SignedReview{ReviewStatement: rv, Signature: team.Signature{KID: "x", Sig: "y"}}
	owned.ReviewText = "vale"
	pre := askFor("a3", "jose/claude@docs", "jose", team.AskPendingOwnerPre, "ana")
	fd.mu.Lock()
	fd.members, fd.asks = res, map[string][]team.AskInfo{backend.AskRoleOwner: {owned, pre}}
	fd.mu.Unlock()
	b := newAskBackend(t, fd, store)
	ctx := context.Background()
	if _, err := b.TeamAskConfirm(ctx, backend.LocalHostID, "acme", "a2", backend.ConfirmYes, "hazlo aparte"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.TeamAskConfirm(ctx, backend.LocalHostID, "acme", "a3", backend.ConfirmReject, "no"); err != nil {
		t.Fatal(err)
	}
	ops := fd.askOpsSent()
	if len(ops) != 2 {
		t.Fatalf("ops %q", ops)
	}
	decode := func(op string) (proto.TeamAskConfirmArgs, team.SignedConfirm) {
		var a proto.TeamAskConfirmArgs
		if err := json.Unmarshal([]byte(strings.TrimPrefix(op, proto.OpTeamAskConfirm+" ")), &a); err != nil {
			t.Fatal(err)
		}
		var c team.SignedConfirm
		if err := json.Unmarshal(a.Confirm, &c); err != nil {
			t.Fatal(err)
		}
		return a, c
	}
	a, c := decode(ops[0])
	if err := team.CheckConfirm(&owned, c, a.Text, owned.Review, body, time.Now()); err != nil || c.IsPre() || c.Decision != team.DecisionConfirm {
		t.Errorf("confirm %+v: %v", c.ConfirmStatement, err)
	}
	a, c = decode(ops[1])
	if err := team.CheckConfirm(&pre, c, a.Text, nil, body, time.Now()); err != nil || !c.IsPre() || c.Decision != team.DecisionReject {
		t.Errorf("pre-approval %+v: %v", c.ConfirmStatement, err)
	}
	// Forward is a plain op.
	if r, err := b.TeamAskForward(ctx, backend.LocalHostID, "acme", "a2", "area:db"); err != nil || r.Ask != "a9" {
		t.Errorf("forward %+v err %v", r, err)
	}
}

func TestTeamAskRefusedBeforeAnyOpWhenKeyNotInRoster(t *testing.T) {
	fd := newFakeDaemon(t)
	_, listed := memKey(t)
	unlisted, _ := memKey(t)
	res, _ := askRoster(t, listed) // the desktop's key is not a device of anybody
	fd.mu.Lock()
	fd.members = res
	fd.asks = map[string][]team.AskInfo{
		backend.AskRoleReviewer: {askFor("a1", "ana/claude@db", "ana", team.AskPendingReviewer, "jose")},
		backend.AskRoleOwner:    {askFor("a2", "jose/pando@agentd", "jose", team.AskPendingOwnerPre, "ana")},
	}
	fd.mu.Unlock()
	b := newAskBackend(t, fd, unlisted)
	ctx := context.Background()
	if _, err := b.TeamAskAnswer(ctx, backend.LocalHostID, "acme", "a1", backend.ReviewApprove, ""); !errors.Is(err, teamask.ErrKeyNotInRoster) {
		t.Errorf("answer: %v", err)
	}
	if _, err := b.TeamAskConfirm(ctx, backend.LocalHostID, "acme", "a2", backend.ConfirmYes, ""); !errors.Is(err, teamask.ErrKeyNotInRoster) {
		t.Errorf("confirm: %v", err)
	}
	if ops := fd.askOpsSent(); len(ops) != 0 {
		t.Errorf("ops sent with an unlisted key: %q", ops)
	}
	// No key store / no key yet: a clear error too.
	for _, st := range []devicekey.Store{nil, devicekey.NewMemory()} {
		nb := newAskBackend(t, fd, st)
		if _, err := nb.TeamAskAnswer(ctx, backend.LocalHostID, "acme", "a1", backend.ReviewApprove, ""); !errors.Is(err, core.ErrNoDeviceKey) {
			t.Errorf("no key: %v", err)
		}
	}
	// A stale ask (not listed any more) is a conflict.
	store, _ := memKey(t)
	sb := newAskBackend(t, fd, store)
	if _, err := sb.TeamAskAnswer(ctx, backend.LocalHostID, "acme", "gone", backend.ReviewApprove, ""); proto.CodeOf(err) != proto.CodeConflict {
		t.Errorf("stale: %v", err)
	}
}

func (f *fakeDaemon) askCalls() []proto.TeamAsksArgs {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]proto.TeamAsksArgs(nil), f.askArgs...)
}

func TestWatchTeamsRefreshesAsksOnTeamAskEvents(t *testing.T) {
	fd := newFakeDaemon(t)
	fd.mu.Lock()
	fd.asks = map[string][]team.AskInfo{backend.AskRoleReviewer: {askFor("a1", "ana/claude@db", "ana", team.AskPendingReviewer, "jose")}}
	fd.mu.Unlock()
	b := newAskBackend(t, fd, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Nobody watches: no asks are fetched.
	time.Sleep(100 * time.Millisecond)
	if n := len(fd.askCalls()); n != 0 {
		t.Fatalf("%d team_asks calls with no watcher", n)
	}
	ch := b.WatchTeams(ctx, false)
	got := waitTeams(t, ch, "asks", func(ts []backend.HostTeam) bool { return len(ts) == 1 && len(ts[0].Asks) == 1 })
	if a := got[0].Asks[0]; a.Role != backend.AskRoleReviewer || a.Ask != "a1" || !a.WaitingForMe() || got[0].AsksErr != "" {
		t.Fatalf("asks %+v", got[0].Asks)
	}
	// One query per role with the states a decision is expected in.
	var sawReviewer, sawOwner bool
	for _, c := range fd.askCalls() {
		switch c.Role {
		case backend.AskRoleReviewer:
			sawReviewer = len(c.States) == 1 && c.States[0] == team.AskPendingReviewer && c.Team == "acme"
		case backend.AskRoleOwner:
			sawOwner = len(c.States) == 2 && c.States[0] == team.AskPendingOwnerPre && c.States[1] == team.AskPendingOwner
		}
	}
	if !sawReviewer || !sawOwner {
		t.Errorf("queries %+v", fd.askCalls())
	}
	waitFor(t, "subscription", func() bool {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		return len(fd.subs) == 1
	})
	// A team.ask event: the asks are fetched again (the new one shows, the
	// answered one goes).
	before := len(fd.askCalls())
	fd.mu.Lock()
	fd.asks = map[string][]team.AskInfo{
		backend.AskRoleReviewer: {askFor("a5", "carla/codex@api", "carla", team.AskPendingReviewer, "jose")},
		backend.AskRoleOwner:    {askFor("a6", "jose/pando@agentd", "jose", team.AskPendingOwner, "ana")},
	}
	fd.mu.Unlock()
	fd.emit(proto.Event{Seq: 40, Epoch: "E1", Kind: proto.EvTeamAsk,
		Data: rawJSON(proto.TeamAskEventData{Team: "acme", Ask: "a5", State: team.AskPendingReviewer, Role: backend.AskRoleReviewer})})
	waitFor(t, "refresh after team.ask", func() bool { return len(fd.askCalls()) > before })
	got = waitTeams(t, ch, "new asks", func(ts []backend.HostTeam) bool {
		return len(ts) == 1 && len(ts[0].Asks) == 2
	})
	ids := []string{got[0].Asks[0].Ask, got[0].Asks[1].Ask}
	if !(ids[0] == "a5" && ids[1] == "a6" || ids[0] == "a6" && ids[1] == "a5") {
		t.Errorf("asks %v", ids)
	}
	// An older daemon without op team_asks: the error is kept, no retries.
	cancel()
	fd2 := newFakeDaemon(t)
	fd2.mu.Lock()
	fd2.noAsks = true
	fd2.mu.Unlock()
	b2 := newAskBackend(t, fd2, nil)
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	got = waitTeams(t, b2.WatchTeams(ctx2, false), "no asks op", func(ts []backend.HostTeam) bool {
		return len(ts) == 1 && ts[0].AsksErr != ""
	})
	if len(got[0].Asks) != 0 {
		t.Errorf("asks %+v", got[0].Asks)
	}
}
