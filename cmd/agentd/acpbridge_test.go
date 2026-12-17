package main

import (
	"strings"
	"testing"
)

func TestACPBridgeCmdArgs(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"codex"}, "unsupported harness"},
		{[]string{"claude", "extra"}, "go after --"},
		{[]string{"claude", "--log-level", "loud"}, "invalid --log-level"},
	} {
		cmd := acpBridgeCmd()
		cmd.SetArgs(c.args)
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err %v, want %q", c.args, err, c.want)
		}
	}
	cmd := acpBridgeMCPCmd()
	cmd.SetArgs([]string{"--sock", "/x"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "required") {
		t.Errorf("bridge-mcp without --session: %v", err)
	}
}
