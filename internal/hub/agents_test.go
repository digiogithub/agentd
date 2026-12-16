package hub

import (
	"testing"

	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

func agentsOf(t *testing.T, mux *relaywire.Mux) []team.AgentInfo {
	t.Helper()
	var r team.AgentsResult
	if err := call(mux, team.OpAgents, team.AgentsArgs{}, &r); err != nil {
		t.Fatalf("agents: %v", err)
	}
	return r.Agents
}

func agentKeys(a []team.AgentInfo) map[string]team.AgentInfo {
	out := map[string]team.AgentInfo{}
	for _, x := range a {
		out[x.User+"/"+x.Session] = x
	}
	return out
}

func TestAgentsVisibilityAndShape(t *testing.T) {
	f := newChanFixture(t)
	join(t, f.beto, "s1", []string{"backend"}, []string{"post", "board", "direct"})
	join(t, f.beto, "s2", []string{"backend"}, []string{"post"}) // no board cap: still listed
	join(t, f.ana, "a1", []string{"ops"}, []string{"board"})
	publishOf(t, f.beto, "s1")

	adm := agentKeys(agentsOf(t, f.ana))
	if len(adm) != 3 {
		t.Fatalf("admin sees %v", adm)
	}
	s1 := adm["beto/s1"]
	if s1.Address != "team:acme/beto/s1" {
		t.Fatalf("address %q", s1.Address)
	}
	if s1.Status != "idle" || s1.UpdatedAt == "" || len(s1.Channels) != 1 || len(s1.Caps) != 4 {
		t.Fatalf("s1 = %+v", s1)
	}
	if s2 := adm["beto/s2"]; s2.Status != "" || s2.UpdatedAt != "" {
		t.Fatalf("s2 has no board row: %+v", s2)
	}
	got := agentsOf(t, f.beto)
	if len(got) != 2 {
		t.Fatalf("beto sees %v", got)
	}
	if k := agentKeys(got); k["ana/a1"].Session != "" {
		t.Fatalf("beto must not see the ops-only session: %v", k)
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].User > got[i].User || got[i-1].User == got[i].User && got[i-1].Session > got[i].Session {
			t.Fatalf("not sorted: %v", got)
		}
	}
	if k := agentKeys(agentsOf(t, f.cora)); k["ana/a1"].Session != "" || k["beto/s1"].Session == "" {
		t.Fatalf("observer: %v", k)
	}
}

func TestAgentsGroupVisibility(t *testing.T) {
	f := newGroupFixture(t)
	if _, err := groupJoin(f.mux["beto"], "b1", "backend", []string{"backend-ci"}); err != nil {
		t.Fatal(err)
	}
	if _, err := groupJoin(f.mux["beto"], "b2", "backend", []string{"backend", "general"}); err != nil {
		t.Fatal(err)
	}
	if _, err := groupJoin(f.mux["cris"], "c1", "", []string{"general"}); err != nil {
		t.Fatal(err)
	}
	cris := agentKeys(agentsOf(t, f.mux["cris"]))
	if len(cris) != 1 || cris["cris/c1"].Session == "" {
		t.Fatalf("cris (not in backend) sees %v", cris)
	}
	beto := agentKeys(agentsOf(t, f.mux["beto"]))
	if beto["beto/b1"].Group != "backend" || beto["cris/c1"].Session == "" {
		t.Fatalf("beto sees %v", beto)
	}
	if ana := agentKeys(agentsOf(t, f.mux["ana"])); len(ana) != 3 {
		t.Fatalf("admin sees the whole team: %v", ana)
	}
}
