package daemon

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/json"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

func groupTestKey(t *testing.T, label string) *ecdsa.PrivateKey {
	t.Helper()
	d := sha256.Sum256([]byte("agentd daemon group push test " + label))
	k, err := team.DeviceKeyFromScalar(d[:])
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func groupTestDevice(t *testing.T, k *ecdsa.PrivateKey, admin bool) team.Device {
	t.Helper()
	spki, err := team.MarshalPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return team.Device{KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: "d", Admin: admin}
}

// groupPushLink installs team acme on s: roster v1 with ana (admin), beto
// (this daemon) and cris/dora (members); group ops (approval, owner beto)
// and web (approval, owner ana).
func groupPushLink(t *testing.T, s *Server, keys map[string]*ecdsa.PrivateKey) *teamLink {
	t.Helper()
	return groupPushLinkWith(t, s, keys, nil)
}

// groupPushLinkWith is groupPushLink with a roster body tweak.
func groupPushLinkWith(t *testing.T, s *Server, keys map[string]*ecdsa.PrivateKey, mod func(*team.RosterBody)) *teamLink {
	t.Helper()
	m := func(user, role string, admin bool) team.Member {
		mm := team.Member{User: user, Role: role, Devices: []team.Device{groupTestDevice(t, keys[user], admin)},
			Hosts: []team.Host{{Key: team.EncodeB64(bytes.Repeat([]byte{user[0]}, 32)), Label: user}}}
		return mm
	}
	beto := m("beto", team.RoleMember, false)
	beto.Hosts = []team.Host{{Key: s.teamHostKey(), Label: "box"}}
	body := team.RosterBody{Team: "acme", Version: 1, Members: []team.Member{m("ana", team.RoleAdmin, true), beto,
		m("cris", team.RoleMember, false), m("dora", team.RoleMember, false)},
		Groups: []team.Group{{Name: "ops", Owners: []string{"beto"}, Join: team.JoinApproval},
			{Name: "web", Owners: []string{"ana"}, Join: team.JoinApproval}}}
	if mod != nil {
		mod(&body)
	}
	raw, _ := json.Marshal(body)
	st := team.RosterStatement{Team: "acme", Version: 1, Prev: team.GenesisPrev, Body: team.HashHex(raw), IssuedAt: team.FormatTime(time.Now())}
	sig, err := team.SignStatement(keys["ana"], st)
	if err != nil {
		t.Fatal(err)
	}
	sr := team.SignedRoster{RosterStatement: st, Signature: sig}
	h, _ := team.StatementHash(st)
	chain, err := team.VerifyGenesis(sr, raw, h)
	if err != nil {
		t.Fatal(err)
	}
	l := &teamLink{name: "acme", chain: chain, ledgerLoaded: true}
	l.refoldLocked()
	s.team.mu.Lock()
	s.team.links = map[string]*teamLink{"acme": l}
	s.team.mu.Unlock()
	return l
}

func groupJoinEntry(t *testing.T, key *ecdsa.PrivateKey, lseq uint64, user, group string) team.LedgerEntry {
	t.Helper()
	st := team.GroupStatement{Kind: team.TypeGroupJoin, Team: "acme", User: user, Seq: 1, Prev: team.GenesisPrev, Roster: 1,
		Group: group, At: team.FormatTime(time.Now())}
	sig, err := team.SignStatement(key, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.LedgerEntry{LSeq: lseq, SignedGroupStatement: team.SignedGroupStatement{GroupStatement: st, Signature: sig}}
}

func (l *teamLink) setLedger(entries ...team.LedgerEntry) {
	l.mu.Lock()
	l.ledger = entries
	l.refoldLocked()
	l.mu.Unlock()
}

// TestPushTeamGroupRequest: a join request entering pending pushes
// team_group_request (ids only) to an approver, never to a non-approver;
// data tokens get a resolved push on approval and when a roster change
// leaves the request no longer pending.
func TestPushTeamGroupRequest(t *testing.T) {
	f := newFakeFCM(t)
	s := pushServer(t, f, func(c *config.PushConfig) { c.On = append(c.On, proto.PushTeamGroupRequest) })
	if _, err := s.pushRegister(humanCaller, proto.PushRegisterArgs{Token: "DATA", Platform: "android", Name: "p", HostRef: "r", Mode: "data"}); err != nil {
		t.Fatal(err)
	}
	register(t, s, "NOTIF")
	keys := map[string]*ecdsa.PrivateKey{}
	for _, u := range []string{"ana", "beto", "cris", "dora"} {
		keys[u] = groupTestKey(t, u)
	}
	l := groupPushLink(t, s, keys)

	// cris asks to join web (owner ana): beto is not an approver, no push.
	l.setLedger(groupJoinEntry(t, keys["cris"], 1, "cris", "web"))
	s.bus.publish(proto.EvTeamGroup, "", "", "", proto.TeamGroupEventData{Team: "acme", LSeq: 1, Type: proto.TeamGroupJoin,
		Group: "web", User: "cris", State: proto.TeamGroupStatePending})
	time.Sleep(150 * time.Millisecond)
	if f.count() != 0 {
		t.Fatalf("pushed to a non-approver: %d", f.count())
	}

	// cris asks to join ops (owner beto): both tokens get it.
	crisOps := groupJoinEntry(t, keys["cris"], 2, "cris", "ops")
	crisOps.Seq, crisOps.Prev = 2, l.ledger[0].Hash()
	crisOps.SignedGroupStatement.Signature, _ = team.SignStatement(keys["cris"], crisOps.GroupStatement)
	l.setLedger(l.ledger[0], crisOps)
	s.bus.publish(proto.EvTeamGroup, "", "", "", proto.TeamGroupEventData{Team: "acme", LSeq: 2, Type: proto.TeamGroupJoin,
		Group: "ops", User: "cris", State: proto.TeamGroupStatePending})
	ms := f.wait(t, 2)
	bt := byToken(ms)
	if len(bt["NOTIF"]) != 1 || len(bt["DATA"]) != 1 {
		t.Fatalf("messages %v", ms)
	}
	n := bt["NOTIF"][0]
	nd := n["data"].(map[string]any)
	if nd["reason"] != proto.PushTeamGroupRequest || nd["team"] != "acme" || nd["group"] != "ops" || nd["user"] != "cris" ||
		nd["v"] != "1" || nd["host"] != "hst" || nd["host_ref"] != "ref1" || nd["session"] != nil {
		t.Fatalf("data %v", nd)
	}
	if notif := n["notification"].(map[string]any); notif["title"] != "Solicitud para unirse a un grupo" || notif["body"] != "hst · acme" {
		t.Fatalf("notification %v", notif)
	}
	dd := bt["DATA"][0]["data"].(map[string]any)
	if dd["tag"] != "hst/team/acme/group/ops/cris/team_group_request" {
		t.Fatalf("data-mode %v", dd)
	}

	// Approved: the data token gets resolved.
	s.bus.publish(proto.EvTeamGroup, "", "", "", proto.TeamGroupEventData{Team: "acme", LSeq: 3, Type: proto.TeamGroupApprove,
		Group: "ops", User: "beto", Member: "cris", State: proto.TeamGroupStateApproved})
	ms = f.wait(t, 3)
	rd := ms[2]["data"].(map[string]any)
	if ms[2]["token"] != "DATA" || rd["reason"] != proto.PushResolved || rd["resolves"] != proto.PushTeamGroupRequest ||
		rd["group"] != "ops" || rd["user"] != "cris" || rd["tag"] != "hst/team/acme/group/ops/cris/team_group_request" {
		t.Fatalf("resolved %v", ms[2])
	}

	// dora asks to join ops; a roster change drops the request: resolved.
	l.setLedger(l.ledger[0], crisOps, groupJoinEntry(t, keys["dora"], 3, "dora", "ops"))
	s.bus.publish(proto.EvTeamGroup, "", "", "", proto.TeamGroupEventData{Team: "acme", LSeq: 3, Type: proto.TeamGroupJoin,
		Group: "ops", User: "dora", State: proto.TeamGroupStatePending})
	f.wait(t, 5)
	l.setLedger(l.ledger[0], crisOps) // the fold no longer has dora's request
	s.bus.publish(proto.EvTeamRoster, "", "", "", proto.TeamEventData{Team: "acme", Version: 2})
	ms = f.wait(t, 6)
	time.Sleep(100 * time.Millisecond)
	if f.count() != 6 {
		t.Fatalf("messages = %d, want 6", f.count())
	}
	if rd := ms[5]["data"].(map[string]any); ms[5]["token"] != "DATA" || rd["resolves"] != proto.PushTeamGroupRequest || rd["user"] != "dora" {
		t.Fatalf("roster resolved %v", ms[5])
	}
}
