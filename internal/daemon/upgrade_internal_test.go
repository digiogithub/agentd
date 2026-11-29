package daemon

import (
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestUpgradeOnlyForHumansOnTheSocket(t *testing.T) {
	s := New(nil, nil, nil, nil)
	if _, err := s.upgradeOp(caller{id: "claude@x", session: true}, proto.UpgradeArgs{}); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("session caller: %v", err)
	}
	dev := &relayDevice{ID: "d", Kind: relayDeviceKindOwner, Scope: config.RelayScopeAdmin}
	if _, err := s.upgradeOp(caller{id: "human:me", dev: dev}, proto.UpgradeArgs{}); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("relay device: %v", err)
	}
	if _, err := relayGate(dev, &proto.Request{Op: proto.OpUpgrade}); proto.CodeOf(err) != proto.CodeForbidden {
		t.Fatalf("relay gate: %v", err)
	}
	if _, err := s.upgradeOp(caller{id: "human:me"}, proto.UpgradeArgs{Binary: "relative/agentd"}); proto.CodeOf(err) != proto.CodeInvalid {
		t.Fatalf("relative binary: %v", err)
	}
	if _, err := s.upgradeOp(caller{id: "human:me"}, proto.UpgradeArgs{Binary: "/bin/false"}); proto.CodeOf(err) != proto.CodeInvalid {
		t.Fatalf("binary without handoff support: %v", err)
	}
}

func TestHandoffFileRoundTrip(t *testing.T) {
	t.Setenv(config.EnvStateDir, t.TempDir())
	h := handoff{Version: HandoffVersion, FromVer: "0.13.0", ListenerFD: 7, LockFD: 8, Prev: "/x/daemon-prev",
		Sessions: []handoffSession{{FD: 9, Profile: "claude", Labels: map[string]string{"a": "b"}, Turn: 3}}}
	fd, err := writeHandoff(h)
	if err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(os.Getenv(config.EnvStateDir))
	if len(ents) != 0 {
		t.Fatalf("handoff file visible on disk: %v", ents)
	}
	t.Setenv(EnvHandoffFD, strconv.Itoa(fd))
	got, raw, err := readHandoff()
	if err != nil {
		t.Fatal(err)
	}
	if _, set := os.LookupEnv(EnvHandoffFD); set {
		t.Fatal("handoff variable left for the children")
	}
	if got.FromVer != "0.13.0" || got.LockFD != 8 || len(got.Sessions) != 1 || got.Sessions[0].Labels["a"] != "b" || got.Sessions[0].Turn != 3 {
		t.Fatalf("round trip: %+v", got)
	}
	// The fallback keeps unknown fields of a newer writer and sets fallback.
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["from_the_future"] = 1
	raw, _ = json.Marshal(m)
	fd, err = writeHandoffRaw(raw, got)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvHandoffFD, strconv.Itoa(fd))
	back, raw, err := readHandoff()
	if err != nil || !back.Fallback || !json.Valid(raw) {
		t.Fatalf("fallback handoff: %+v %v", back, err)
	}
	if err := json.Unmarshal(raw, &m); err != nil || m["from_the_future"] == nil {
		t.Fatalf("unknown field dropped: %v", m)
	}
}
