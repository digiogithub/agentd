package hub

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

type chanFixture struct {
	h         *testHub
	k         *ecdsa.PrivateKey
	ana, beto *relaywire.Mux
	cora      *relaywire.Mux
	betoM     *member
	coraM     *member
	anaM      *member
	prev      string
}

// rosterV2 adds beto (member) and cora (observer) and the channels.
func (f *chanFixture) body(v uint64, withBeto bool) team.RosterBody {
	members := []team.Member{{User: "ana", Display: "Ana", Role: team.RoleAdmin, Hosts: []team.Host{{Key: f.anaM.key()}},
		Devices: []team.Device{device(nil, f.k, "desk", true)}}}
	if withBeto {
		members = append(members, team.Member{User: "beto", Display: "Beto", Role: team.RoleMember,
			Hosts: []team.Host{{Key: f.betoM.key()}}, Areas: []string{"db"}})
	}
	members = append(members, team.Member{User: "cora", Role: team.RoleObserver, Hosts: []team.Host{{Key: f.coraM.key()}}})
	return team.RosterBody{Team: "acme", Version: v, Members: members, Channels: []team.Channel{
		{Name: "backend", Members: []string{"*"}},
		{Name: "ops", Members: []string{"ana"}},
		{Name: "frozen", Members: []string{"*"}, Frozen: true},
		{Name: "readonly", Post: []string{"ana"}},
	}}
}

func newChanFixture(t *testing.T) *chanFixture {
	t.Helper()
	h, ana, mux, k := bootstrapped(t, Config{HeartbeatInterval: time.Hour})
	f := &chanFixture{h: h, k: k, ana: mux, anaM: ana, betoM: newMember(t, "beto"), coraM: newMember(t, "cora")}
	f.prev = h.Genesis()
	f.propose(t, 2, true)
	f.beto = mustConnect(t, f.betoM, h)
	f.cora = mustConnect(t, f.coraM, h)
	return f
}

func (f *chanFixture) propose(t *testing.T, v uint64, withBeto bool) {
	t.Helper()
	a := propose(t, f.k, f.body(v, withBeto), f.prev)
	if err := call(f.ana, team.OpRosterPropose, a, nil); err != nil {
		t.Fatalf("propose v%d: %v", v, err)
	}
	f.prev = stHash(t, a)
}

func join(t *testing.T, mux *relaywire.Mux, session string, channels, caps []string) {
	t.Helper()
	var r team.JoinResult
	if err := call(mux, team.OpJoin, team.JoinArgs{Session: session, Channels: channels, Caps: caps}, &r); err != nil {
		t.Fatalf("join %s: %v", session, err)
	}
}

func post(mux *relaywire.Mux, gid, from, to, body, replyTo string) (team.PostResult, error) {
	var r team.PostResult
	err := call(mux, team.OpPost, team.PostArgs{GID: gid, From: from, To: to, Kind: team.MsgKind, Body: body, ReplyTo: replyTo}, &r)
	return r, err
}

func pending(t *testing.T, mux *relaywire.Mux) []team.MsgEvent {
	t.Helper()
	var r team.PendingMsgsResult
	if err := call(mux, team.OpPendingMsgs, team.PendingMsgsArgs{}, &r); err != nil {
		t.Fatal(err)
	}
	return r.Msgs
}

