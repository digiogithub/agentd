package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

func rekey(t *testing.T, c *client.Client, action string, force bool) (*proto.RelayRekeyInfo, error) {
	t.Helper()
	res, err := c.Relay(proto.RelayArgs{Action: action, Force: force})
	return res.Rekey, err
}

// TestRelayRekeyKeepsTeam rotates the host key of a daemon that is the only
// admin of a team on the real hub: prepare, the roster lists the next key,
// commit (refused before that), the team relinks with the new key, the old
// key is removed from the roster.
func TestRelayRekeyKeepsTeam(t *testing.T) {
	link := startRealHub(t)
	e := startChannelDaemon(t)
	c := e.dial(t)
	if res, err := c.TeamJoinLink(proto.TeamJoinLinkArgs{Link: link, User: "ana", Display: "Ana"}); err != nil || res.State != proto.TeamPending {
		t.Fatalf("join %+v %v", res, err)
	}
	waitTeam(t, c, "pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	oldKey := hostKeyOf(t, e)
	admin := testDeviceKey(t, "ana-desktop")
	member := func(hosts ...string) team.Member {
		m := team.Member{User: "ana", Display: "Ana", Role: team.RoleAdmin,
			Devices: []team.Device{deviceEntry(t, admin, "ana-desktop", true)}}
		for _, h := range hosts {
			m.Hosts = append(m.Hosts, team.Host{Key: h, Label: "box"})
		}
		return m
	}
	g := signRoster(t, admin, team.RosterBody{Team: "acme", Version: 1, Name: "Acme", Members: []team.Member{member(oldKey)}}, team.GenesisPrev)
	if _, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g), Body: g.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, c, "online v1", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 1 })

	// Nothing prepared: commit refused, cancel is a no-op.
	if _, err := rekey(t, c, proto.RelayRekeyCommit, false); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("commit without a prepared key: %v", err)
	}
	if k, err := rekey(t, c, proto.RelayRekeyCancel, false); err != nil || k.NextHostKey != "" {
		t.Fatalf("cancel with nothing prepared: %+v %v", k, err)
	}

	k, err := rekey(t, c, proto.RelayRekeyPrepare, false)
	if err != nil || k.NextHostKey == "" || k.HostKey != oldKey || len(k.Teams) != 1 || k.Teams[0].NextListed {
		t.Fatalf("prepare %+v %v", k, err)
	}
	next := k.NextHostKey
	if again, _ := rekey(t, c, proto.RelayRekeyPrepare, false); again.NextHostKey != next {
		t.Fatalf("prepare is not idempotent: %s then %s", next, again.NextHostKey)
	}
	if st := waitTeam(t, c, "next key in status", func(s proto.TeamStatus) bool { return s.NextHostKey == next }); st.HostKey != oldKey {
		t.Fatalf("status %+v", st)
	}
	// The roster does not list it yet: commit refused without force.
	if _, err := rekey(t, c, proto.RelayRekeyCommit, false); client.ErrorCode(err) != proto.CodeConflict {
		t.Fatalf("commit before the roster lists the key: %v", err)
	}

	// The admin app adds the next key while the current one still links.
	u2 := signRoster(t, admin, team.RosterBody{Team: "acme", Version: 2, Name: "Acme", Members: []team.Member{member(oldKey, next)}}, hashOf(t, g))
	if _, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(u2), Body: u2.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, c, "v2", func(s proto.TeamStatus) bool { return s.RosterVersion == 2 })
	if k, _ := rekey(t, c, proto.RelayRekeyStatus, false); !k.Teams[0].NextListed {
		t.Fatalf("status after v2 %+v", k)
	}

	k, err = rekey(t, c, proto.RelayRekeyCommit, false)
	if err != nil || !k.Committed || k.HostKey != next || k.NextHostKey != "" || !k.PrevKept || !k.Teams[0].PrevListed {
		t.Fatalf("commit %+v %v", k, err)
	}
	if hostKeyOf(t, e) != next {
		t.Fatal("host_key.json not swapped")
	}
	b, err := os.ReadFile(filepath.Join(e.srv.RelayDir, "host_key.prev.json"))
	var prev relaywire.HostKey
	if err != nil || json.Unmarshal(b, &prev) != nil || team.EncodeB64(prev.DH.Public) != oldKey {
		t.Fatalf("previous key not kept: %v", err)
	}
	st := waitTeam(t, c, "online with the new key", func(s proto.TeamStatus) bool {
		return s.State == proto.TeamOnline && s.HostKey == next && s.Role == team.RoleAdmin
	})
	if st.NextHostKey != "" {
		t.Fatalf("status after commit %+v", st)
	}

	// The roster drops the previous key, proposed through the new link.
	u3 := signRoster(t, admin, team.RosterBody{Team: "acme", Version: 3, Name: "Acme", Members: []team.Member{member(next)}}, hashOf(t, u2))
	if _, err := c.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(u3), Body: u3.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, c, "v3 online", func(s proto.TeamStatus) bool { return s.RosterVersion == 3 && s.State == proto.TeamOnline })
	if k, _ := rekey(t, c, proto.RelayRekeyStatus, false); k.Teams[0].PrevListed {
		t.Fatalf("previous key still listed %+v", k)
	}
}
