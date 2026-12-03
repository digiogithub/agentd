package hub

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

// testClock is a settable hub clock.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *testClock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

type askFixture struct {
	h               *testHub
	clock           *testClock
	anaK, betoK     *ecdsa.PrivateKey
	doraK           *ecdsa.PrivateKey
	ana, beto, dora *relaywire.Mux
	anaM, betoM     *member
	doraM, coraM    *member
	prev            string
	version         uint64
	policy          team.Policy
	anaSub, betoSub *subscription
	doraSub         *subscription
}

// body: ana (admin, area db too: never her own agent's reviewer), beto
// (member, db, hw device), dora (member, db, software device), cora
// (observer, db).
func (f *askFixture) body() team.RosterBody {
	dd := device(nil, f.doraK, "phone", false)
	dd.HW, dd.Level = false, team.LevelSoftware
	return team.RosterBody{Team: "acme", Version: f.version, Policy: f.policy, Members: []team.Member{
		{User: "ana", Role: team.RoleAdmin, Hosts: []team.Host{{Key: f.anaM.key()}}, Areas: []string{"db", "api"},
			Devices: []team.Device{device(nil, f.anaK, "desk", true)}},
		{User: "beto", Role: team.RoleMember, Hosts: []team.Host{{Key: f.betoM.key()}}, Areas: []string{"db"},
			Devices: []team.Device{device(nil, f.betoK, "pixel", false)}},
		{User: "dora", Role: team.RoleMember, Hosts: []team.Host{{Key: f.doraM.key()}}, Areas: []string{"db*"},
			Devices: []team.Device{dd}},
		{User: "cora", Role: team.RoleObserver, Hosts: []team.Host{{Key: f.coraM.key()}}, Areas: []string{"db"}},
	}, Channels: []team.Channel{{Name: "backend", Members: []string{"*"}}}}
}

func (f *askFixture) propose(t *testing.T) {
	t.Helper()
	f.version++
	a := propose(t, f.anaK, f.body(), f.prev)
	if err := call(f.ana, team.OpRosterPropose, a, nil); err != nil {
		t.Fatalf("propose v%d: %v", f.version, err)
	}
	f.prev = stHash(t, a)
}

func newAskFixture(t *testing.T, policy team.Policy) *askFixture {
	t.Helper()
	clock := &testClock{t: time.Now().UTC().Truncate(time.Second)}
	h, ana, mux, k := bootstrapped(t, Config{HeartbeatInterval: time.Hour, Now: clock.now})
	f := &askFixture{h: h, clock: clock, anaK: k, betoK: deviceKey(t, "beto"), doraK: deviceKey(t, "dora"),
		ana: mux, anaM: ana, betoM: newMember(t, "beto"), doraM: newMember(t, "dora"), coraM: newMember(t, "cora"),
		prev: h.Genesis(), version: 1, policy: policy}
	f.propose(t)
	f.beto = mustConnect(t, f.betoM, h)
	f.dora = mustConnect(t, f.doraM, h)
	f.anaSub = subscribe(t, f.ana, team.SubscribeArgs{})
	f.betoSub = subscribe(t, f.beto, team.SubscribeArgs{})
	f.doraSub = subscribe(t, f.dora, team.SubscribeArgs{})
	join(t, f.ana, "claude@api", []string{"backend"}, []string{team.CapPost, team.CapAsk})
	return f
}

func (f *askFixture) ask(t *testing.T, gid, from, to string) team.AskResult {
	t.Helper()
	var r team.AskResult
	if err := call(f.ana, team.OpAsk, team.AskArgs{GID: gid, From: from, To: to, Question: "May I drop column x?",
		Options: []string{"yes", "no"}, Task: "t3"}, &r); err != nil {
		t.Fatalf("ask: %v", err)
	}
	return r
}

func askOf(t *testing.T, mux *relaywire.Mux, role, id string) team.AskInfo {
	t.Helper()
	var r team.AsksResult
	if err := call(mux, team.OpAsks, team.AsksArgs{Role: role, Ask: id}, &r); err != nil || len(r.Asks) != 1 {
		t.Fatalf("asks %s %s: %+v %v", role, id, r, err)
	}
	return r.Asks[0]
}

