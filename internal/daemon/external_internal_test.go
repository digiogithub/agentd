package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/screen"
	"github.com/digiogithub/agentd/internal/session"
)

// startSleeper starts a process that stands for an external program.
func startSleeper(t *testing.T) *exec.Cmd {
	t.Helper()
	if _, err := procStart(os.Getpid()); err != nil {
		t.Skipf("no process start times here: %v", err)
	}
	c := exec.Command("sleep", "60")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = c.Process.Kill()
		_ = c.Wait()
	})
	return c
}

func fastExtPoll(t *testing.T) {
	old := extPoll
	extPoll = 20 * time.Millisecond
	t.Cleanup(func() { extPoll = old })
}

var testHuman = caller{id: "human:test", via: viaUID}

func registerExt(t *testing.T, s *Server, pid int, a proto.ExternalRegisterArgs) proto.ExternalRegisterResult {
	t.Helper()
	a.Pid = pid
	res, err := s.externalRegister(context.Background(), peerInfo{pid: pid, uid: os.Getuid()}, testHuman, a)
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	return res
}

func codeOf(err error) string {
	var ce *proto.CodedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func TestExternalRegisterIdentityAndInfo(t *testing.T) {
	s := newTestServer(t)
	c := startSleeper(t)
	res := registerExt(t, s, c.Process.Pid, proto.ExternalRegisterArgs{Name: "pando@proj", Harness: "pando", Cwd: "/tmp/proj"})
	if res.Name != "pando@proj" || len(res.Token) != 64 || res.Mode != proto.RunModeExternal || res.Delivery != proto.DeliverySelf {
		t.Fatalf("result = %+v", res)
	}

	// Ancestry: the registered pid (and processes under it) is the session.
	who, err := s.resolveOnce(peerInfo{pid: c.Process.Pid, uid: os.Getuid()}, proto.Auth{})
	if err != nil || !who.session || who.id != "pando@proj" || who.via != viaProcess {
		t.Fatalf("by process = %+v, %v", who, err)
	}
	// Token, from a process outside its tree (the test process = the daemon's pid).
	who, err = s.resolveOnce(peerInfo{pid: os.Getpid(), uid: os.Getuid()}, proto.Auth{Token: res.Token})
	if err != nil || who.id != "pando@proj" || who.via != viaToken {
		t.Fatalf("by token = %+v, %v", who, err)
	}

	// The same process again: the same registration.
	again := registerExt(t, s, c.Process.Pid, proto.ExternalRegisterArgs{Name: "other"})
	if again != res {
		t.Fatalf("re-register = %+v, want %+v", again, res)
	}

	ls, err := s.ls(context.Background(), "", false)
	if err != nil || len(ls.Sessions) != 1 {
		t.Fatalf("ls = %+v, %v", ls, err)
	}
	in := ls.Sessions[0]
	if in.Mode != proto.RunModeExternal || in.Delivery != proto.DeliverySelf || in.Pid != c.Process.Pid ||
		in.Cwd != "/tmp/proj" || in.State != session.StateRunning || in.Status != string(screen.StatusIdle) {
		t.Fatalf("info = %+v", in)
	}
}

func TestExternalRegisterNames(t *testing.T) {
	s := newTestServer(t)
	a, b, c := startSleeper(t), startSleeper(t), startSleeper(t)
	registerExt(t, s, a.Process.Pid, proto.ExternalRegisterArgs{Name: "pando@x"})
	if r := registerExt(t, s, b.Process.Pid, proto.ExternalRegisterArgs{Name: "pando@x"}); r.Name != "pando@x2" {
		t.Fatalf("second name = %q", r.Name)
	}
	_, err := s.externalRegister(context.Background(), peerInfo{pid: c.Process.Pid, uid: os.Getuid()}, testHuman,
		proto.ExternalRegisterArgs{Name: "pando@x", Exact: true, Pid: c.Process.Pid})
	if codeOf(err) != proto.CodeExists {
		t.Fatalf("exact = %v", err)
	}
	if r := registerExt(t, s, c.Process.Pid, proto.ExternalRegisterArgs{Harness: "pando", Cwd: "/src/webapp"}); r.Name != "pando@webapp" {
		t.Fatalf("default name = %q", r.Name)
	}
}

func TestExternalRegisterRefusals(t *testing.T) {
	s := newTestServer(t)
	c := startSleeper(t)
	other := startSleeper(t)
	ctx := context.Background()
	peer := peerInfo{pid: c.Process.Pid, uid: os.Getuid()}

	// A pid that is not the caller or its ancestor.
	_, err := s.externalRegister(ctx, peer, testHuman, proto.ExternalRegisterArgs{Pid: other.Process.Pid})
	if codeOf(err) != proto.CodeForbidden {
		t.Fatalf("foreign pid = %v", err)
	}
	// A session or a relay device.
	_, err = s.externalRegister(ctx, peer, caller{id: "claude@x", session: true}, proto.ExternalRegisterArgs{Pid: c.Process.Pid})
	if codeOf(err) != proto.CodeForbidden {
		t.Fatalf("session caller = %v", err)
	}
	_, err = s.externalRegister(ctx, peer, caller{id: "human:test", dev: &relayDevice{}}, proto.ExternalRegisterArgs{Pid: c.Process.Pid})
	if codeOf(err) != proto.CodeForbidden {
		t.Fatalf("device caller = %v", err)
	}
	// The daemon itself.
	_, err = s.externalRegister(ctx, peerInfo{pid: os.Getpid(), uid: os.Getuid()}, testHuman, proto.ExternalRegisterArgs{Pid: os.Getpid()})
	if codeOf(err) != proto.CodeInvalid {
		t.Fatalf("daemon ancestor = %v", err)
	}
	_, err = s.externalRegister(ctx, peer, testHuman, proto.ExternalRegisterArgs{Pid: c.Process.Pid, Cwd: "rel"})
	if codeOf(err) != proto.CodeInvalid {
		t.Fatalf("relative cwd = %v", err)
	}
}

func TestExternalMailIsNotDelivered(t *testing.T) {
	s := newTestServer(t)
	c := startSleeper(t)
	res := registerExt(t, s, c.Process.Pid, proto.ExternalRegisterArgs{Name: "pando@p"})
	ctx := context.Background()
	if _, _, ok := s.Lookup(res.Name); ok {
		t.Fatal("delivery target found for an external session")
	}
	sent, err := s.send(ctx, testHuman, proto.SendArgs{To: res.Name, Body: "hola"})
	if err != nil {
		t.Fatal(err)
	}
	me := caller{id: res.Name, session: true, via: viaToken}
	inbox, err := s.inbox(ctx, me, proto.InboxArgs{})
	if err != nil || len(inbox.Messages) != 1 || inbox.Messages[0].ID != sent.ID {
		t.Fatalf("inbox = %+v, %v", inbox, err)
	}
	m, err := s.Store.Get(ctx, sent.ID)
	if err != nil || m.State != mailbox.StateDelivered {
		t.Fatalf("state = %q, %v", m.State, err)
	}
}

func TestExternalStatusAndNoTerminal(t *testing.T) {
	s := newTestServer(t)
	c := startSleeper(t)
	res := registerExt(t, s, c.Process.Pid, proto.ExternalRegisterArgs{Name: "pando@s"})
	me := caller{id: res.Name, session: true, via: viaToken}
	r, err := s.externalStatus(me, proto.ExternalStatusArgs{Status: "working", Reason: "thinking"})
	if err != nil || r.Status != "working" {
		t.Fatalf("status = %+v, %v", r, err)
	}
	v, err := s.viewOp(testHuman, proto.ViewArgs{Name: res.Name})
	view, _ := v.(proto.View)
	if err != nil || view.Status != "working" || view.StatusReason != "thinking" || view.Revision != r.Revision {
		t.Fatalf("view = %+v, %v", v, err)
	}
	if _, err := s.externalStatus(me, proto.ExternalStatusArgs{Status: "exited"}); codeOf(err) != proto.CodeInvalid {
		t.Fatalf("bad status = %v", err)
	}
	if _, err := s.externalStatus(testHuman, proto.ExternalStatusArgs{Status: "idle"}); codeOf(err) != proto.CodeForbidden {
		t.Fatalf("human status = %v", err)
	}
	if _, err := s.dump(proto.DumpArgs{Name: res.Name}); codeOf(err) != proto.CodeInvalid {
		t.Fatalf("dump = %v", err)
	}
	if err := s.typeText(testHuman, proto.TypeArgs{Name: res.Name, Text: "x"}); codeOf(err) != proto.CodeInvalid {
		t.Fatalf("type = %v", err)
	}
	if _, err := s.actOp(context.Background(), testHuman, proto.ActArgs{Name: res.Name, Action: proto.ActPrompt, Text: "x"}); codeOf(err) != proto.CodeInvalid {
		t.Fatalf("act = %v", err)
	}
	if _, err := s.chatOp(testHuman, proto.ChatArgs{Name: res.Name}); codeOf(err) != proto.CodeInvalid {
		t.Fatalf("chat = %v", err)
	}
	if _, err := s.sessionDelivery(me, proto.SessionDeliveryArgs{Delivery: proto.DeliveryDaemon}); codeOf(err) != proto.CodeInvalid {
		t.Fatalf("external delivery daemon = %v", err)
	}
}

func waitGone(t *testing.T, s *Server, name string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := s.lookup(name); err != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("session %q still registered", name)
}

func TestExternalEndsWithItsProcess(t *testing.T) {
	fastExtPoll(t)
	s := newTestServer(t)
	c := startSleeper(t)
	res := registerExt(t, s, c.Process.Pid, proto.ExternalRegisterArgs{Name: "pando@d"})
	_ = c.Process.Kill()
	_ = c.Wait()
	waitGone(t, s, res.Name)
	// Its token is gone with it.
	if _, err := s.resolveOnce(peerInfo{pid: os.Getpid(), uid: os.Getuid()}, proto.Auth{Token: res.Token}); codeOf(err) != proto.CodeForbidden {
		t.Fatalf("stale token = %v", err)
	}
	// The name is free again.
	d := startSleeper(t)
	if r := registerExt(t, s, d.Process.Pid, proto.ExternalRegisterArgs{Name: "pando@d", Exact: true}); r.Name != "pando@d" {
		t.Fatalf("name = %q", r.Name)
	}
}

func TestExternalUnregister(t *testing.T) {
	s := newTestServer(t)
	c := startSleeper(t)
	res := registerExt(t, s, c.Process.Pid, proto.ExternalRegisterArgs{Name: "pando@u"})
	if _, err := s.externalUnregister(testHuman, proto.ExternalUnregisterArgs{}); codeOf(err) != proto.CodeInvalid {
		t.Fatalf("human without name = %v", err)
	}
	r, err := s.externalUnregister(caller{id: res.Name, session: true}, proto.ExternalUnregisterArgs{})
	if err != nil || r.Name != res.Name {
		t.Fatalf("unregister = %+v, %v", r, err)
	}
	waitGone(t, s, res.Name)
	if _, err := procStart(c.Process.Pid); err != nil {
		t.Fatalf("unregister must not touch the process: %v", err)
	}
}

func TestSessionDeliverySelf(t *testing.T) {
	s := newTestServer(t)
	ctx := context.Background()
	if _, err := s.run(ctx, proto.RunArgs{Name: "a", Cmd: []string{"cat"}, Delivery: proto.DeliverySelf}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.Lookup("a"); ok {
		t.Fatal("run delivery self: still a delivery target")
	}
	me := caller{id: "a", session: true, via: viaToken}
	if r, err := s.sessionDelivery(me, proto.SessionDeliveryArgs{Delivery: proto.DeliveryDaemon}); err != nil || r.Delivery != proto.DeliveryDaemon {
		t.Fatalf("daemon = %+v, %v", r, err)
	}
	if _, _, ok := s.Lookup("a"); !ok {
		t.Fatal("delivery daemon: no target")
	}
	e, _ := s.lookup("a")
	if info := s.info(ctx, e); info.Delivery != "" {
		t.Fatalf("info delivery = %q", info.Delivery)
	}
	if _, err := s.sessionDelivery(caller{id: "b", session: true}, proto.SessionDeliveryArgs{Name: "a", Delivery: proto.DeliverySelf}); codeOf(err) != proto.CodeForbidden {
		t.Fatalf("other session = %v", err)
	}
	if _, err := s.sessionDelivery(testHuman, proto.SessionDeliveryArgs{Name: "a", Delivery: "x"}); codeOf(err) != proto.CodeInvalid {
		t.Fatalf("bad mode = %v", err)
	}
	if r, err := s.sessionDelivery(testHuman, proto.SessionDeliveryArgs{Name: "a", Delivery: proto.DeliverySelf}); err != nil || r.Delivery != proto.DeliverySelf {
		t.Fatalf("human self = %+v, %v", r, err)
	}
	if info := s.info(ctx, e); info.Delivery != proto.DeliverySelf {
		t.Fatalf("info delivery = %q", info.Delivery)
	}
	if _, err := s.run(ctx, proto.RunArgs{Name: "c", Cmd: []string{"cat"}, Delivery: "bogus"}); codeOf(err) != proto.CodeInvalid {
		t.Fatalf("run bogus delivery = %v", err)
	}
}

func TestExternalSurvivesUpgradeHandoff(t *testing.T) {
	s1 := newTestServer(t)
	c := startSleeper(t)
	res := registerExt(t, s1, c.Process.Pid, proto.ExternalRegisterArgs{Name: "pando@h", Harness: "pando", Cwd: "/tmp/h"})
	me := caller{id: res.Name, session: true, via: viaToken}
	if _, err := s1.externalStatus(me, proto.ExternalStatusArgs{Status: "working"}); err != nil {
		t.Fatal(err)
	}
	e1, _ := s1.lookup(res.Name)
	e1.view.shutdown()
	hs := s1.extHandoffEntry(e1)
	raw, err := json.Marshal(handoff{Version: HandoffVersion, Sessions: []handoffSession{hs}})
	if err != nil {
		t.Fatal(err)
	}
	var h handoff
	if err := json.Unmarshal(raw, &h); err != nil {
		t.Fatal(err)
	}
	s1.mu.Lock()
	delete(s1.sessions, res.Name) // the old daemon is gone after exec
	s1.mu.Unlock()
	e1.ext.end(0)

	s2 := newTestServer(t)
	s2.restoreSessions(&h)
	e2, err := s2.lookup(res.Name)
	if err != nil {
		t.Fatal(err)
	}
	who, err := s2.resolveOnce(peerInfo{pid: os.Getpid(), uid: os.Getuid()}, proto.Auth{Token: res.Token})
	if err != nil || who.id != res.Name {
		t.Fatalf("token after upgrade = %+v, %v", who, err)
	}
	info := s2.info(context.Background(), e2)
	if info.Mode != proto.RunModeExternal || info.Status != "working" || info.Cwd != "/tmp/h" {
		t.Fatalf("info after upgrade = %+v", info)
	}
	if _, _, ok := s2.Lookup(res.Name); ok {
		t.Fatal("delivery target after upgrade")
	}
}

func TestSelfDeliverySurvivesHandoffEntry(t *testing.T) {
	s := newTestServer(t)
	if _, err := s.run(context.Background(), proto.RunArgs{Name: "a", Cmd: []string{"cat"}, Delivery: proto.DeliverySelf}); err != nil {
		t.Fatal(err)
	}
	e, _ := s.lookup("a")
	if hs := s.handoffEntry(e, session.State{}, -1); !hs.SelfDelivery {
		t.Fatal("handoff lost delivery self")
	}
}
