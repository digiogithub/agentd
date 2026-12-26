package daemon_test

import (
	"encoding/json"
	"runtime"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestSessionAccountDetected(t *testing.T) {
	t.Cleanup(daemon.SetAccountTimingsForTest(100*time.Millisecond, time.Hour))
	e := startDaemon(t)
	c := e.dial(t)
	sub := subscribe(t, e.sock, proto.SubscribeArgs{Kinds: []string{proto.EvSessionAccount}})
	expectHello(t, sub, e)

	// argv layer: known at once.
	if _, err := c.Run(proto.RunArgs{Name: "argv", Cmd: []string{"sh", "-c", "sleep 60", "--profile", "p1"}}); err != nil {
		t.Fatal(err)
	}
	if s := findSession(t, c, "argv"); s.Account == nil || s.Account.ID != "p1" || s.Account.Source != proto.AccountSourceArgv {
		t.Fatalf("argv account = %+v", s.Account)
	}
	var ad proto.AccountData
	ev := nextKind(t, sub, proto.EvSessionAccount) // first detection
	if json.Unmarshal(ev.Data, &ad) != nil || ad.Account == nil || ad.Account.ID != "p1" {
		t.Fatalf("first event = %+v", ev)
	}

	// label overrides, then removing it falls back.
	if _, err := c.Label("argv", map[string]string{"agentd.account": "manual"}); err != nil {
		t.Fatal(err)
	}
	ev = nextKind(t, sub, proto.EvSessionAccount)
	if json.Unmarshal(ev.Data, &ad) != nil || ev.Session != "argv" || ad.Account == nil || ad.Account.ID != "manual" {
		t.Fatalf("label event = %+v", ev)
	}
	if _, err := c.Label("argv", map[string]string{"agentd.account": ""}); err != nil {
		t.Fatal(err)
	}
	ev = nextKind(t, sub, proto.EvSessionAccount)
	if json.Unmarshal(ev.Data, &ad) != nil || ad.Account == nil || ad.Account.ID != "p1" {
		t.Fatalf("fallback event = %+v", ev)
	}

	if runtime.GOOS != "linux" {
		return
	}
	// env layer from a descendant process (a wrapper sets it only for the
	// harness it runs), found by the refresh after the start.
	if _, err := c.Run(proto.RunArgs{Name: "env", Cmd: []string{"sh", "-c", "CMA_ACTIVE_PROFILE=trabajo sleep 60; :"}}); err != nil {
		t.Fatal(err)
	}
	ev = nextKind(t, sub, proto.EvSessionAccount)
	if json.Unmarshal(ev.Data, &ad) != nil || ev.Session != "env" || ad.Account == nil ||
		ad.Account.ID != "trabajo" || ad.Account.Source != proto.AccountSourceEnv {
		t.Fatalf("env event = %+v (%s)", ev, ev.Data)
	}
	if s := findSession(t, c, "env"); s.Account == nil || s.Account.ID != "trabajo" {
		t.Fatalf("ls account = %+v", s.Account)
	}
}
