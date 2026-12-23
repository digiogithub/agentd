package teamadmin

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/devicekey"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

func hostKey(seed byte) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = seed + byte(i)
	}
	return team.EncodeB64(b)
}

func genesis(t *testing.T) (*team.Chain, devicekey.Info, *devicekey.Memory) {
	t.Helper()
	m := devicekey.NewMemory()
	k, info, err := m.Create("test")
	if err != nil {
		t.Fatal(err)
	}
	body, err := GenesisBody("acme", "jose", "Jose", hostKey(1), "estudio", info, "portatil")
	if err != nil {
		t.Fatal(err)
	}
	n, err := Sign(k, nil, FromBody(body), time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	st := team.SignedRoster{
		RosterStatement: team.RosterStatement{Team: n.Statement.Team, Version: 1, Prev: "-", Body: n.Statement.Body, IssuedAt: n.Statement.IssuedAt},
		Signature:       team.Signature{KID: n.Statement.KID, Sig: n.Statement.Sig}}
	h, _ := team.StatementHash(st.RosterStatement)
	c, err := team.VerifyGenesis(st, n.Raw, h)
	if err != nil {
		t.Fatalf("genesis does not verify: %v", err)
	}
	return c, info, m
}

func TestGenesisAndAddMemberChain(t *testing.T) {
	c, info, store := genesis(t)
	head := c.Head()
	if err := CheckAdmin(head, info.KID); err != nil {
		t.Fatal(err)
	}
	bdev, _ := team.GenerateDeviceKey()
	spki, _ := team.MarshalPublicKey(&bdev.PublicKey)
	pm := proto.TeamPendingMember{User: "beto", Display: "Beto", HostKey: hostKey(9), HostLabel: "beto-pc"}
	pd := []proto.TeamPendingDevice{
		{User: "beto", KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: "Pixel", HW: true, Level: "strongbox"},
		{User: "otra", KID: "kzzzzzzzzzzzzzzzz", Pub: "x"},
	}
	body, err := AddMember(head, pm, pd, team.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	if len(body.Body.Members) != 2 || len(body.Body.Members[1].Devices) != 1 {
		t.Fatalf("members %+v", body.Body.Members)
	}
	k, _, _ := store.Load()
	n, err := Sign(k, head, body, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	next := team.SignedRoster{
		RosterStatement: team.RosterStatement{Team: "acme", Version: n.Statement.Version, Prev: n.Statement.Prev, Body: n.Statement.Body, IssuedAt: n.Statement.IssuedAt},
		Signature:       team.Signature{KID: n.Statement.KID, Sig: n.Statement.Sig}}
	if err := c.Accept(next, n.Raw); err != nil {
		t.Fatalf("Accept: %v", err)
	}
	// Round trip through the wire shape (team_members answer).
	res := &proto.TeamMembersResult{Team: "acme", Version: 2, Statement: n.Statement, Body: n.Body}
	got, err := ParseHead(res)
	if err != nil || got.Body.Version != 2 || got.Hash() != c.Head().Hash() {
		t.Fatalf("ParseHead %v %v", got, err)
	}
	// Add the same member again and an unknown user's device: refused.
	if _, err := AddMember(got, pm, nil, team.RoleMember); err == nil {
		t.Error("duplicate member accepted")
	}
	if _, err := AddDevice(got, proto.TeamPendingDevice{User: "nadie", KID: "x"}); err == nil {
		t.Error("device of an unknown member accepted")
	}
	// Device of beto (second one), admin flag follows the role.
	d2, _ := team.GenerateDeviceKey()
	s2, _ := team.MarshalPublicKey(&d2.PublicKey)
	b2, err := AddDevice(got, proto.TeamPendingDevice{User: "beto", KID: team.KeyID(s2), Pub: team.EncodeB64(s2), Name: "Tablet"})
	if err != nil || len(b2.Body.Members[1].Devices) != 2 || b2.Body.Members[1].Devices[1].Admin {
		t.Fatalf("AddDevice %+v %v", b2.Body.Members, err)
	}
}

func TestCheckAdminExplains(t *testing.T) {
	c, _, _ := genesis(t)
	var na *NotAdminError
	if err := CheckAdmin(c.Head(), "kqqqqqqqqqqqqqqqq"); !errors.As(err, &na) {
		t.Fatalf("unknown device: %v", err)
	}
	// A member device that is not an admin.
	d, _ := team.GenerateDeviceKey()
	spki, _ := team.MarshalPublicKey(&d.PublicKey)
	body, _ := AddMember(c.Head(), proto.TeamPendingMember{User: "ana", HostKey: hostKey(7)},
		[]proto.TeamPendingDevice{{User: "ana", KID: team.KeyID(spki), Pub: team.EncodeB64(spki)}}, team.RoleMember)
	r := &team.Roster{Statement: c.Head().Statement, Body: body.Body}
	if err := CheckAdmin(r, team.KeyID(spki)); !errors.As(err, &na) || na.KID != team.KeyID(spki) {
		t.Fatalf("member device: %v", err)
	}
}

func TestGenesisNeedsHostKey(t *testing.T) {
	if _, err := GenesisBody("acme", "jose", "J", "", "", devicekey.Info{}, "x"); !errors.Is(err, ErrNoHost) {
		t.Fatalf("err %v", err)
	}
}

func TestSignRefusesWrongVersion(t *testing.T) {
	c, _, store := genesis(t)
	k, _, _ := store.Load()
	b := c.Head().Body
	b.Version = 5
	if _, err := Sign(k, c.Head(), FromBody(b), time.Now()); err == nil {
		t.Error("version gap signed")
	}
	if _, err := Sign(k, nil, FromBody(b), time.Now()); err == nil {
		t.Error("genesis with version 5 signed")
	}
}

func TestParseHeadRejectsTamperedBody(t *testing.T) {
	c, _, _ := genesis(t)
	h := c.Head()
	res := &proto.TeamMembersResult{Statement: proto.TeamRosterStatement{Team: h.Statement.Team, Version: 1, Prev: "-", Body: h.Statement.Body,
		IssuedAt: h.Statement.IssuedAt, KID: h.Statement.KID, Sig: h.Statement.Sig}, Body: team.EncodeB64(append([]byte(" "), h.Raw...))}
	if _, err := ParseHead(res); !errors.Is(err, team.ErrBodyMismatch) {
		t.Fatalf("err %v", err)
	}
}

// A head body written by a newer build carries fields this one does not know
// (top level, member, device): version+1 must keep them, byte for byte.
func TestPatchKeepsUnknownFields(t *testing.T) {
	_, info, _ := genesis(t)
	raw := []byte(`{"team":"acme","version":3,"name":"acme","future_top":{"a":[1,2]},"members":[` +
		`{"user":"jose","display":"Jose","role":"admin","future_member":"x","hosts":[{"key":"` + hostKey(1) + `","label":"estudio"}],` +
		`"devices":[{"kid":"` + info.KID + `","pub":"` + info.Pub() + `","name":"p","level":"software","admin":true,"future_dev":7}]}],"policy":{}}`)
	body, err := team.ParseRosterBody(raw)
	if err != nil {
		t.Fatal(err)
	}
	head := &team.Roster{Raw: raw, Body: body}

	pm := proto.TeamPendingMember{User: "beto", Display: "Beto", HostKey: hostKey(9), HostLabel: "beto-pc"}
	u, err := AddMember(head, pm, nil, team.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"future_top":{"a":[1,2]}`, `"future_member":"x"`, `"future_dev":7`, `"version":4`, `"user":"beto"`} {
		if !strings.Contains(string(u.Raw), want) {
			t.Errorf("AddMember lost %s in %s", want, u.Raw)
		}
	}
	if u.Body.Version != 4 || len(u.Body.Members) != 2 {
		t.Fatalf("body %+v", u.Body)
	}

	d2, _ := team.GenerateDeviceKey()
	s2, _ := team.MarshalPublicKey(&d2.PublicKey)
	u2, err := AddDevice(head, proto.TeamPendingDevice{User: "jose", KID: team.KeyID(s2), Pub: team.EncodeB64(s2), Name: "Tablet"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"future_top":{"a":[1,2]}`, `"future_member":"x"`, `"future_dev":7`, `"version":4`, `"name":"Tablet"`} {
		if !strings.Contains(string(u2.Raw), want) {
			t.Errorf("AddDevice lost %s in %s", want, u2.Raw)
		}
	}
	if n := len(u2.Body.Members[0].Devices); n != 2 {
		t.Errorf("devices %d", n)
	}
}

func TestGenesisHasGeneralAndChannelsChain(t *testing.T) {
	c, info, m := genesis(t)
	head := c.Head()
	if len(head.Body.Channels) != 1 || head.Body.Channels[0].Name != "general" || head.Body.Channels[0].Members[0] != "*" {
		t.Fatalf("channels %+v", head.Body.Channels)
	}
	k, _, _ := m.Load()
	_ = info
	u, err := AddChannel(head, "ops")
	if err != nil {
		t.Fatal(err)
	}
	if u.Body.Version != 2 || len(u.Body.Channels) != 2 || u.Body.Channels[1].Name != "ops" {
		t.Fatalf("body %+v", u.Body)
	}
	n, err := Sign(k, head, u, time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	st := team.SignedRoster{
		RosterStatement: team.RosterStatement{Team: n.Statement.Team, Version: 2, Prev: n.Statement.Prev, Body: n.Statement.Body, IssuedAt: n.Statement.IssuedAt},
		Signature:       team.Signature{KID: n.Statement.KID, Sig: n.Statement.Sig}}
	if err := c.Accept(st, n.Raw); err != nil {
		t.Fatalf("Accept: %v", err)
	}
	for _, bad := range []string{"general", "Bad Name", "", "x/y"} {
		if _, err := AddChannel(c.Head(), bad); err == nil {
			t.Errorf("AddChannel(%q) accepted", bad)
		}
	}
	r, err := RemoveChannel(c.Head(), "ops")
	if err != nil || len(r.Body.Channels) != 1 || r.Body.Version != 3 {
		t.Fatalf("remove: %v %+v", err, r.Body)
	}
	if _, err := RemoveChannel(c.Head(), "nope"); err == nil {
		t.Error("removed a missing channel")
	}
}

func accept(t *testing.T, c *team.Chain, k *devicekey.Memory, u Update) {
	t.Helper()
	priv, _, _ := k.Load()
	n, err := Sign(priv, c.Head(), u, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	next := team.SignedRoster{
		RosterStatement: team.RosterStatement{Team: n.Statement.Team, Version: n.Statement.Version, Prev: n.Statement.Prev, Body: n.Statement.Body, IssuedAt: n.Statement.IssuedAt},
		Signature:       team.Signature{KID: n.Statement.KID, Sig: n.Statement.Sig}}
	if err := c.Accept(next, n.Raw); err != nil {
		t.Fatalf("Accept: %v", err)
	}
}

// TestAddMemberLikeMobile: since = N+1, display defaults to the user, areas
// kept, and a pending device whose kid is not its key is refused.
func TestAddMemberLikeMobile(t *testing.T) {
	c, _, store := genesis(t)
	head := c.Head()
	u, err := AddMember(head, proto.TeamPendingMember{User: "beto", HostKey: hostKey(9), HostLabel: "beto-pc"}, nil, team.RoleMember, "db", "infra/*")
	if err != nil {
		t.Fatal(err)
	}
	m, _ := u.Body.MemberByUser("beto")
	if m.Since != 2 || m.Display != "beto" || len(m.Areas) != 2 {
		t.Fatalf("member %+v", m)
	}
	if !strings.Contains(string(u.Raw), `"since":2`) {
		t.Fatalf("raw lacks since: %s", u.Raw)
	}
	accept(t, c, store, u)
	d, _ := team.GenerateDeviceKey()
	spki, _ := team.MarshalPublicKey(&d.PublicKey)
	if _, err := AddMember(c.Head(), proto.TeamPendingMember{User: "carla", HostKey: hostKey(20)},
		[]proto.TeamPendingDevice{{User: "carla", KID: "kwrongwrongwrong1", Pub: team.EncodeB64(spki)}}, team.RoleMember); err == nil {
		t.Fatal("device with a kid that is not its key accepted")
	}
	if _, err := AddDevice(c.Head(), proto.TeamPendingDevice{User: "beto", KID: "kwrongwrongwrong1", Pub: team.EncodeB64(spki)}); err == nil {
		t.Fatal("AddDevice: kid not checked")
	}
}

// TestKeyStateAndPromote: the reasons of each key state, and an admin
// device promoting a non-admin device of an admin member (what the mobile
// app approves) so it can sign the next roster.
func TestKeyStateAndPromote(t *testing.T) {
	c, info, store := genesis(t)
	// A second device of jose, approved without admin (as the mobile does).
	d, _ := team.GenerateDeviceKey()
	spki, _ := team.MarshalPublicKey(&d.PublicKey)
	kid := team.KeyID(spki)
	pend := &proto.TeamPendingResult{Devices: []proto.TeamPendingDevice{{User: "jose", KID: kid, Pub: team.EncodeB64(spki), Name: "desk"}}}
	for _, tc := range []struct{ kid, want, text string }{
		{"", KeyNone, "Registrar este equipo"},
		{info.KID, KeyAdmin, ""},
		{kid, KeyPending, "pendiente"},
		{"kqqqqqqqqqqqqqqqq", KeyUnlisted, "Registrar este equipo"},
	} {
		if got := KeyState(c.Head(), tc.kid, pend); got != tc.want {
			t.Errorf("%q: state %s, want %s", tc.kid, got, tc.want)
		}
		err := CheckAdminPending(c.Head(), tc.kid, pend)
		if (tc.text == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tc.text)) {
			t.Errorf("%q: %v", tc.kid, err)
		}
	}
	u, err := AddDevice(c.Head(), pend.Devices[0])
	if err != nil {
		t.Fatal(err)
	}
	for i := range u.Body.Members[0].Devices {
		if u.Body.Members[0].Devices[i].KID == kid && !u.Body.Members[0].Devices[i].Admin {
			t.Fatal("AddDevice of an admin member should be admin on the desktop")
		}
	}
	// Build the mobile's non-admin approval by hand and accept it.
	mob, err := patch(c.Head(), func(ob rawObj) error {
		b := c.Head().Body
		b.Members[0].Devices = append(b.Members[0].Devices, team.Device{KID: kid, Pub: team.EncodeB64(spki), Name: "desk"})
		mr, err := jsonMembers(b.Members)
		ob["members"] = mr
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	accept(t, c, store, mob)
	if got := KeyState(c.Head(), kid, nil); got != KeyMember {
		t.Fatalf("state %s", got)
	}
	if err := CheckAdmin(c.Head(), kid); err == nil || !strings.Contains(err.Error(), "Hacer administrador") {
		t.Fatalf("member reason %v", err)
	}
	p, err := PromoteDevice(c.Head(), kid)
	if err != nil {
		t.Fatal(err)
	}
	accept(t, c, store, p)
	if KeyState(c.Head(), kid, nil) != KeyAdmin {
		t.Fatal("not promoted")
	}
	if _, err := PromoteDevice(c.Head(), kid); err == nil {
		t.Fatal("promoting an admin device twice")
	}
}

func jsonMembers(ms []team.Member) ([]byte, error) { return json.Marshal(ms) }

// TestAddAndRemoveHost: a host key rotation adds the next key under the
// member (the chain accepts it), then removes the previous one; duplicates,
// bad keys and the last host are refused; unknown host fields are kept.
func TestAddAndRemoveHost(t *testing.T) {
	c, _, store := genesis(t)
	if _, err := AddHost(c.Head(), "jose", hostKey(1), "estudio"); err == nil {
		t.Fatal("a key already in the roster accepted")
	}
	if _, err := AddHost(c.Head(), "jose", "nope", "estudio"); err == nil {
		t.Fatal("a bad key accepted")
	}
	if _, err := AddHost(c.Head(), "nadie", hostKey(5), "x"); err == nil {
		t.Fatal("an unknown member accepted")
	}
	if _, err := RemoveHost(c.Head(), "jose", hostKey(1)); err == nil {
		t.Fatal("the last host removed")
	}
	u, err := AddHost(c.Head(), "jose", hostKey(5), "estudio")
	if err != nil {
		t.Fatal(err)
	}
	accept(t, c, store, u)
	m, _ := c.Head().Body.MemberByUser("jose")
	if len(m.Hosts) != 2 || m.Hosts[1].Key != hostKey(5) {
		t.Fatalf("hosts %+v", m.Hosts)
	}
	if owner, ok := c.Head().Body.MemberByHostKey(hostKey(5)); !ok || owner.User != "jose" {
		t.Fatal("next key not resolved to the member")
	}
	if _, err := RemoveHost(c.Head(), "jose", hostKey(9)); err == nil {
		t.Fatal("a key of nobody removed")
	}
	u, err = RemoveHost(c.Head(), "jose", hostKey(1))
	if err != nil {
		t.Fatal(err)
	}
	accept(t, c, store, u)
	m, _ = c.Head().Body.MemberByUser("jose")
	if len(m.Hosts) != 1 || m.Hosts[0].Key != hostKey(5) {
		t.Fatalf("hosts after remove %+v", m.Hosts)
	}

	// Unknown fields of a host entry survive a rotation of another key.
	raw := strings.Replace(string(c.Head().Raw), `"label":"estudio"`, `"label":"estudio","future":1`, 1)
	head := &team.Roster{Statement: c.Head().Statement, Body: c.Head().Body, Raw: []byte(raw)}
	u, err = AddHost(head, "jose", hostKey(7), "otro")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(u.Raw), `"future":1`) {
		t.Fatalf("unknown host field dropped: %s", u.Raw)
	}
}
