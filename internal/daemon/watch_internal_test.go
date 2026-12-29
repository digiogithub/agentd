package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"testing"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/watchlink"
)

// What an owner's phone may do with watch subscriptions, and what it never
// gets: a new source (it would run any command) and webhook secrets.
func TestRelayWatch(t *testing.T) {
	op := &relayDevice{ID: "d1", Kind: relayDeviceKindOwner, Scope: config.RelayScopeOperate}
	req := &proto.Request{Op: proto.OpWatch}
	if _, err := relayGate(op, req); err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]*relayDevice{
		"view":    {Kind: relayDeviceKindOwner, Scope: config.RelayScopeView},
		"guest":   {Kind: "guest", Scope: config.RelayScopeOperate, Sessions: []string{"a"}},
		"limited": {Kind: relayDeviceKindOwner, Scope: config.RelayScopeAdmin, Sessions: []string{"a"}},
	} {
		if _, err := relayGate(d, req); proto.CodeOf(err) != proto.CodeForbidden {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := relayGate(op, &proto.Request{Op: proto.OpWatchLink}); proto.CodeOf(err) != proto.CodeForbidden {
		t.Errorf("watch_link: %v", err)
	}

	s := New(nil, nil, nil, nil)
	a, b := net.Pipe()
	var got []proto.WatchLinkOpArgs
	svc := watchlink.New(b, bufio.NewReader(b), func(_ context.Context, _ string, data json.RawMessage) (any, error) {
		var q proto.WatchLinkOpArgs
		_ = json.Unmarshal(data, &q)
		got = append(got, q)
		return proto.WatchResult{Sources: []proto.WatchSourceInfo{{Name: "x", HookToken: "secret"}}}, nil
	})
	l := watchlink.New(a, bufio.NewReader(a), s.watchServe)
	go func() { _ = svc.Run() }()
	go func() { _ = l.Run() }()
	defer l.Close()
	defer svc.Close()
	s.watch.link = l
	call := func(a proto.WatchArgs) (proto.WatchResult, error) {
		return s.watchOp(context.Background(), caller{id: "human:ana", dev: op}, a)
	}
	for _, act := range []string{proto.WatchSourceAdd, "other"} {
		if _, err := call(proto.WatchArgs{Action: act, Source: "x"}); proto.CodeOf(err) != proto.CodeForbidden {
			t.Errorf("%s: %v", act, err)
		}
	}
	if _, err := call(proto.WatchArgs{Action: proto.WatchSourceApprove, Source: "x"}); proto.CodeOf(err) != proto.CodeInvalid {
		t.Errorf("approve without the hash: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("refused calls reached the service: %+v", got)
	}
	r, err := call(proto.WatchArgs{Action: proto.WatchSourceShow, Source: "x"})
	if err != nil || r.Sources[0].HookToken != "" {
		t.Fatalf("show: %+v %v", r, err)
	}
	if _, err := call(proto.WatchArgs{Action: proto.WatchSourceApprove, Source: "x", Hash: "h"}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].Session || got[1].Caller != "human:ana" {
		t.Fatalf("got %+v", got)
	}
}

func TestWatchChangedIsForHumans(t *testing.T) {
	ev := busEvent{ev: proto.Event{Kind: proto.EvWatchChanged}}
	for name, c := range map[string]struct {
		f    eventFilter
		want bool
	}{
		"human":       {eventFilter{}, true},
		"session":     {eventFilter{self: "a", allowSessions: true}, false},
		"operate":     {eventFilter{dev: &relayDevice{Kind: relayDeviceKindOwner, Scope: config.RelayScopeOperate}}, true},
		"view device": {eventFilter{dev: &relayDevice{Kind: relayDeviceKindOwner, Scope: config.RelayScopeView}}, false},
	} {
		if got := c.f.match(ev); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
