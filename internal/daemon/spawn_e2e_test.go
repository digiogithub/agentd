package daemon_test

import (
	"testing"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/daemon"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/testutil"
)

// TestSpawnOnMessage: with [delivery] on_message = "spawn" a new message to
// fake@a starts fake@a2 in the same directory and is typed into it; a reply to
// a message of fake@a stays with fake@a; spawn_max = 1 makes the next new
// message go to fake@a itself.
func TestSpawnOnMessage(t *testing.T) {
	sock, srv := startDeliveryServerCfg(t, "\n[delivery]\non_message = \"spawn\"\nspawn_max = 1\nsessions = [\"fake@*\"]\n")
	bin := testutil.BuildFakeAgent(t)
	c, err := client.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	cwd := t.TempDir()
	if _, err := c.Run(proto.RunArgs{Name: "fake@a", Cwd: cwd, Cmd: []string{bin}, Profile: "fake"}); err != nil {
		t.Fatal(err)
	}
	waitDump(t, c, "fake@a", "fakeagent ready")

	m1, err := c.Send(proto.SendArgs{To: "fake@a", Body: "new task one"})
	if err != nil {
		t.Fatal(err)
	}
	var spawned proto.SessionInfo
	testutil.WaitFor(t, timeout, func() bool {
		ls, err := c.Ls()
		if err != nil {
			return false
		}
		for _, s := range ls {
			if s.Labels[daemon.LabelSpawnedFrom] == "fake@a" {
				spawned = s
				return true
			}
		}
		return false
	}, "an agent should be spawned for the message", nil)
	if spawned.Name != "fake@a2" || spawned.Cwd != cwd {
		t.Fatalf("spawned %q in %q, want fake@a2 in %q", spawned.Name, spawned.Cwd, cwd)
	}
	waitDump(t, c, "fake@a2", "new task one")
	testutil.WaitFor(t, timeout, func() bool { return messageState(t, c, "fake@a2", m1.ID) == "delivered" },
		"message 1 should be delivered to fake@a2", nil)

	// spawn_max = 1 reached: the next new message goes to fake@a.
	if _, err := c.Send(proto.SendArgs{To: "fake@a", Body: "second task"}); err != nil {
		t.Fatal(err)
	}
	waitDump(t, c, "fake@a", "second task")
	_ = srv
}
