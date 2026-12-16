package mcpserver_test

import (
	"strings"
	"testing"

	"github.com/digiogithub/agentd/internal/client"
)

// A session that is not joined to a team gets "not joined to a team" from
// every team tool (the tools are registered for every session).
func TestTeamToolsNotJoined(t *testing.T) {
	sock := startDaemon(t)
	c, err := client.Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	a := connect(t, sock, runWithToken(t, c, "fake@a", t.TempDir(), "codex"))
	for name, args := range map[string]map[string]any{
		"agentd_team_send":   {"to": "#backend", "body": "hi"},
		"agentd_team_roster": {},
		"agentd_team_agents": {},
	} {
		res := call(t, a, name, args, nil)
		if !res.IsError || !strings.Contains(errText(res), "not joined to a team") {
			t.Errorf("%s: %+v %q", name, res, errText(res))
		}
	}
	// The full address form is refused by the daemon too.
	res := call(t, a, "agentd_team_send", map[string]any{"to": "team:acme/#backend", "body": "hi"}, nil)
	if !res.IsError || !strings.Contains(errText(res), "not joined to a team") {
		t.Errorf("full address: %q", errText(res))
	}
}
