package team

import (
	"errors"
	"testing"
	"time"
)

func genesis(t *testing.T, f fixture) (*Chain, SignedRoster, []byte) {
	t.Helper()
	raw := marshalBody(t, f.body(t, 1, false))
	st := signedRoster(t, f.ana, raw, 1, GenesisPrev)
	g, _ := StatementHash(st.RosterStatement)
	c, err := VerifyGenesis(st, raw, g)
	if err != nil {
		t.Fatal(err)
	}
	return c, st, raw
}

func TestRosterChain(t *testing.T) {
	f := newFixture(t)
	c, gst, graw := genesis(t, f)
	g := c.Genesis()
	if c.Head().Hash() != g || c.Head().Body.Team != "acme" {
		t.Fatal("head")
	}

	// Genesis checks.
	if _, err := VerifyGenesis(gst, graw, h64); !errors.Is(err, ErrGenesis) {
		t.Errorf("other genesis hash: %v", err)
	}
	if _, err := VerifyGenesis(gst, append([]byte(" "), graw...), g); !errors.Is(err, ErrBodyMismatch) {
		t.Errorf("modified body: %v", err)
	}
	{ // signed by beto, who is not in the genesis roster
		st := signedRoster(t, f.beto, graw, 1, GenesisPrev)
		gh, _ := StatementHash(st.RosterStatement)
		if _, err := VerifyGenesis(st, graw, gh); !errors.Is(err, ErrNotAdmin) {
			t.Errorf("foreign genesis signer: %v", err)
		}
	}

	// Version 2 adds beto, signed by ana's admin device of version 1.
	raw2 := marshalBody(t, f.body(t, 2, true))
	st2 := signedRoster(t, f.ana, raw2, 2, g)

	// Tampering, wrong signer and gaps fail and leave the head unchanged.
	if err := c.Accept(st2, append(raw2, ' ')); !errors.Is(err, ErrBodyMismatch) {
		t.Errorf("body tamper: %v", err)
	}
	bad := st2
	bad.IssuedAt = "2026-12-02T11:00:00Z"
	if err := c.Accept(bad, raw2); !errors.Is(err, ErrBadSignature) {
		t.Errorf("field tamper: %v", err)
	}
	if err := c.Accept(signedRoster(t, f.beto, raw2, 2, g), raw2); !errors.Is(err, ErrNotAdmin) {
		t.Errorf("signer only in the new version: %v", err)
	}
	if err := c.Accept(signedRoster(t, f.ana, raw2, 2, h64), raw2); !errors.Is(err, ErrRosterFork) {
		t.Errorf("wrong prev: %v", err)
	}
	raw3gap := marshalBody(t, f.body(t, 3, true))
	if err := c.Accept(signedRoster(t, f.ana, raw3gap, 3, g), raw3gap); !errors.Is(err, ErrRosterGap) {
		t.Errorf("gap: %v", err)
	}
	if err := c.Accept(signedRoster(t, f.ana, raw2, 2, g), marshalBody(t, f.body(t, 1, true))); !errors.Is(err, ErrBodyMismatch) {
		t.Errorf("body version mismatch: %v", err)
	}
	if c.Head().Statement.Version != 1 {
		t.Fatal("head moved on a failure")
	}

	if err := c.Accept(st2, raw2); err != nil {
		t.Fatal(err)
	}
	h2 := c.Head().Hash()
	if err := c.Accept(st2, raw2); !errors.Is(err, ErrRosterEqual) {
		t.Errorf("same again: %v", err)
	}
	if err := c.Accept(gst, graw); !errors.Is(err, ErrRosterOlder) {
		t.Errorf("rollback: %v", err)
	}
	// Another version 2 (fork at the head).
	other := f.body(t, 2, true)
	other.Name = "Other"
	rawF := marshalBody(t, other)
	if err := c.Accept(signedRoster(t, f.ana, rawF, 2, g), rawF); !errors.Is(err, ErrRosterFork) {
		t.Errorf("fork: %v", err)
	}
	// Version 3 signed by beto (member, non-admin device) is refused.
	raw3 := marshalBody(t, f.body(t, 3, true))
	if err := c.Accept(signedRoster(t, f.beto, raw3, 3, h2), raw3); !errors.Is(err, ErrNotAdmin) {
		t.Errorf("non-admin signer: %v", err)
	}
	if err := c.Accept(signedRoster(t, f.ana, raw3, 3, h2), raw3); err != nil {
		t.Errorf("v3: %v", err)
	}

	// Restore from a persisted head.
	r, err := RestoreChain(g, c.Head().Statement, c.Head().Raw)
	if err != nil || r.Head().Hash() != c.Head().Hash() {
		t.Fatalf("restore: %v", err)
	}
	if _, err := RestoreChain(g, c.Head().Statement, raw2); !errors.Is(err, ErrBodyMismatch) {
		t.Errorf("restore wrong body: %v", err)
	}
	if _, err := RestoreChain(g, gst, graw); err != nil {
		t.Errorf("restore genesis: %v", err)
	}
}

