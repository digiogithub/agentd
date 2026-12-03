package teamgroup_test

import (
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/teamgroup"
	"github.com/digiogithub/agentd/internal/team"
)

var now = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

type fx struct {
	roster     *team.Roster
	jose, beto *ecdsa.PrivateKey
	other      *ecdsa.PrivateKey
	entries    []team.LedgerEntry
	nextLSeq   uint64
}

func newFx(t *testing.T) *fx {
	t.Helper()
	gen := func() *ecdsa.PrivateKey {
		k, err := team.GenerateDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	f := &fx{jose: gen(), beto: gen(), other: gen(), nextLSeq: 1}
	dev := func(k *ecdsa.PrivateKey, admin bool) team.Device {
		spki, _ := team.MarshalPublicKey(&k.PublicKey)
		return team.Device{KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: "pc", Admin: admin}
	}
	hk := func(b byte) []team.Host {
		raw := make([]byte, 32)
		raw[0] = b
		return []team.Host{{Key: team.EncodeB64(raw), Label: "h"}}
	}
	body := team.RosterBody{Team: "acme", Version: 2, Name: "acme", Members: []team.Member{
		{User: "jose", Role: team.RoleAdmin, Hosts: hk(1), Devices: []team.Device{dev(f.jose, true)}, Since: 1},
		{User: "beto", Role: team.RoleMember, Hosts: hk(2), Devices: []team.Device{dev(f.beto, false)}, Since: 1},
	}}
	if err := body.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(body)
	f.roster = &team.Roster{Raw: raw, Body: body}
	return f
}

func (f *fx) env(k *ecdsa.PrivateKey) teamgroup.Env {
	return teamgroup.Env{Priv: k, Head: f.roster, Entries: f.entries}
}

// accept appends a result to the ledger the way the hub would.
func (f *fx) accept(r *teamgroup.Result) {
	f.entries = append(f.entries, team.LedgerEntry{LSeq: f.nextLSeq, SignedGroupStatement: r.Statement})
	f.nextLSeq++
}

func TestGroupLifecycle(t *testing.T) {
	f := newFx(t)
	r, err := f.env(f.jose).Create("ops", "Operaciones", team.JoinApproval, now)
	if err != nil || r.State != team.GroupStateCreated {
		t.Fatalf("create: %+v %v", r, err)
	}
	if st := r.Statement; st.User != "jose" || st.Seq != 1 || st.Prev != team.GenesisPrev || st.Roster != 2 || st.Team != "acme" {
		t.Fatalf("statement %+v", st)
	}
	// The signature verifies against the roster, as the hub does.
	if err := r.Statement.Verify(f.roster.Body.Resolver()); err != nil {
		t.Fatal(err)
	}
	f.accept(r)

	// beto asks to join: pending, chain starts at 1.
	r, err = f.env(f.beto).Join("ops", now)
	if err != nil || r.State != team.GroupStatePending || r.Statement.Seq != 1 {
		t.Fatalf("join: %+v %v", r, err)
	}
	f.accept(r)

	// jose approves the open request; seq continues his chain with the hash of the create.
	gs := f.env(f.jose).State()
	g, _ := gs.Group("ops")
	if len(g.Pending) != 1 {
		t.Fatalf("pending %+v", g.Pending)
	}
	r, err = f.env(f.jose).Approve("ops", g.Pending[0], true, now)
	if err != nil || r.State != team.GroupStateApproved {
		t.Fatalf("approve: %+v %v", r, err)
	}
	if r.Statement.Seq != 2 || r.Statement.Prev != f.entries[0].GroupStatement.Hash() {
		t.Fatalf("chain %+v", r.Statement)
	}
	f.accept(r)
	if !f.env(f.beto).State().IsMember("beto", "ops") {
		t.Fatal("beto is not a member")
	}

	// beto leaves.
	r, err = f.env(f.beto).Leave("ops", now)
	if err != nil || r.State != team.GroupStateLeft {
		t.Fatalf("leave: %+v %v", r, err)
	}
}

func TestDenyAndWithdraw(t *testing.T) {
	f := newFx(t)
	r, _ := f.env(f.jose).Create("ops", "", team.JoinApproval, now)
	f.accept(r)
	r, _ = f.env(f.beto).Join("ops", now)
	f.accept(r)
	// Withdrawing own request is a leave.
	if w, err := f.env(f.beto).Leave("ops", now); err != nil || w.State != team.GroupStateWithdrawn {
		t.Fatalf("withdraw: %+v %v", w, err)
	}
	g, _ := f.env(f.jose).State().Group("ops")
	d, err := f.env(f.jose).Approve("ops", g.Pending[0], false, now)
	if err != nil || d.State != team.GroupStateDenied || d.Statement.Decision != team.GroupDecisionDeny {
		t.Fatalf("deny: %+v %v", d, err)
	}
}

func TestRefusals(t *testing.T) {
	f := newFx(t)
	// A key the roster does not list.
	if _, err := f.env(f.other).Join("ops", now); !errors.Is(err, teamgroup.ErrKeyNotInRoster) {
		t.Fatalf("other key: %v", err)
	}
	// Unknown group, bad name and bad join mode never reach the daemon.
	if _, err := f.env(f.beto).Join("nada", now); !errors.Is(err, team.ErrGroupNotFound) {
		t.Fatalf("unknown group: %v", err)
	}
	if _, err := f.env(f.jose).Create("Bad Name", "", team.JoinOpen, now); err == nil {
		t.Fatal("bad name accepted")
	}
	if _, err := f.env(f.jose).Create("ops", "", "wide", now); err == nil {
		t.Fatal("bad join accepted")
	}
	r, err := f.env(f.jose).Create("ops", "", team.JoinOpen, now)
	if err != nil {
		t.Fatal(err)
	}
	f.accept(r)
	// Name taken, already a member.
	if _, err := f.env(f.beto).Create("ops", "", team.JoinOpen, now); !errors.Is(err, team.ErrGroupConflict) {
		t.Fatalf("taken: %v", err)
	}
	if _, err := f.env(f.jose).Join("ops", now); !errors.Is(err, team.ErrGroupConflict) {
		t.Fatalf("already member: %v", err)
	}
	// Closed groups ignore self-joins.
	c, _ := f.env(f.jose).Create("cerrado", "", team.JoinClosed, now)
	f.accept(c)
	if _, err := f.env(f.beto).Join("cerrado", now); err == nil {
		t.Fatal("closed group accepted a self-join")
	}
}
