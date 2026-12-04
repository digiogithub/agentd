package daemon

import (
	"testing"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

// TestTeamLeaseRespondRelayGate: owner devices with scope >= operate answer
// for a session within their globs; views, guests and out-of-glob names are
// refused; the op is audited.
func TestTeamLeaseRespondRelayGate(t *testing.T) {
	req := func(name string) *proto.Request {
		return &proto.Request{Op: proto.OpTeamLeaseRespond, Args: []byte(`{"name":"` + name + `","lease":"l1","answer":"release"}`)}
	}
	view := &relayDevice{ID: "v", Kind: relayDeviceKindOwner, Scope: config.RelayScopeView}
	if _, err := relayGate(view, req("web")); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("view device: %v", err)
	}
	op := &relayDevice{ID: "o", Kind: relayDeviceKindOwner, Scope: config.RelayScopeOperate}
	if name, err := relayGate(op, req("web")); err != nil || name != "web" {
		t.Fatalf("operate device: %q %v", name, err)
	}
	if _, err := relayGate(op, &proto.Request{Op: proto.OpTeamLeaseRespond, Args: []byte(`{"lease":"l1","answer":"release"}`)}); proto.CodeOf(err) != proto.CodeInvalid {
		t.Fatalf("no name: %v", err)
	}
	limited := &relayDevice{ID: "l", Kind: relayDeviceKindOwner, Scope: config.RelayScopeOperate, Sessions: []string{"api*"}}
	if _, err := relayGate(limited, req("web")); proto.CodeOf(err) != proto.CodeNotFound {
		t.Fatalf("outside globs: %v", err)
	}
	if name, err := relayGate(limited, req("api1")); err != nil || name != "api1" {
		t.Fatalf("inside globs: %q %v", name, err)
	}
	guest := &relayDevice{ID: "g", Kind: relayDeviceKindGuest, Scope: config.RelayScopeOperate, Sessions: []string{"web"}}
	if _, err := relayGate(guest, req("web")); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("guest: %v", err)
	}
}
