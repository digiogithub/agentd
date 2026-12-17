package core

import (
	"testing"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestRunModeAndSessionMode(t *testing.T) {
	for _, c := range []struct {
		spec backend.LaunchSpec
		want string
	}{
		{backend.LaunchSpec{}, ""},
		{backend.LaunchSpec{Mode: proto.RunModeTerminal}, proto.RunModeTerminal},
		{backend.LaunchSpec{Mode: proto.RunModeACP}, proto.RunModeACP},
		{backend.LaunchSpec{Mode: proto.RunModeACP, TerminalOnly: true}, ""},
	} {
		if got := runMode(c.spec); got != c.want {
			t.Errorf("runMode(%+v) = %q, want %q", c.spec, got, c.want)
		}
	}
	s := agentdSession("h", proto.SessionInfo{Name: "claude@x", Mode: proto.RunModeACP})
	if !s.ACP() || s.Mode != proto.RunModeACP {
		t.Errorf("ACP session mapped to %+v", s)
	}
	if s := agentdSession("h", proto.SessionInfo{Name: "claude@x", Mode: proto.RunModeTerminal}); s.ACP() || s.Mode != "" {
		t.Errorf("terminal session mapped to mode %q", s.Mode)
	}
}
