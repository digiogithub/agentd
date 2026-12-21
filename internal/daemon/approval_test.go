package daemon_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
)

// An envelope with odd spacing and escapes: it must come back byte for byte.
const testEnvelope = "{ \"v\":2,\n \"request\":\"eyJ2Ijoy\\u0041fQ\",  \"broker\":\"kabc\",\"sig\":\"MEUC\" }"

func inMinutes(m int) string {
	return time.Now().Add(time.Duration(m) * time.Minute).UTC().Format(time.RFC3339)
}

func approvalEvent(t *testing.T, sub *client.Subscription) (proto.Event, proto.ApprovalChangedData) {
	t.Helper()
	ev := nextKind(t, sub, proto.EvApprovalChanged)
	var d proto.ApprovalChangedData
	if err := json.Unmarshal(ev.Data, &d); err != nil {
		t.Fatal(err)
	}
	return ev, d
}

// A session submits, the human lists the envelope byte for byte and answers,
// the requester gets the response unchanged; sessions never list or answer.
func TestApprovalLifecycle(t *testing.T) {
	e := startDaemon(t)
	c := e.dial(t)
	mustRun(t, c, "ag", "cat")
	mustRun(t, c, "other", "cat")
	sub := subscribe(t, e.sock, proto.SubscribeArgs{Kinds: []string{"approval"}})
	expectHello(t, sub, e)
	as := dialAs(t, e, "ag")

	for _, bad := range []proto.ApprovalSubmitArgs{
		{ID: "bad id", Envelope: "{}", ExpiresAt: inMinutes(5)},
		{ID: "x1", Envelope: "[1]", ExpiresAt: inMinutes(5)},
		{ID: "x1", Envelope: "{", ExpiresAt: inMinutes(5)},
		{ID: "x1", Envelope: "{}", ExpiresAt: "tomorrow"},
		{ID: "x1", Envelope: "{}", ExpiresAt: inMinutes(-1)},
		{ID: "x1", Envelope: "{}", ExpiresAt: inMinutes(25 * 60)},
	} {
		if _, err := as.ApprovalSubmit(bad); client.ErrorCode(err) != proto.CodeInvalid {
			t.Errorf("submit %+v: %v", bad, err)
		}
	}

	exp := inMinutes(5)
	ap, err := as.ApprovalSubmit(proto.ApprovalSubmitArgs{ID: "a1b2", Envelope: testEnvelope, ExpiresAt: exp})
	if err != nil || ap.State != proto.ApprovalPending || ap.Session != "ag" || ap.Requester != "ag" || ap.ExpiresAt != exp || ap.Envelope != "" {
		t.Fatalf("submit = %+v %v", ap, err)
	}
	if ev, d := approvalEvent(t, sub); ev.Session != "ag" || d.ID != "a1b2" || d.Requester != "ag" || d.State != proto.ApprovalPending {
		t.Fatalf("event = %+v %+v", ev, d)
	}
	// Idempotent resubmit; another envelope under the same id is exists.
	if again, err := as.ApprovalSubmit(proto.ApprovalSubmitArgs{ID: "a1b2", Envelope: testEnvelope, ExpiresAt: exp}); err != nil || again.State != proto.ApprovalPending {
		t.Fatalf("resubmit = %+v %v", again, err)
	}
	if _, err := as.ApprovalSubmit(proto.ApprovalSubmitArgs{ID: "a1b2", Envelope: "{}", ExpiresAt: exp}); client.ErrorCode(err) != proto.CodeExists {
		t.Fatalf("resubmit other envelope: %v", err)
	}

	other := dialAs(t, e, "other")
	if _, err := other.Approvals(proto.ApprovalsArgs{}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Errorf("session list: %v", err)
	}
	if _, err := as.ApprovalAnswer("a1b2", `{"v":2}`); client.ErrorCode(err) != proto.CodeForbidden {
		t.Errorf("session answers its own approval: %v", err)
	}
	if _, err := other.ApprovalWait("a1b2", 0); client.ErrorCode(err) != proto.CodeNotFound {
		t.Errorf("other session waits: %v", err)
	}

	l, err := c.Approvals(proto.ApprovalsArgs{})
	if err != nil || len(l.Approvals) != 1 || l.Approvals[0].Envelope != testEnvelope || l.Digest == "" {
		t.Fatalf("list = %+v %v", l, err)
	}
	if nm, err := c.Approvals(proto.ApprovalsArgs{SinceDigest: l.Digest}); err != nil || !nm.NotModified {
		t.Fatalf("not modified = %+v %v", nm, err)
	}
	b, err := c.Board("")
	if err != nil || len(b.Approvals) != 1 || b.Approvals[0].ID != "a1b2" || b.Approvals[0].Session != "ag" {
		t.Fatalf("board approvals = %+v %v", b.Approvals, err)
	}

	// The requester long-polls; the human answers meanwhile.
	resp := "{\"v\":2,\"id\":\"a1b2\",\"decision\":\"approve\",  \"device\":\"kdev\",\"sig\":\"MEQC\"}"
	got := make(chan proto.Approval, 1)
	go func() {
		w, err := dialAs(t, e, "ag").ApprovalWait("a1b2", 10000)
		if err != nil {
			t.Error(err)
		}
		got <- w
	}()
	time.Sleep(100 * time.Millisecond)
	if _, err := c.ApprovalAnswer("a1b2", "not json"); client.ErrorCode(err) != proto.CodeInvalid {
		t.Errorf("bad response: %v", err)
	}
	ans, err := c.ApprovalAnswer("a1b2", resp)
	if err != nil || ans.State != proto.ApprovalAnswered || ans.Response != "" || ans.By == "" {
		t.Fatalf("answer = %+v %v", ans, err)
	}
	select {
	case w := <-got:
		if w.State != proto.ApprovalAnswered || w.Response != resp {
			t.Fatalf("wait = %+v", w)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("wait did not return")
	}
	if _, d := approvalEvent(t, sub); d.State != proto.ApprovalAnswered {
		t.Fatalf("answered event = %+v", d)
	}
	if _, err := c.ApprovalAnswer("a1b2", resp); client.ErrorCode(err) != proto.CodeConflict {
		t.Errorf("second answer: %v", err)
	}
	if l, _ := c.Approvals(proto.ApprovalsArgs{States: []string{"answered"}}); len(l.Approvals) != 1 || l.Approvals[0].Response != "" {
		t.Errorf("answered list = %+v", l)
	}
	if b, _ := c.Board(""); len(b.Approvals) != 0 {
		t.Errorf("board after answer = %+v", b.Approvals)
	}
}

// Expiry, requester cancel, session exit and the pending limit.
func TestApprovalExpiryCancelLimits(t *testing.T) {
	e := startDaemon(t)
	c := e.dial(t)
	mustRun(t, c, "ag", "cat")
	as := dialAs(t, e, "ag")

	exp := time.Now().Add(1500 * time.Millisecond).UTC().Format(time.RFC3339Nano)
	w, err := as.ApprovalSubmit(proto.ApprovalSubmitArgs{ID: "e1", Envelope: "{}", ExpiresAt: exp, WaitMs: 5000})
	if err != nil || w.State != proto.ApprovalExpired || w.Reason != proto.ApprovalReasonExpires {
		t.Fatalf("expired = %+v %v", w, err)
	}
	if _, err := c.ApprovalAnswer("e1", "{}"); client.ErrorCode(err) != proto.CodeConflict {
		t.Errorf("answer after expiry: %v", err)
	}

	if _, err := as.ApprovalSubmit(proto.ApprovalSubmitArgs{ID: "c1", Envelope: "{}", ExpiresAt: inMinutes(5)}); err != nil {
		t.Fatal(err)
	}
	if x, err := as.ApprovalCancel("c1"); err != nil || x.State != proto.ApprovalCancelled || x.Reason != proto.ApprovalReasonRequester {
		t.Fatalf("cancel = %+v %v", x, err)
	}
	if _, err := as.ApprovalCancel("c1"); client.ErrorCode(err) != proto.CodeConflict {
		t.Errorf("cancel twice: %v", err)
	}

	for i, id := range []string{"p1", "p2", "p3", "p4", "p5"} {
		_, err := as.ApprovalSubmit(proto.ApprovalSubmitArgs{ID: id, Envelope: "{}", ExpiresAt: inMinutes(5)})
		if i < proto.MaxApprovalPending && err != nil {
			t.Fatal(err)
		}
		if i == proto.MaxApprovalPending && client.ErrorCode(err) != proto.CodeBusy {
			t.Fatalf("over the pending limit: %v", err)
		}
	}
	if err := c.Kill("ag", "KILL"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		x, err := c.ApprovalWait("p1", 0)
		if err == nil && x.State == proto.ApprovalCancelled {
			if x.Reason != proto.ApprovalReasonSessionExited {
				t.Fatalf("reason = %q", x.Reason)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not cancelled after exit: %+v %v", x, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if l, _ := c.Approvals(proto.ApprovalsArgs{}); len(l.Approvals) != 0 {
		t.Errorf("pending after exit = %+v", l)
	}
}

// Relay devices: owner operate devices list (session globs) and answer;
// view devices and guests are refused.
func TestApprovalOverRelay(t *testing.T) {
	e, _ := relayEnv(t)
	c := e.dial(t)
	mustRun(t, c, "codex@web", "cat")
	mustRun(t, c, "claude@api", "cat")
	for _, n := range []string{"codex@web", "claude@api"} {
		if _, err := dialAs(t, e, n).ApprovalSubmit(proto.ApprovalSubmitArgs{ID: "id-" + n[:5], Envelope: testEnvelope, ExpiresAt: inMinutes(5)}); err != nil {
			t.Fatal(err)
		}
	}
	remote := func(a proto.RelayArgs) *client.Client {
		tg, _ := pairDevice(t, c, a, true)
		d := &relayclient.Dialer{Target: tg}
		t.Cleanup(func() { _ = d.Close() })
		return remoteClient(t, d)
	}
	view := remote(proto.RelayArgs{Scope: "view"})
	if _, err := view.Approvals(proto.ApprovalsArgs{}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Errorf("view list: %v", err)
	}
	guest := remote(proto.RelayArgs{Scope: "operate", Guest: true, Sessions: []string{"codex@*"}})
	if _, err := guest.ApprovalAnswer("id-codex", "{}"); client.ErrorCode(err) != proto.CodeForbidden {
		t.Errorf("guest answer: %v", err)
	}
	op := remote(proto.RelayArgs{Scope: "operate", Sessions: []string{"codex@*"}})
	l, err := op.Approvals(proto.ApprovalsArgs{})
	if err != nil || len(l.Approvals) != 1 || l.Approvals[0].ID != "id-codex" || l.Approvals[0].Envelope != testEnvelope {
		t.Fatalf("device list = %+v %v", l, err)
	}
	if _, err := op.ApprovalAnswer("id-claud", "{}"); client.ErrorCode(err) != proto.CodeNotFound {
		t.Errorf("answer outside globs: %v", err)
	}
	if _, err := op.ApprovalWait("id-codex", 0); client.ErrorCode(err) != proto.CodeForbidden {
		t.Errorf("device wait: %v", err)
	}
	a, err := op.ApprovalAnswer("id-codex", `{"v":2,"decision":"deny"}`)
	if err != nil || a.State != proto.ApprovalAnswered || len(a.By) < 8 || a.By[:7] != "device:" {
		t.Fatalf("device answer = %+v %v", a, err)
	}
	if w, err := dialAs(t, e, "codex@web").ApprovalWait("id-codex", 0); err != nil || w.Response != `{"v":2,"decision":"deny"}` {
		t.Fatalf("requester sees = %+v %v", w, err)
	}
}

// A local human (socket or SSH, outside any session) may request too; the
// record has no session, sessions do not see it, limited relay devices do
// not either, and a relay device can never request.
func TestApprovalHumanRequester(t *testing.T) {
	e, _ := relayEnv(t)
	c := e.dial(t)
	mustRun(t, c, "codex@web", "cat")
	sub := subscribe(t, e.sock, proto.SubscribeArgs{Kinds: []string{"approval"}})
	expectHello(t, sub, e)
	ap, err := c.ApprovalSubmit(proto.ApprovalSubmitArgs{ID: "h1", Envelope: testEnvelope, ExpiresAt: inMinutes(5)})
	if err != nil || ap.Session != "" || ap.Requester == "" || ap.Requester[:6] != "human:" {
		t.Fatalf("human submit = %+v %v", ap, err)
	}
	if ev, d := approvalEvent(t, sub); ev.Session != "" || d.Requester != ap.Requester {
		t.Fatalf("event = %+v %+v", ev, d)
	}
	if _, err := dialAs(t, e, "codex@web").ApprovalWait("h1", 0); client.ErrorCode(err) != proto.CodeNotFound {
		t.Errorf("session waits on a human record: %v", err)
	}
	if b, _ := c.Board(""); len(b.Approvals) != 1 || b.Approvals[0].Session != "" || b.Approvals[0].Requester != ap.Requester {
		t.Errorf("board = %+v", b.Approvals)
	}
	remote := func(a proto.RelayArgs) *client.Client {
		tg, _ := pairDevice(t, c, a, true)
		d := &relayclient.Dialer{Target: tg}
		t.Cleanup(func() { _ = d.Close() })
		return remoteClient(t, d)
	}
	limited := remote(proto.RelayArgs{Scope: "operate", Sessions: []string{"codex@*"}})
	if l, err := limited.Approvals(proto.ApprovalsArgs{}); err != nil || len(l.Approvals) != 0 {
		t.Errorf("limited device list = %+v %v", l, err)
	}
	owner := remote(proto.RelayArgs{Scope: "operate"})
	if _, err := owner.ApprovalSubmit(proto.ApprovalSubmitArgs{ID: "d1", Envelope: "{}", ExpiresAt: inMinutes(5)}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Errorf("relay device submit: %v", err)
	}
	big := `{"x":"` + strings.Repeat("a", proto.MaxApprovalResponse-8) + `"}` // exactly the limit, through the relay
	if _, err := owner.ApprovalAnswer("h1", big); err != nil {
		t.Fatalf("32 KiB-class answer: %v", err)
	}
	if w, err := c.ApprovalWait("h1", 0); err != nil || w.Response != big || w.State != proto.ApprovalAnswered {
		t.Fatalf("human requester wait = %v", err)
	}
}
