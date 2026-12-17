package newsession

import (
	"testing"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestAvailableWithoutDetection(t *testing.T) {
	h := backend.HostStatus{Host: backend.Host{ID: "h"}, State: backend.HostOnline, AgentdVer: "0.22.0"}
	if !available(h, TargetAgentd) || !available(h, TargetShell) || available(h, TargetZellij) {
		t.Error("daemon up, no detection: want agentd and SSH only")
	}
	h.AgentdVer = ""
	if available(h, TargetAgentd) {
		t.Error("no daemon, no detection: agentd available")
	}
}

func TestHarnessStateWithoutDetection(t *testing.T) {
	info := backend.LaunchInfo{Harnesses: []proto.HarnessBin{{Name: "claude", Available: true}, {Name: "gemini"}}}
	for _, tc := range []struct {
		agent  string
		target int
		info   backend.LaunchInfo
		want   int
	}{
		{"claude", TargetZellij, info, stateInstalled},
		{"gemini", TargetShell, info, stateMissing},
		{"codex", TargetZellij, info, stateUnknown},
		{"claude", TargetAgentd, backend.LaunchInfo{}, stateUnknown},
	} {
		if got := harnessState(tc.agent, tc.target, false, nil, tc.info); got != tc.want {
			t.Errorf("%s target %d: %d, want %d", tc.agent, tc.target, got, tc.want)
		}
	}
	caps := &backend.Capabilities{Tools: map[string]backend.Tool{"codex": {Installed: true}}}
	if got := harnessState("claude", TargetZellij, false, caps, info); got != stateMissing {
		t.Errorf("detection wins for zellij: %d", got)
	}
}