func TestRosterValidate(t *testing.T) {
	f := newFixture(t)
	mut := func(m func(b *RosterBody)) error {
		b := f.body(t, 1, true)
		m(&b)
		_, err := ParseRosterBody(marshalBody(t, b))
		return err
	}
	if err := mut(func(*RosterBody) {}); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(b *RosterBody){
		"team":            func(b *RosterBody) { b.Team = "A" },
		"version":         func(b *RosterBody) { b.Version = 0 },
		"no members":      func(b *RosterBody) { b.Members = nil },
		"user":            func(b *RosterBody) { b.Members[1].User = "Beto" },
		"dup user":        func(b *RosterBody) { b.Members[1].User = "ana" },
		"role":            func(b *RosterBody) { b.Members[1].Role = "owner" },
		"expires":         func(b *RosterBody) { b.Members[1].Expires = "tomorrow" },
		"host key":        func(b *RosterBody) { b.Members[1].Hosts[0].Key = "AAAA" },
		"dup host":        func(b *RosterBody) { b.Members[1].Hosts[0].Key = hostKey(1) },
		"kid mismatch":    func(b *RosterBody) { b.Members[1].Devices[0].KID = b.Members[0].Devices[0].KID },
		"dup kid":         func(b *RosterBody) { b.Members[1].Devices[0] = b.Members[0].Devices[0] },
		"bad der":         func(b *RosterBody) { b.Members[1].Devices[0].Pub = EncodeB64([]byte("junk")) },
		"level":           func(b *RosterBody) { b.Members[1].Devices[0].Level = "tpm" },
		"no admin device": func(b *RosterBody) { b.Members[0].Devices[0].Admin = false },
		"admin dev of member": func(b *RosterBody) {
			b.Members[1].Devices[0].Admin = true
		},
		"area":          func(b *RosterBody) { b.Members[1].Areas = []string{"db/"} },
		"area glob":     func(b *RosterBody) { b.Members[1].Areas = []string{"[db"} },
		"channel":       func(b *RosterBody) { b.Channels[0].Name = "#x" },
		"dup channel":   func(b *RosterBody) { b.Channels = append(b.Channels, b.Channels[0]) },
		"channel ref":   func(b *RosterBody) { b.Channels[0].Post = []string{"zoe"} },
		"resource mode": func(b *RosterBody) { b.Resources[0].Mode = "shared:0" },
		"mode leading0": func(b *RosterBody) { b.Resources[0].Mode = "shared:03" },
		"max lease":     func(b *RosterBody) { b.Resources[0].MaxLease = "0s" },
		"steward":       func(b *RosterBody) { b.Resources[0].Stewards = []string{"zoe"} },
		"dup resource":  func(b *RosterBody) { b.Resources = append(b.Resources, b.Resources[0]) },
		"ask outbound":  func(b *RosterBody) { b.Policy.AskOutbound = "always" },
		"ask ttl":       func(b *RosterBody) { b.Policy.AskTTL = "soon" },
		"retention":     func(b *RosterBody) { b.Policy.Retention = "-1h" },
		"max msg":       func(b *RosterBody) { b.Policy.MaxMsgBytes = -1 },
	}
	for name, m := range bad {
		if err := mut(m); !errors.Is(err, ErrBadRoster) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := ParseRosterBody([]byte(`{"team":"acme"} {}`)); !errors.Is(err, ErrBadRoster) {
		t.Errorf("trailing: %v", err)
	}
	if err := mut(func(b *RosterBody) { b.Resources[0].Mode = "shared:3" }); err != nil {
		t.Errorf("shared:3: %v", err)
	}
}

func TestRosterHelpers(t *testing.T) {
	f := newFixture(t)
	b := f.body(t, 1, true)
	b.Members = append(b.Members,
		Member{User: "obs", Role: RoleObserver, Devices: []Device{deviceOf(t, f.eve, "x", false)}, Areas: []string{"db"}},
		Member{User: "nodev", Role: RoleMember, Areas: []string{"*"}})
	if m, ok := b.MemberByHostKey(hostKey(2)); !ok || m.User != "beto" {
		t.Error("MemberByHostKey")
	}
	if _, ok := b.MemberByHostKey(hostKey(9)); ok {
		t.Error("unknown host key")
	}
	kid := KeyID(spkiOf(t, f.beto))
	if m, d, ok := b.DeviceByKID(kid); !ok || m.User != "beto" || d.Name != "pixel" {
		t.Error("DeviceByKID")
	}
	if m, ok := b.MemberByUser("ana"); !ok || !m.IsAdmin() || !m.CanAct() {
		t.Error("ana")
	}
	if m, _ := b.MemberByUser("obs"); m.CanAct() {
		t.Error("observer acts")
	}
	if got := b.ReviewersForArea("db", ""); len(got) != 1 || got[0] != "beto" {
		t.Errorf("db reviewers %v", got)
	}
	if got := b.ReviewersForArea("db/users", ""); len(got) != 1 || got[0] != "beto" {
		t.Errorf("db/users reviewers %v", got)
	}
	if got := b.ReviewersForArea("db", "beto"); len(got) != 0 {
		t.Errorf("excluded owner %v", got)
	}
	if got := b.ReviewersForArea("infra/k8s", ""); len(got) != 1 || got[0] != "ana" {
		t.Errorf("infra reviewers %v", got)
	}
	if got := b.ReviewersForArea("infra", ""); len(got) != 0 {
		t.Errorf("infra alone %v", got)
	}
	for _, c := range []struct {
		p, a string
		ok   bool
	}{
		{"db", "db", true}, {"db", "db/x", true}, {"db", "dbx", false}, {"infra/*", "infra/x", true},
		{"infra/*", "infra/x/y", true}, {"infra/*", "infra", false}, {"*", "anything", true},
		{"web-?", "web-1", true}, {"web-?", "web-12", false},
	} {
		if AreaMatch(c.p, c.a) != c.ok {
			t.Errorf("AreaMatch(%q,%q) != %v", c.p, c.a, c.ok)
		}
	}
	m := Member{Expires: "2026-12-02T10:00:00Z"}
	now, _ := ParseTime("2026-12-02T10:00:00Z")
	if !m.Expired(now) || m.Expired(now.Add(-time.Second)) || (&Member{}).Expired(now) {
		t.Error("Expired")
	}
	p := Policy{}
	if p.EffectiveAskOutbound() != AskOutboundDirect || p.EffectiveAskTTL() != DefaultAskTTL ||
		p.EffectiveRetention() != DefaultRetention || p.EffectiveMaxMsgBytes() != MaxMsgBytes {
		t.Error("policy defaults")
	}
	for s, want := range map[string]time.Duration{"90m": 90 * time.Minute, "30d": 720 * time.Hour, "1d12h": 36 * time.Hour} {
		if d, err := ParseDuration(s); err != nil || d != want {
			t.Errorf("ParseDuration(%q) = %v %v", s, d, err)
		}
	}
	for _, s := range []string{"", "d", "1x", "99999d", "1d1"} {
		if _, err := ParseDuration(s); err == nil {
			t.Errorf("ParseDuration(%q) accepted", s)
		}
	}
}
