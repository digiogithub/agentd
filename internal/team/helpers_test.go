package team

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/json"
	"testing"
)

// testKey derives a stable P-256 key from a label (scalar = SHA-256 of it).
func testKey(t testing.TB, label string) *ecdsa.PrivateKey {
	t.Helper()
	d := sha256.Sum256([]byte("agentd-team test key " + label))
	k, err := DeviceKeyFromScalar(d[:])
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func spkiOf(t testing.TB, k *ecdsa.PrivateKey) []byte {
	t.Helper()
	b, err := MarshalPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func deviceOf(t testing.TB, k *ecdsa.PrivateKey, name string, admin bool) Device {
	spki := spkiOf(t, k)
	return Device{KID: KeyID(spki), Pub: EncodeB64(spki), Name: name, HW: true, Level: LevelTEE, Admin: admin}
}

// signDet signs st deterministically (RFC 6979) so the vector file is stable.
func signDet(t testing.TB, k *ecdsa.PrivateKey, st Statement) Signature {
	t.Helper()
	b, err := st.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	sig, err := k.Sign(nil, sum[:], crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	return Signature{KID: KeyID(spkiOf(t, k)), Sig: EncodeB64(sig)}
}

func hostKey(seed byte) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = seed
	}
	return EncodeB64(b)
}

func marshalBody(t testing.TB, b RosterBody) []byte {
	t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// fixture is a two-person team: ana (admin, device admin) and beto (member).
type fixture struct {
	ana, anaPhone, beto, eve *ecdsa.PrivateKey
}

func newFixture(t testing.TB) fixture {
	return fixture{ana: testKey(t, "ana-desktop"), anaPhone: testKey(t, "ana-phone"),
		beto: testKey(t, "beto-phone"), eve: testKey(t, "eve")}
}

func (f fixture) body(t testing.TB, version uint64, withBeto bool) RosterBody {
	b := RosterBody{Team: "acme", Version: version, Name: "Acme backend",
		Members: []Member{{User: "ana", Display: "Ana", Role: RoleAdmin,
			Hosts:   []Host{{Key: hostKey(1), Label: "ana-laptop"}},
			Devices: []Device{deviceOf(t, f.ana, "desktop", true)},
			Areas:   []string{"infra/*"}}},
		Channels:  []Channel{{Name: "backend", Members: []string{"*"}, Post: []string{"*"}}},
		Resources: []Resource{{ID: "staging-db", Kind: "database", Mode: ModeExclusive, MaxLease: "2h", Stewards: []string{"ana"}}},
		Policy:    Policy{AskOutbound: AskOutboundDirect, AskTTL: "24h", Retention: "30d", MaxMsgBytes: 16384},
	}
	if withBeto {
		b.Members = append(b.Members, Member{User: "beto", Role: RoleMember,
			Hosts:   []Host{{Key: hostKey(2), Label: "beto-pc"}},
			Devices: []Device{deviceOf(t, f.beto, "pixel", false)},
			Areas:   []string{"db"}})
	}
	return b
}

// signedRoster builds the statement of body (prev given) signed by k.
func signedRoster(t testing.TB, k *ecdsa.PrivateKey, raw []byte, version uint64, prev string) SignedRoster {
	st := RosterStatement{Team: "acme", Version: version, Prev: prev, Body: HashHex(raw), IssuedAt: "2026-12-02T10:00:00Z"}
	return SignedRoster{RosterStatement: st, Signature: signDet(t, k, st)}
}