func ackAll(t *testing.T, mux *relaywire.Mux) {
	t.Helper()
	var seqs []uint64
	for _, m := range pending(t, mux) {
		seqs = append(seqs, m.Seq)
	}
	if err := call(mux, team.OpAck, team.AckArgs{Seqs: seqs}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestJoinRules(t *testing.T) {
	f := newChanFixture(t)
	cases := []struct {
		mux      *relaywire.Mux
		channels []string
		caps     []string
		code     string
	}{
		{f.beto, []string{"ops"}, nil, proto.CodeForbidden},               // channel members list
		{f.beto, []string{"nope"}, nil, proto.CodeNotFound},               // not in the roster
		{f.beto, []string{"backend"}, []string{"fly"}, proto.CodeInvalid}, // unknown cap
		{f.cora, []string{"backend"}, nil, proto.CodeForbidden},           // observer: default caps include post
		{f.cora, []string{"backend"}, []string{team.CapDirect}, proto.CodeForbidden},
	}
	for i, c := range cases {
		err := call(c.mux, team.OpJoin, team.JoinArgs{Session: "s1", Channels: c.channels, Caps: c.caps}, nil)
		if proto.CodeOf(err) != c.code {
			t.Fatalf("case %d: want %s, got %v", i, c.code, err)
		}
	}
	var r team.JoinResult
	if err := call(f.cora, team.OpJoin, team.JoinArgs{Session: "watch", Channels: []string{"backend"}, Caps: []string{team.CapBoard}}, &r); err != nil {
		t.Fatal(err)
	}
	if strings.Join(r.Caps, ",") != "board,read" || strings.Join(r.Channels, ",") != "backend" {
		t.Fatalf("observer join %+v", r)
	}
	// leave of a channel keeps the rest, a full leave empties it.
	join(t, f.beto, "claude@db", []string{"backend", "readonly"}, nil)
	if err := call(f.beto, team.OpLeave, team.LeaveArgs{Session: "claude@db", Channels: []string{"readonly"}}, &r); err != nil || strings.Join(r.Channels, ",") != "backend" {
		t.Fatalf("partial leave %+v %v", r, err)
	}
	if err := call(f.beto, team.OpLeave, team.LeaveArgs{Session: "claude@db"}, &r); err != nil || len(r.Channels) != 0 {
		t.Fatalf("leave %+v %v", r, err)
	}
	wantCode(t, func() error { _, err := post(f.beto, "g1", "claude@db", "#backend", "x", ""); return err }(), proto.CodeForbidden)
}

func TestPostFanOutNamespaceCapsDedupe(t *testing.T) {
	f := newChanFixture(t)
	join(t, f.ana, "claude@api", []string{"backend"}, []string{team.CapPost, team.CapDirect})
	join(t, f.beto, "claude@db", []string{"backend"}, []string{team.CapPost})
	join(t, f.beto, "claude@web", []string{"backend"}, []string{team.CapRead})
	sub := subscribe(t, f.beto, team.SubscribeArgs{})

	r, err := post(f.ana, "kA-1", "claude@api", "#backend", "hello backend", "")
	if err != nil || r.GID != "kA-1" || r.Seq == 0 {
		t.Fatalf("post %+v %v", r, err)
	}
	got := map[string]team.MsgEvent{}
	for range 2 {
		ev := sub.next(t)
		if ev.Kind != team.EventMsg {
			t.Fatalf("event %s", ev.Kind)
		}
		var m team.MsgEvent
		_ = json.Unmarshal(ev.Data, &m)
		got[m.Session] = m
	}
	db := got["claude@db"]
	if db.From != "team:acme/ana/claude@api" || db.Channel != "backend" || db.To != "#backend" || db.Body != "hello backend" ||
		!strings.HasPrefix(db.GID, "h"+f.h.Epoch()+"-") || db.Seq == 0 {
		t.Fatalf("copy %+v", db)
	}
	if _, ok := got["claude@web"]; !ok {
		t.Fatalf("read-only member got nothing: %+v", got)
	}
	// Same gid: same answer, no second fan-out.
	r2, err := post(f.ana, "kA-1", "claude@api", "#backend", "hello backend", "")
	if err != nil || r2 != r {
		t.Fatalf("dedupe %+v %v (first %+v)", r2, err, r)
	}
	if n := len(pending(t, f.beto)); n != 2 {
		t.Fatalf("pending %d after a duplicate post", n)
	}
	// Namespace: only sessions this user joined.
	_, err = post(f.ana, "kA-2", "claude@db", "#backend", "x", "")
	wantCode(t, err, proto.CodeForbidden)
	_, err = post(f.ana, "kA-3", "ghost", "#backend", "x", "")
	wantCode(t, err, proto.CodeForbidden)
	// Caps: a read-only session cannot post; no direct without cap direct ...
	_, err = post(f.beto, "kB-1", "claude@web", "#backend", "x", "")
	wantCode(t, err, proto.CodeForbidden)
	_, err = post(f.beto, "kB-2", "claude@db", "ana/claude@api", "x", "")
	wantCode(t, err, proto.CodeForbidden)
	// ... but a reply to a copy it received goes back to the poster with the
	// poster's own gid as reply_to.
	asub := subscribe(t, f.ana, team.SubscribeArgs{})
	if _, err := post(f.beto, "kB-3", "claude@db", "ana/claude@api", "got it", db.GID); err != nil {
		t.Fatalf("reply: %v", err)
	}
	ev := asub.next(t)
	var rep team.MsgEvent
	_ = json.Unmarshal(ev.Data, &rep)
	if rep.ReplyTo != "kA-1" || rep.Session != "claude@api" || rep.From != "team:acme/beto/claude@db" || rep.Channel != "" {
		t.Fatalf("reply copy %+v", rep)
	}
	// A reply_to of someone else's copy is not mapped (and needs direct).
	_, err = post(f.beto, "kB-4", "claude@web", "ana/claude@api", "x", db.GID)
	wantCode(t, err, proto.CodeForbidden)
	// @user: a person, Session empty.
	if _, err := post(f.ana, "kA-4", "claude@api", "@beto", "for the human", ""); err != nil {
		t.Fatal(err)
	}
	var person *team.MsgEvent
	for _, m := range pending(t, f.beto) {
		if m.To == "@beto" {
			person = &m
		}
	}
	if person == nil || person.Session != "" {
		t.Fatalf("person copy %+v", person)
	}
	// ack: only the caller's own copies.
	seqs := []uint64{}
	for _, m := range pending(t, f.beto) {
		seqs = append(seqs, m.Seq)
	}
	var ar team.AckResult
	if err := call(f.ana, team.OpAck, team.AckArgs{Seqs: seqs}, &ar); err != nil || ar.Acked != 0 {
		t.Fatalf("foreign ack %+v %v", ar, err)
	}
	if err := call(f.beto, team.OpAck, team.AckArgs{Seqs: seqs}, &ar); err != nil || ar.Acked != len(seqs) {
		t.Fatalf("ack %+v %v", ar, err)
	}
	if n := len(pending(t, f.beto)); n != 0 {
		t.Fatalf("pending %d after ack", n)
	}
}

func TestPostChannelACLAndLimits(t *testing.T) {
	f := newChanFixture(t)
	join(t, f.ana, "a", []string{"backend", "frozen", "readonly"}, []string{team.CapPost})
	join(t, f.beto, "b", []string{"backend", "readonly"}, []string{team.CapPost, team.CapDirect})
	_, err := post(f.ana, "g1", "a", "#frozen", "x", "")
	wantCode(t, err, proto.CodeForbidden)
	_, err = post(f.beto, "g2", "b", "#readonly", "x", "")
	wantCode(t, err, proto.CodeForbidden)
	if _, err := post(f.ana, "g3", "a", "#readonly", "x", ""); err != nil {
		t.Fatalf("listed poster: %v", err)
	}
	_, err = post(f.ana, "g4", "a", "#ops", "x", "") // not joined
	wantCode(t, err, proto.CodeForbidden)
	_, err = post(f.ana, "g5", "a", "#backend", strings.Repeat("x", team.MaxMsgBytes+1), "")
	wantCode(t, err, proto.CodeInvalid)
	_, err = post(f.ana, "g6", "a", "area:db", "x", "")
	wantCode(t, err, proto.CodeInvalid)
	_, err = post(f.ana, "", "a", "#backend", "x", "")
	wantCode(t, err, proto.CodeInvalid)
	// Rate limit: 30 posts per minute per session.
	for i := range team.PostsPerMinuteSession - 1 { // g3 already counted
		if _, err := post(f.beto, fmt.Sprintf("r%d", i), "b", "@ana", "x", ""); err != nil {
			t.Fatalf("post %d: %v", i, err)
		}
	}
	if _, err := post(f.beto, "r-last", "b", "@ana", "x", ""); err != nil {
		t.Fatalf("30th post: %v", err)
	}
	_, err = post(f.beto, "r-over", "b", "@ana", "x", "")
	wantCode(t, err, proto.CodeBusy)
}

func TestLoopGuard(t *testing.T) {
	f := newChanFixture(t)
	join(t, f.ana, "loop@a", []string{"backend"}, []string{team.CapDirect})
	join(t, f.beto, "loop@b", []string{"backend"}, []string{team.CapDirect})
	asub := subscribe(t, f.ana, team.SubscribeArgs{})
	bsub := subscribe(t, f.beto, team.SubscribeArgs{})
	for i := range team.LoopGuardMessages {
		if _, err := post(f.ana, fmt.Sprintf("l%d", i), "loop@a", "beto/loop@b", "ping", ""); err != nil {
			t.Fatalf("post %d: %v", i, err)
		}
	}
	_, err := post(f.ana, "l-over", "loop@a", "beto/loop@b", "ping", "")
	wantCode(t, err, proto.CodeBusy)
	if !strings.Contains(err.Error(), "loop guard") {
		t.Fatalf("reason missing: %v", err)
	}
	_, err = post(f.beto, "back", "loop@b", "ana/loop@a", "pong", "")
	wantCode(t, err, proto.CodeBusy)
	waitLoop := func(s *subscription) {
		t.Helper()
		for {
			ev := s.next(t)
			if ev.Kind == team.EventLoopPaused {
				var lp team.LoopPausedEvent
				_ = json.Unmarshal(ev.Data, &lp)
				if lp.A != "team:acme/ana/loop@a" || lp.B != "team:acme/beto/loop@b" || lp.Until == "" {
					t.Fatalf("loop event %+v", lp)
				}
				return
			}
		}
	}
	waitLoop(asub)
	waitLoop(bsub)
}

func TestRemovalDropsJoinsAndQueue(t *testing.T) {
	f := newChanFixture(t)
	join(t, f.ana, "a", []string{"backend"}, nil)
	join(t, f.beto, "b", []string{"backend"}, nil)
	if _, err := post(f.ana, "g1", "a", "#backend", "x", ""); err != nil {
		t.Fatal(err)
	}
	f.propose(t, 3, false) // beto removed
	waitFor(t, "beto's joins dropped", func() bool {
		f.h.ch.mu.Lock()
		defer f.h.ch.mu.Unlock()
		return f.h.ch.joins["beto"] == nil
	})
	r, err := post(f.ana, "g2", "a", "#backend", "x", "")
	if err != nil || r.Seq != 0 {
		t.Fatalf("post after removal %+v %v", r, err)
	}
	cs, _, err := f.h.store.PendingMsgs(context.Background(), "beto", f.betoM.key(), 0, 10)
	if err != nil || len(cs) != 0 {
		t.Fatalf("beto queue %d %v", len(cs), err)
	}
	// Joins survive a hub restart.
	if err := f.h.Close(); err != nil {
		t.Fatal(err)
	}
	f.h.open(t, Config{HeartbeatInterval: time.Hour})
	f.h.ch.mu.Lock()
	defer f.h.ch.mu.Unlock()
	if j := f.h.ch.joins["ana"]["a"]; j == nil || strings.Join(j.channels, ",") != "backend" {
		t.Fatalf("joins after restart %+v", f.h.ch.joins)
	}
}

// TestReplyToPersonCopy: an @user copy (session "") is answered by any joined
// session of that user, and the reply reaches the poster with its own gid
// (AGED-US-0080).
func TestReplyToPersonCopy(t *testing.T) {
	f := newChanFixture(t)
	join(t, f.ana, "claude@api", []string{"backend"}, []string{team.CapPost, team.CapDirect})
	join(t, f.beto, "claude@db", []string{"backend"}, []string{team.CapPost})
	join(t, f.beto, "claude@web", []string{"backend"}, []string{team.CapRead, team.CapPost})
	if _, err := post(f.ana, "kA-9", "claude@api", "@beto", "please look", ""); err != nil {
		t.Fatal(err)
	}
	var person *team.MsgEvent
	for _, m := range pending(t, f.beto) {
		if m.To == "@beto" {
			person = &m
		}
	}
	if person == nil || person.Session != "" {
		t.Fatalf("person copy %+v", person)
	}
	asub := subscribe(t, f.ana, team.SubscribeArgs{})
	if _, err := post(f.beto, "kB-9", "claude@web", "ana/claude@api", "done", person.GID); err != nil {
		t.Fatalf("reply to a person copy: %v", err)
	}
	var rep team.MsgEvent
	_ = json.Unmarshal(asub.next(t).Data, &rep)
	if rep.ReplyTo != "kA-9" || rep.From != "team:acme/beto/claude@web" {
		t.Fatalf("reply copy %+v", rep)
	}
}