func signedReview(t *testing.T, k *ecdsa.PrivateKey, a team.AskInfo, reviewer, decision, text string) team.SignedReview {
	t.Helper()
	st := team.ReviewStatement{Team: a.Team, Ask: a.Ask, QHash: a.QHash, Reviewer: reviewer, Decision: decision,
		Text: team.TextHash(text), At: team.FormatTime(time.Now()), Expires: a.Expires}
	sig, err := team.SignStatement(k, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.SignedReview{ReviewStatement: st, Signature: sig}
}

func signedConfirm(t *testing.T, k *ecdsa.PrivateKey, a team.AskInfo, review *team.SignedReview, decision, text string) team.SignedConfirm {
	t.Helper()
	rh := team.PreReview
	if review != nil {
		var err error
		if rh, err = team.StatementHash(review.ReviewStatement); err != nil {
			t.Fatal(err)
		}
	}
	st := team.ConfirmStatement{Team: a.Team, Ask: a.Ask, QHash: a.QHash, Owner: a.Owner, Review: rh, Decision: decision,
		Text: team.TextHash(text), At: team.FormatTime(time.Now())}
	sig, err := team.SignStatement(k, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.SignedConfirm{ConfirmStatement: st, Signature: sig}
}

func wantAskEvent(t *testing.T, s *subscription, kind, ask, state string) {
	t.Helper()
	ev := s.next(t)
	var d team.AskEvent
	_ = json.Unmarshal(ev.Data, &d)
	if ev.Kind != kind || d.Ask != ask || d.State != state || d.Owner != "ana" || d.From != "ana/claude@api" {
		t.Fatalf("want %s %s %s, got %s %s", kind, ask, state, ev.Kind, ev.Data)
	}
}

func TestAskDoubleValidation(t *testing.T) {
	f := newAskFixture(t, team.Policy{})
	r := f.ask(t, "g-1", "claude@api", "area:db")
	if strings.Join(r.Reviewers, ",") != "beto,dora" || r.State != team.AskPendingReviewer || r.Expires == "" || len(r.QHash) != 64 {
		t.Fatalf("ask result %+v (ana and the observer are never reviewers)", r)
	}
	if again := f.ask(t, "g-1", "claude@api", "area:db"); again.Ask != r.Ask {
		t.Fatalf("gid dedupe: %s vs %s", again.Ask, r.Ask)
	}
	wantAskEvent(t, f.betoSub, team.EventAskCreated, r.Ask, team.AskPendingReviewer)
	wantAskEvent(t, f.doraSub, team.EventAskCreated, r.Ask, team.AskPendingReviewer)
	a := askOf(t, f.beto, team.AskRoleReviewer, r.Ask)
	if a.Question != "May I drop column x?" || a.From != "ana/claude@api" || a.To != "area:db" || a.Owner != "ana" {
		t.Fatalf("reviewer view %+v", a)
	}
	exp, _ := time.Parse(team.TimeLayout, a.Expires)
	if got := exp.Sub(f.clock.now()); got != team.DefaultAskTTL {
		t.Fatalf("ttl %s", got)
	}
	// The owner cannot confirm before a review.
	wantCode(t, call(f.ana, team.OpAskConfirm, team.AskConfirmArgs{Ask: r.Ask,
		Confirm: signedConfirm(t, f.anaK, a, nil, team.DecisionConfirm, "")}, nil), proto.CodeConflict)

	text := "Yes, but keep a backup first."
	rv := signedReview(t, f.betoK, a, "beto", team.DecisionApprove, text)
	var st team.AskStateResult
	if err := call(f.beto, team.OpAskAnswer, team.AskAnswerArgs{Ask: r.Ask, Review: rv, Text: text}, &st); err != nil || st.State != team.AskPendingOwner {
		t.Fatalf("answer %+v %v", st, err)
	}
	wantAskEvent(t, f.anaSub, team.EventAskAnswered, r.Ask, team.AskPendingOwner)
	// A second review is refused (the ask moved on).
	wantCode(t, call(f.dora, team.OpAskAnswer, team.AskAnswerArgs{Ask: r.Ask,
		Review: signedReview(t, f.doraK, a, "dora", team.DecisionReject, "no"), Text: "no"}, nil), proto.CodeConflict)

	owner := askOf(t, f.ana, team.AskRoleOwner, r.Ask)
	if owner.Review == nil || owner.ReviewText != text {
		t.Fatalf("owner view %+v", owner)
	}
	// Forged confirmation: signed by beto's key.
	wantCode(t, call(f.ana, team.OpAskConfirm, team.AskConfirmArgs{Ask: r.Ask,
		Confirm: signedConfirm(t, f.betoK, owner, owner.Review, team.DecisionConfirm, "")}, nil), proto.CodeForbidden)
	// Confirmation over another review.
	other := signedReview(t, f.betoK, a, "beto", team.DecisionReject, "other")
	wantCode(t, call(f.ana, team.OpAskConfirm, team.AskConfirmArgs{Ask: r.Ask,
		Confirm: signedConfirm(t, f.anaK, owner, &other, team.DecisionConfirm, "")}, nil), proto.CodeForbidden)
	// A pre-approval is no final confirmation.
	wantCode(t, call(f.ana, team.OpAskConfirm, team.AskConfirmArgs{Ask: r.Ask,
		Confirm: signedConfirm(t, f.anaK, owner, nil, team.DecisionConfirm, "")}, nil), proto.CodeForbidden)
	// Only the owner confirms.
	wantCode(t, call(f.beto, team.OpAskConfirm, team.AskConfirmArgs{Ask: r.Ask,
		Confirm: signedConfirm(t, f.anaK, owner, owner.Review, team.DecisionConfirm, "")}, nil), proto.CodeForbidden)

	note := "Go ahead, ping #ops after."
	if err := call(f.ana, team.OpAskConfirm, team.AskConfirmArgs{Ask: r.Ask,
		Confirm: signedConfirm(t, f.anaK, owner, owner.Review, team.DecisionConfirm, note), Text: note}, &st); err != nil || st.State != team.AskConfirmed {
		t.Fatalf("confirm %+v %v", st, err)
	}
	wantAskEvent(t, f.anaSub, team.EventAskConfirmed, r.Ask, team.AskConfirmed)
	wantAskEvent(t, f.betoSub, team.EventAskConfirmed, r.Ask, team.AskConfirmed)
	wantAskEvent(t, f.doraSub, team.EventAskConfirmed, r.Ask, team.AskConfirmed)
	final := askOf(t, f.ana, team.AskRoleOwner, r.Ask)
	if err := team.VerifyAsk(&final, "acme", f.h.head()); err != nil {
		t.Fatalf("owner verification: %v", err)
	}
	if final.ConfirmText != note {
		t.Fatalf("confirm text %q", final.ConfirmText)
	}
	if rv := askOf(t, f.beto, team.AskRoleReviewer, r.Ask); rv.ConfirmText != "" || rv.Confirm == nil {
		t.Fatalf("reviewers see the confirmation, not the owner's instruction: %+v", rv)
	}
	// Tampering with any stored part breaks the owner's verification.
	tamper := final
	tamper.ReviewText = "Yes, drop everything."
	if err := team.VerifyAsk(&tamper, "acme", f.h.head()); err == nil {
		t.Fatal("tampered review text verified")
	}
	tamper = final
	tamper.Question = "May I drop the database?"
	if err := team.VerifyAsk(&tamper, "acme", f.h.head()); err == nil {
		t.Fatal("tampered question verified")
	}
}

func TestAskReviewRefusals(t *testing.T) {
	f := newAskFixture(t, team.Policy{})
	r1 := f.ask(t, "g-1", "claude@api", "area:db")
	r2 := f.ask(t, "g-2", "claude@api", "@beto")
	if strings.Join(r2.Reviewers, ",") != "beto" {
		t.Fatalf("@beto reviewers %v", r2.Reviewers)
	}
	a1 := askOf(t, f.beto, team.AskRoleReviewer, r1.Ask)
	a2 := askOf(t, f.beto, team.AskRoleReviewer, r2.Ask)
	answer := func(mux *relaywire.Mux, ask string, rv team.SignedReview, text string) error {
		return call(mux, team.OpAskAnswer, team.AskAnswerArgs{Ask: ask, Review: rv, Text: text}, nil)
	}
	// Wrong signer: beto's review signed with dora's key.
	wantCode(t, answer(f.beto, r1.Ask, signedReview(t, f.doraK, a1, "beto", team.DecisionApprove, "ok"), "ok"), proto.CodeForbidden)
	// A review signed for another reviewer.
	wantCode(t, answer(f.beto, r1.Ask, signedReview(t, f.doraK, a1, "dora", team.DecisionApprove, "ok"), "ok"), proto.CodeForbidden)
	// Replay of a valid review of ask 1 into ask 2.
	good := signedReview(t, f.betoK, a1, "beto", team.DecisionApprove, "ok")
	wantCode(t, answer(f.beto, r2.Ask, good, "ok"), proto.CodeForbidden)
	// Expires not the ask's.
	bad := a1
	bad.Expires = team.FormatTime(f.clock.now().Add(48 * time.Hour))
	wantCode(t, answer(f.beto, r1.Ask, signedReview(t, f.betoK, bad, "beto", team.DecisionApprove, "ok"), "ok"), proto.CodeForbidden)
	// Text hash mismatch.
	wantCode(t, answer(f.beto, r1.Ask, good, "not ok"), proto.CodeForbidden)
	// dora is no reviewer of the @beto ask.
	wantCode(t, answer(f.dora, r2.Ask, signedReview(t, f.doraK, a2, "dora", team.DecisionApprove, "ok"), "ok"), proto.CodeForbidden)
	// Unknown ask.
	wantCode(t, answer(f.beto, "a-nope", good, "ok"), proto.CodeNotFound)
	// The genuine one passes.
	if err := answer(f.beto, r1.Ask, good, "ok"); err != nil {
		t.Fatal(err)
	}
}

func TestAskTargetsAndSeparationOfDuties(t *testing.T) {
	f := newAskFixture(t, team.Policy{})
	try := func(from, to string) error {
		return call(f.ana, team.OpAsk, team.AskArgs{GID: fmt.Sprintf("g-%s-%s", from, to), From: from, To: to, Question: "q?"}, nil)
	}
	wantCode(t, try("claude@api", "@ana"), proto.CodeInvalid)     // own agent's owner
	wantCode(t, try("claude@api", "area:api"), proto.CodeInvalid) // only ana covers api
	wantCode(t, try("claude@api", "@cora"), proto.CodeInvalid)    // observer, no device
	wantCode(t, try("claude@api", "@nobody"), proto.CodeNotFound)
	wantCode(t, try("claude@api", "#backend"), proto.CodeInvalid)
	wantCode(t, try("ghost", "@beto"), proto.CodeForbidden) // not joined
	join(t, f.ana, "codex@api", []string{"backend"}, []string{team.CapPost})
	wantCode(t, try("codex@api", "@beto"), proto.CodeForbidden) // no cap ask
	wantCode(t, call(f.ana, team.OpAsk, team.AskArgs{GID: "g-opts", From: "claude@api", To: "@beto", Question: "q",
		Options: []string{"a\nb"}}, nil), proto.CodeInvalid)
	// dora covers "db*": area db.shard matches only her.
	var r team.AskResult
	if err := call(f.ana, team.OpAsk, team.AskArgs{GID: "g-shard", From: "claude@api", To: "area:db.shard", Question: "q"}, &r); err != nil ||
		strings.Join(r.Reviewers, ",") != "dora" {
		t.Fatalf("area db.shard %+v %v", r, err)
	}
}

func TestAskRateLimits(t *testing.T) {
	f := newAskFixture(t, team.Policy{})
	join(t, f.ana, "codex@api", []string{"backend"}, []string{team.CapAsk})
	for i := range team.AsksPerAgentHour {
		f.ask(t, fmt.Sprintf("a-%d", i), "claude@api", "@beto")
	}
	wantCode(t, call(f.ana, team.OpAsk, team.AskArgs{GID: "a-x", From: "claude@api", To: "@beto", Question: "q"}, nil), proto.CodeBusy)
	f.clock.add(time.Hour)
	for i := team.AsksPerAgentHour; i < team.AsksPerReviewerDay; i++ {
		f.ask(t, fmt.Sprintf("b-%d", i), "codex@api", "@beto")
	}
	// beto had 20 asks from ana today: busy, but area:db still reaches dora.
	wantCode(t, call(f.ana, team.OpAsk, team.AskArgs{GID: "b-x", From: "claude@api", To: "@beto", Question: "q"}, nil), proto.CodeBusy)
	if r := f.ask(t, "c-1", "claude@api", "area:db"); strings.Join(r.Reviewers, ",") != "dora" {
		t.Fatalf("over-limit reviewer kept: %v", r.Reviewers)
	}
}

func TestAskOwnerFirst(t *testing.T) {
	f := newAskFixture(t, team.Policy{AskOutbound: team.AskOutboundOwnerFirst, AskTTL: "2h"})
	r := f.ask(t, "g-1", "claude@api", "@beto")
	if r.State != team.AskPendingOwnerPre {
		t.Fatalf("state %s", r.State)
	}
	wantAskEvent(t, f.anaSub, team.EventAskCreated, r.Ask, team.AskPendingOwnerPre)
	var none team.AsksResult
	if err := call(f.beto, team.OpAsks, team.AsksArgs{Role: team.AskRoleReviewer}, &none); err != nil || len(none.Asks) != 0 {
		t.Fatalf("reviewer sees an ask before the owner: %+v %v", none, err)
	}
	a := askOf(t, f.ana, team.AskRoleOwner, r.Ask)
	if exp, _ := time.Parse(team.TimeLayout, a.Expires); exp.Sub(f.clock.now()) != 2*time.Hour {
		t.Fatalf("ask_ttl not applied: %s", a.Expires)
	}
	wantCode(t, call(f.beto, team.OpAskAnswer, team.AskAnswerArgs{Ask: r.Ask,
		Review: signedReview(t, f.betoK, a, "beto", team.DecisionApprove, "ok"), Text: "ok"}, nil), proto.CodeForbidden)
	// A final confirmation (over a review) is no pre-approval.
	fake := signedReview(t, f.betoK, a, "beto", team.DecisionApprove, "ok")
	wantCode(t, call(f.ana, team.OpAskConfirm, team.AskConfirmArgs{Ask: r.Ask,
		Confirm: signedConfirm(t, f.anaK, a, &fake, team.DecisionConfirm, "")}, nil), proto.CodeForbidden)
	var st team.AskStateResult
	if err := call(f.ana, team.OpAskConfirm, team.AskConfirmArgs{Ask: r.Ask,
		Confirm: signedConfirm(t, f.anaK, a, nil, team.DecisionConfirm, "fine"), Text: "fine"}, &st); err != nil || st.State != team.AskPendingReviewer {
		t.Fatalf("pre-approval %+v %v", st, err)
	}
	wantAskEvent(t, f.betoSub, team.EventAskCreated, r.Ask, team.AskPendingReviewer)
	rv := signedReview(t, f.betoK, a, "beto", team.DecisionChanges, "rename it instead")
	if err := call(f.beto, team.OpAskAnswer, team.AskAnswerArgs{Ask: r.Ask, Review: rv, Text: "rename it instead"}, nil); err != nil {
		t.Fatal(err)
	}
	owner := askOf(t, f.ana, team.AskRoleOwner, r.Ask)
	if err := call(f.ana, team.OpAskConfirm, team.AskConfirmArgs{Ask: r.Ask,
		Confirm: signedConfirm(t, f.anaK, owner, owner.Review, team.DecisionReject, "")}, &st); err != nil || st.State != team.AskRejected {
		t.Fatalf("reject %+v %v", st, err)
	}
	final := askOf(t, f.ana, team.AskRoleOwner, r.Ask)
	if final.Pre == nil || final.PreText != "fine" {
		t.Fatalf("pre-approval not kept: %+v", final)
	}
	if err := team.VerifyAsk(&final, "acme", f.h.head()); err != nil {
		t.Fatal(err)
	}
	// A pre-rejection closes the ask without reviewers ever seeing it.
	r2 := f.ask(t, "g-2", "claude@api", "@beto")
	a2 := askOf(t, f.ana, team.AskRoleOwner, r2.Ask)
	if err := call(f.ana, team.OpAskConfirm, team.AskConfirmArgs{Ask: r2.Ask,
		Confirm: signedConfirm(t, f.anaK, a2, nil, team.DecisionReject, "")}, &st); err != nil || st.State != team.AskRejected {
		t.Fatalf("pre-reject %+v %v", st, err)
	}
	if err := call(f.beto, team.OpAsks, team.AsksArgs{Role: team.AskRoleReviewer, Ask: r2.Ask}, &none); err != nil || len(none.Asks) != 0 {
		t.Fatalf("reviewer sees a pre-rejected ask: %+v", none)
	}
	pr := askOf(t, f.ana, team.AskRoleOwner, r2.Ask)
	if err := team.VerifyAsk(&pr, "acme", f.h.head()); err != nil {
		t.Fatal(err)
	}
}

func TestAskApprovalsRequireHW(t *testing.T) {
	f := newAskFixture(t, team.Policy{ApprovalsRequireHW: true})
	r := f.ask(t, "g-1", "claude@api", "area:db")
	a := askOf(t, f.dora, team.AskRoleReviewer, r.Ask)
	wantCode(t, call(f.dora, team.OpAskAnswer, team.AskAnswerArgs{Ask: r.Ask,
		Review: signedReview(t, f.doraK, a, "dora", team.DecisionApprove, "ok"), Text: "ok"}, nil), proto.CodeForbidden)
	// beto's device (hw: true in device()) passes.
	if err := call(f.beto, team.OpAskAnswer, team.AskAnswerArgs{Ask: r.Ask,
		Review: signedReview(t, f.betoK, a, "beto", team.DecisionApprove, "ok"), Text: "ok"}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestAskExpiryCancelAndLeave(t *testing.T) {
	f := newAskFixture(t, team.Policy{})
	r := f.ask(t, "g-1", "claude@api", "@beto")
	wantAskEvent(t, f.betoSub, team.EventAskCreated, r.Ask, team.AskPendingReviewer)
	a := askOf(t, f.beto, team.AskRoleReviewer, r.Ask)
	f.clock.add(team.DefaultAskTTL)
	if err := f.h.ExpireAsks(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantAskEvent(t, f.anaSub, team.EventAskExpired, r.Ask, team.AskExpired)
	wantAskEvent(t, f.betoSub, team.EventAskExpired, r.Ask, team.AskExpired)
	wantCode(t, call(f.beto, team.OpAskAnswer, team.AskAnswerArgs{Ask: r.Ask,
		Review: signedReview(t, f.betoK, a, "beto", team.DecisionApprove, "ok"), Text: "ok"}, nil), proto.CodeConflict)
	if got := askOf(t, f.ana, team.AskRoleOwner, r.Ask); got.State != team.AskExpired {
		t.Fatalf("state %s", got.State)
	}

	r2 := f.ask(t, "g-2", "claude@api", "@beto")
	wantAskEvent(t, f.betoSub, team.EventAskCreated, r2.Ask, team.AskPendingReviewer)
	wantCode(t, call(f.beto, team.OpAskCancel, team.AskCancelArgs{Ask: r2.Ask}, nil), proto.CodeForbidden)
	var st team.AskStateResult
	if err := call(f.ana, team.OpAskCancel, team.AskCancelArgs{Ask: r2.Ask}, &st); err != nil || st.State != team.AskCancelled {
		t.Fatalf("cancel %+v %v", st, err)
	}
	wantAskEvent(t, f.anaSub, team.EventAskCancelled, r2.Ask, team.AskCancelled)
	wantAskEvent(t, f.betoSub, team.EventAskCancelled, r2.Ask, team.AskCancelled)

	r3 := f.ask(t, "g-3", "claude@api", "@beto")
	wantAskEvent(t, f.betoSub, team.EventAskCreated, r3.Ask, team.AskPendingReviewer)
	if err := call(f.ana, team.OpLeave, team.LeaveArgs{Session: "claude@api"}, nil); err != nil {
		t.Fatal(err)
	}
	wantAskEvent(t, f.betoSub, team.EventAskCancelled, r3.Ask, team.AskCancelled)
	if got := askOf(t, f.ana, team.AskRoleAgent, r3.Ask); got.State != team.AskCancelled {
		t.Fatalf("state after leave %s", got.State)
	}
	var byAgent team.AsksResult
	if err := call(f.ana, team.OpAsks, team.AsksArgs{Role: team.AskRoleAgent, Session: "claude@api"}, &byAgent); err != nil || len(byAgent.Asks) != 3 {
		t.Fatalf("agent asks %d %v", len(byAgent.Asks), err)
	}
}
