package core_test

import (
	"context"
	"errors"
	"testing"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestConfigGetSetApply(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	fd.config = proto.ConfigView{Path: "/c.toml", Push: proto.ConfigPush{Debounce: "30s"}, CanApply: true,
		Teams: map[string]proto.ConfigTeam{"acme": {Enabled: true}}}
	b := newBackend(t, sshOpts(dir, fd.sock))
	ctx := context.Background()

	v, err := b.ConfigGet(ctx, backend.LocalHostID)
	if err != nil || v.Path != "/c.toml" || !v.Teams["acme"].Enabled || v.ApplyNeeded {
		t.Fatalf("get %+v err %v", v, err)
	}
	res, err := b.ConfigSet(ctx, backend.LocalHostID, proto.ConfigSetArgs{Push: &proto.ConfigPush{Enabled: true, Debounce: "1m"},
		PushCredentials: []byte(`{"type":"service_account"}`)})
	if err != nil || !res.View.ApplyNeeded || !res.View.Push.Enabled || res.Backup != "/c.toml.bak" {
		t.Fatalf("set %+v err %v", res, err)
	}
	if err := b.ApplyConfig(ctx, backend.LocalHostID); err != nil {
		t.Fatal(err)
	}
	fd.mu.Lock()
	sets, ups := fd.configSets, fd.upgrades
	fd.noConfig = true
	fd.mu.Unlock()
	if len(sets) != 1 || string(sets[0].PushCredentials) != `{"type":"service_account"}` || sets[0].Push.Debounce != "1m" || ups != 1 {
		t.Errorf("daemon saw sets %+v upgrades %d", sets, ups)
	}

	// An older daemon: unknown op becomes ErrConfigUnsupported.
	if _, err := b.ConfigGet(ctx, backend.LocalHostID); !errors.Is(err, backend.ErrConfigUnsupported) {
		t.Errorf("old daemon get: %v", err)
	}
	if _, err := b.ConfigSet(ctx, backend.LocalHostID, proto.ConfigSetArgs{}); !errors.Is(err, backend.ErrConfigUnsupported) {
		t.Errorf("old daemon set: %v", err)
	}
	if _, err := b.ConfigGet(ctx, "no-such-host"); err == nil {
		t.Error("unknown host accepted")
	}
}
