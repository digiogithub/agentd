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

func TestACPCommandTree(t *testing.T) {
	root := newRootCmd()
	for _, path := range [][]string{{"acp", "bridge"}, {"acp", "bridge-mcp"}, {"acp", "install"}, {"acp", "update"}, {"acp", "ls"}, {"acp", "rm"}, {"acp", "use"}} {
		c, _, err := root.Find(path)
		if err != nil || c.Name() != path[1] {
			t.Errorf("%v: %v %v", path, c, err)
		}
	}
	root.SetArgs([]string{"acp", "install", "pando"})
	root.SetOut(new(strings.Builder))
	root.SetErr(new(strings.Builder))
	if err := root.Execute(); err == nil || !strings.Contains(err.Error(), "no managed acp adapter") {
		t.Fatalf("install pando: %v", err)
	}
}
