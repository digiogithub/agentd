package config

import "testing"

func TestPushTeamLeaseReason(t *testing.T) {
	for _, r := range DefaultPushOn {
		if r == "team_lease" {
			t.Fatal("team_lease must not be a default push reason")
		}
	}
	p := PushConfig{On: []string{"question", "team_lease"}}
	p.applyDefaults()
	if err := p.validate(); err != nil {
		t.Fatal(err)
	}
}
