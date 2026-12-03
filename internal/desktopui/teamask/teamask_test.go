package teamask_test

import (
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/teamask"
	"github.com/digiogithub/agentd/internal/team"
)

var now = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

type fx struct {
	roster *team.Roster
	ask    team.AskInfo
	jose   *ecdsa.PrivateKey // owner of the asking agent
	beto   *ecdsa.PrivateKey // reviewer
	other  *ecdsa.PrivateKey // not in the roster
}

func newFx(t *testing.T, hw bool) *fx {
	t.Helper()
	gen := func() *ecdsa.PrivateKey {
		k, err := team.GenerateDeviceKey()
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	f := &fx{jose: gen(), beto: gen(), other: gen()}
	dev := func(k *ecdsa.PrivateKey, admin bool) team.Device {
		spki, _ := team.MarshalPublicKey(&k.PublicKey)
		return team.Device{KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: "pc", HW: hw, Admin: admin}
	}
	hk := func(b byte) []team.Host {
		raw := make([]byte, 32)
		raw[0] = b
		return []team.Host{{Key: team.EncodeB64(raw), Label: "h"}}
	}
	body := team.RosterBody{Team: "acme", Version: 1, Name: "acme", Members: []team.Member{
		{User: "jose", Role: team.RoleAdmin, Hosts: hk(1), Devices: []team.Device{dev(f.jose, true)}},
		{User: "beto", Role: team.RoleMember, Hosts: hk(2), Devices: []team.Device{dev(f.beto, false)}},
	}}
	if err := body.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(body)
	f.roster = &team.Roster{Raw: raw, Body: body}
	st := team.AskStatement{Team: "acme", Ask: "a1", From: "jose/claude@db", To: "@beto", Question: "¿Migro?",
		Options: []string{"sí", "no"}, Task: "t1", Created: team.FormatTime(now.Add(-time.Minute))}
	q, err := st.QHash()
	if err != nil {
		t.Fatal(err)
	}
	f.ask = team.AskInfo{AskStatement: st, Owner: "jose", QHash: q, State: team.AskPendingReviewer,
		Reviewers: []string{"beto"}, Expires: team.FormatTime(now.Add(time.Hour))}
	return f
}

func TestReviewVerifiesAgainstRoster(t *testing.T) {
	f := newFx(t, false)
	for _, dec := range []string{team.DecisionApprove, team.DecisionChanges, team.DecisionReject} {
		r, err := teamask.SignReview(f.beto, f.roster, &f.ask, dec, "ojo con el índice", now)
		if err != nil {
			t.Fatalf("%s: %v", dec, err)
		}
		if r.Reviewer != "beto" || r.Decision != dec || r.Text != team.TextHash("ojo con el índice") || r.Expires != f.ask.Expires {
			t.Errorf("%s: statement %+v", dec, r.ReviewStatement)
		}
		// What the hub and the owner daemon do.
		if err := team.CheckReview(&f.ask, *r, "ojo con el índice", &f.roster.Body, now); err != nil {
			t.Errorf("%s: CheckReview: %v", dec, err)
		}
	}
}

func TestReviewRefusals(t *testing.T) {
	f := newFx(t, false)
	if _, err := teamask.SignReview(f.other, f.roster, &f.ask, team.DecisionApprove, "", now); !errors.Is(err, teamask.ErrKeyNotInRoster) {
		t.Errorf("key not in the roster: %v", err)
	}
	// jose's key is in the roster but he is not a reviewer.
	if _, err := teamask.SignReview(f.jose, f.roster, &f.ask, team.DecisionApprove, "", now); err == nil {
		t.Errorf("a non reviewer signed")
	}
	if _, err := teamask.SignReview(f.beto, f.roster, &f.ask, "maybe", "", now); err == nil {
		t.Errorf("a bad decision signed")
	}
	if _, err := teamask.SignReview(f.beto, f.roster, &f.ask, team.DecisionApprove, "", now.Add(2*time.Hour)); !errors.Is(err, teamask.ErrExpired) {
		t.Errorf("expired: %v", err)
	}
	stale := f.ask
	stale.State = team.AskPendingOwner
	if _, err := teamask.SignReview(f.beto, f.roster, &stale, team.DecisionApprove, "", now); !errors.Is(err, teamask.ErrStale) {
		t.Errorf("stale: %v", err)
	}
	// approvals_require_hw: a software key is refused locally.
	f2 := newFx(t, false)
	f2.roster.Body.Policy.ApprovalsRequireHW = true
	if _, err := teamask.SignReview(f2.beto, f2.roster, &f2.ask, team.DecisionApprove, "", now); err == nil {
		t.Errorf("a software key signed under approvals_require_hw")
	}
}

func TestConfirmOverReviewAndPre(t *testing.T) {
	f := newFx(t, false)
	rv, err := teamask.SignReview(f.beto, f.roster, &f.ask, team.DecisionApprove, "adelante", now)
	if err != nil {
		t.Fatal(err)
	}
	f.ask.State, f.ask.Review, f.ask.ReviewText = team.AskPendingOwner, rv, "adelante"
	c, err := teamask.SignConfirm(f.jose, f.roster, &f.ask, team.DecisionConfirm, "hazlo en un PR aparte", now)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := team.StatementHash(rv.ReviewStatement)
	if c.Review != h || c.IsPre() || c.Owner != "jose" || c.Text != team.TextHash("hazlo en un PR aparte") {
		t.Errorf("confirm %+v", c.ConfirmStatement)
	}
	if err := team.CheckConfirm(&f.ask, *c, "hazlo en un PR aparte", rv, &f.roster.Body, now); err != nil {
		t.Errorf("CheckConfirm: %v", err)
	}
	// The whole closed ask verifies as the owner's daemon does.
	closed := f.ask
	closed.State, closed.Confirm, closed.ConfirmText = team.AskConfirmed, c, "hazlo en un PR aparte"
	if err := team.VerifyAsk(&closed, "acme", &f.roster.Body); err != nil {
		t.Errorf("VerifyAsk: %v", err)
	}
	// Reject with no text.
	if _, err := teamask.SignConfirm(f.jose, f.roster, &f.ask, team.DecisionReject, "", now); err != nil {
		t.Errorf("reject: %v", err)
	}

	// owner_first pre-approval: review "-".
	g := newFx(t, false)
	g.ask.State = team.AskPendingOwnerPre
	p, err := teamask.SignConfirm(g.jose, g.roster, &g.ask, team.DecisionConfirm, "", now)
	if err != nil {
		t.Fatal(err)
	}
	if !p.IsPre() || p.Review != team.PreReview {
		t.Errorf("pre-approval %+v", p.ConfirmStatement)
	}
	if err := team.CheckConfirm(&g.ask, *p, "", nil, &g.roster.Body, now); err != nil {
		t.Errorf("CheckConfirm pre: %v", err)
	}
}

func TestConfirmRefusals(t *testing.T) {
	f := newFx(t, false)
	rv, _ := teamask.SignReview(f.beto, f.roster, &f.ask, team.DecisionApprove, "", now)
	f.ask.State, f.ask.Review = team.AskPendingOwner, rv
	if _, err := teamask.SignConfirm(f.other, f.roster, &f.ask, team.DecisionConfirm, "", now); !errors.Is(err, teamask.ErrKeyNotInRoster) {
		t.Errorf("key not in the roster: %v", err)
	}
	if _, err := teamask.SignConfirm(f.beto, f.roster, &f.ask, team.DecisionConfirm, "", now); err == nil {
		t.Errorf("a non owner confirmed")
	}
	noReview := f.ask
	noReview.Review = nil
	if _, err := teamask.SignConfirm(f.jose, f.roster, &noReview, team.DecisionConfirm, "", now); !errors.Is(err, teamask.ErrNoReview) {
		t.Errorf("no review: %v", err)
	}
	closed := f.ask
	closed.State = team.AskConfirmed
	if _, err := teamask.SignConfirm(f.jose, f.roster, &closed, team.DecisionConfirm, "", now); !errors.Is(err, teamask.ErrStale) {
		t.Errorf("closed: %v", err)
	}
	if _, err := teamask.SignConfirm(f.jose, f.roster, &f.ask, "approve", "", now); err == nil {
		t.Errorf("a bad decision signed")
	}
}
