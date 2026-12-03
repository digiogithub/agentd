package team

import (
	"crypto/ecdsa"
	"errors"
	"testing"
	"time"
)

func TestLeaseModes(t *testing.T) {
	ex := &Resource{ID: "db", Mode: ModeExclusive, MaxLease: "2h"}
	sh := &Resource{ID: "cache", Mode: "shared:2", MaxLease: "30m"}
	rw := &Resource{ID: "doc", Mode: ModeRW, MaxLease: "1h"}
	for _, c := range []struct {
		r        *Resource
		in, want string
		bad      bool
	}{
		{ex, "", LeaseModeExclusive, false}, {ex, "exclusive", LeaseModeExclusive, false}, {ex, "read", "", true},
		{sh, "", LeaseModeShared, false}, {sh, "shared:2", LeaseModeShared, false}, {sh, "write", "", true},
		{rw, "", LeaseWrite, false}, {rw, "read", LeaseRead, false}, {rw, "exclusive", "", true},
	} {
		got, err := EffectiveLeaseMode(c.r, c.in)
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("%s %q: %q %v", c.r.ID, c.in, got, err)
		}
	}
	if !LeaseCompatible(ModeExclusive, LeaseModeExclusive, nil) || LeaseCompatible(ModeExclusive, LeaseModeExclusive, []string{"exclusive"}) {
		t.Error("exclusive")
	}
	if !LeaseCompatible("shared:2", LeaseModeShared, []string{"shared"}) || LeaseCompatible("shared:2", LeaseModeShared, []string{"shared", "shared"}) {
		t.Error("shared")
	}
	if !LeaseCompatible(ModeRW, LeaseRead, []string{LeaseRead}) || LeaseCompatible(ModeRW, LeaseRead, []string{LeaseWrite}) ||
		LeaseCompatible(ModeRW, LeaseWrite, []string{LeaseRead}) || !LeaseCompatible(ModeRW, LeaseWrite, nil) {
		t.Error("rw")
	}
	if d, err := LeaseDuration(sh, ""); err != nil || d != 30*time.Minute {
		t.Errorf("default duration %s %v", d, err)
	}
	if _, err := LeaseDuration(sh, "31m"); err == nil {
		t.Error("duration over max_lease accepted")
	}
	if err := CheckLeasePurpose("two\nlines"); err == nil {
		t.Error("multi-line purpose accepted")
	}
	if !ValidLeaseID("l0123456789abcdef") || ValidLeaseID("l0123") {
		t.Error("lease ids")
	}
}

func TestCheckForceRelease(t *testing.T) {
	adminK, stewK, otherK := testKey(t, "admin"), testKey(t, "steward"), testKey(t, "other")
	b := &RosterBody{Team: "acme", Members: []Member{
		{User: "ana", Role: RoleAdmin, Devices: []Device{deviceOf(t, adminK, "a", true)}},
		{User: "beto", Role: RoleMember, Devices: []Device{deviceOf(t, stewK, "b", false)}},
		{User: "dora", Role: RoleMember, Devices: []Device{deviceOf(t, otherK, "d", false)}},
	}, Resources: []Resource{{ID: "db", Mode: ModeExclusive, MaxLease: "1h", Stewards: []string{"beto"}}}}
	now := time.Now().UTC().Truncate(time.Second)
	mk := func(k *ecdsa.PrivateKey, by, res string, at time.Time) SignedForceRelease {
		st := ForceReleaseStatement{Team: "acme", Resource: res, Lease: "l0123456789abcdef", By: by, At: FormatTime(at)}
		return SignedForceRelease{ForceReleaseStatement: st, Signature: signDet(t, k, st)}
	}
	ok := func(s SignedForceRelease, user string) error {
		return CheckForceRelease(s, "acme", user, "l0123456789abcdef", "db", b, now)
	}
	if err := ok(mk(stewK, "beto", "db", now), "beto"); err != nil {
		t.Fatalf("steward: %v", err)
	}
	if err := ok(mk(adminK, "ana", "db", now), "ana"); err != nil {
		t.Fatalf("admin: %v", err)
	}
	for name, err := range map[string]error{
		"non-steward":    ok(mk(otherK, "dora", "db", now), "dora"),
		"forged":         ok(mk(otherK, "beto", "db", now), "beto"),
		"other caller":   ok(mk(stewK, "beto", "db", now), "ana"),
		"stale":          ok(mk(stewK, "beto", "db", now.Add(-2*time.Hour)), "beto"),
		"future":         ok(mk(stewK, "beto", "db", now.Add(time.Hour)), "beto"),
		"other resource": CheckForceRelease(mk(stewK, "beto", "disk", now), "acme", "beto", "", "db", b, now),
	} {
		if !errors.Is(err, ErrLeaseForce) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
