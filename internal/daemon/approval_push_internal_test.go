package daemon

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

// An approval push carries ids only (never the envelope, even with
// include_preview), each approval gets its own push (no debounce between
// them) and data-mode tokens get "resolved" when the record closes.
func TestPushApproval(t *testing.T) {
	f := newFakeFCM(t)
	s := pushServer(t, f, func(c *config.PushConfig) { c.On = config.DefaultPushOn; c.IncludePreview = true })
	if _, err := s.pushRegister(humanCaller, proto.PushRegisterArgs{Token: "DATA", Platform: "android", Name: "p", HostRef: "r", Mode: "data"}); err != nil {
		t.Fatal(err)
	}
	register(t, s, "NOTIF")

	s.bus.publish(proto.EvApprovalChanged, "a@x", "", "", proto.ApprovalChangedData{ID: "r1", Requester: "a@x", State: proto.ApprovalPending})
	s.bus.publish(proto.EvApprovalChanged, "a@x", "", "", proto.ApprovalChangedData{ID: "r2", Requester: "a@x", State: proto.ApprovalPending})
	ms := f.wait(t, 4)
	bt := byToken(ms)
	n := bt["NOTIF"]
	if len(n) != 2 {
		t.Fatalf("notification token got %v", n)
	}
	nt := n[0]["notification"].(map[string]any)
	d := n[0]["data"].(map[string]any)
	if nt["title"] != "a@x pide aprobación" || nt["body"] != "hst" {
		t.Fatalf("notification %v", nt)
	}
	if d["reason"] != "approval" || d["approval_id"] != "r1" || d["session"] != "a@x" || d["requester"] != "a@x" || d["host"] != "hst" ||
		d["link"] != "agentd://open?h=hst&s=a%40x&approval=r1" || len(d) != 8 {
		t.Fatalf("data %v", d)
	}
	if tag := n[0]["android"].(map[string]any)["notification"].(map[string]any)["tag"]; tag != "hst/a@x/approval/r1" {
		t.Fatalf("tag %v", tag)
	}

	s.pushd.resolveApproval("a@x", "r9") // never pushed: nothing
	s.pushd.resolveApproval("a@x", "r1")
	s.pushd.resolveApproval("a@x", "r1") // twice: nothing
	ms = f.wait(t, 5)
	time.Sleep(100 * time.Millisecond)
	if f.count() != 5 {
		t.Fatalf("messages = %d, want 5", f.count())
	}
	rd := ms[4]["data"].(map[string]any)
	if ms[4]["token"] != "DATA" || rd["reason"] != "resolved" || rd["resolves"] != "approval" || rd["approval_id"] != "r1" ||
		rd["tag"] != "hst/a@x/approval/r1" {
		t.Fatalf("resolved %v", ms[4])
	}
}

// A human requester's push names no session and has a neutral title.
func TestPushApprovalHumanRequester(t *testing.T) {
	f := newFakeFCM(t)
	s := pushServer(t, f, func(c *config.PushConfig) { c.On = config.DefaultPushOn })
	register(t, s, "NOTIF")
	s.bus.publish(proto.EvApprovalChanged, "", "", "", proto.ApprovalChangedData{ID: "h1", Requester: "human:me", State: proto.ApprovalPending})
	m := f.wait(t, 1)[0]
	d := m["data"].(map[string]any)
	if m["notification"].(map[string]any)["title"] != "Aprobación pendiente" || d["session"] != nil || d["requester"] != "human:me" ||
		d["link"] != "agentd://open?h=hst&approval=h1" {
		t.Fatalf("message %v", m)
	}
}
