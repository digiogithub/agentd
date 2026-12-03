package team

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"testing"
)

func TestKeyRoundTripAndKID(t *testing.T) {
	k, err := GenerateDeviceKey()
	if err != nil {
		t.Fatal(err)
	}
	spki := spkiOf(t, k)
	pub, err := ParsePublicKey(spki)
	if err != nil || !pub.Equal(&k.PublicKey) {
		t.Fatalf("parse: %v", err)
	}
	kid := KeyID(spki)
	if !ValidKID(kid) || len(kid) != KIDLen {
		t.Fatalf("kid %q", kid)
	}
	for _, bad := range []string{"", "x" + kid[1:], kid[:16], kid + "a", "kAAAAAAAAAAAAAAAA", "k0000000000000000"} {
		if ValidKID(bad) {
			t.Errorf("ValidKID(%q) = true", bad)
		}
	}
	msg := []byte("agentd-team/1 test\n")
	sig, err := Sign(k, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := Verify(spki, msg, sig); err != nil {
		t.Fatal(err)
	}
	if err := Verify(spki, append(msg, 'x'), sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("tampered message: %v", err)
	}
	other := spkiOf(t, testKey(t, "other"))
	if err := Verify(other, msg, sig); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("other key: %v", err)
	}
	if err := Verify(spki, msg, []byte{0x30, 0x01}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("garbage sig: %v", err)
	}
}

func TestParsePublicKeyRejects(t *testing.T) {
	p384, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	der384, _ := x509.MarshalPKIXPublicKey(&p384.PublicKey)
	edPub, _, _ := ed25519.GenerateKey(rand.Reader)
	derEd, _ := x509.MarshalPKIXPublicKey(edPub)
	good := spkiOf(t, testKey(t, "a"))
	for name, b := range map[string][]byte{
		"empty":    nil,
		"garbage":  []byte("not der"),
		"p384":     der384,
		"ed25519":  derEd,
		"trailing": append(append([]byte(nil), good...), 0),
		"truncate": good[:len(good)-1],
	} {
		if _, err := ParsePublicKey(b); !errors.Is(err, ErrBadKey) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := MarshalPublicKey(&p384.PublicKey); !errors.Is(err, ErrBadKey) {
		t.Errorf("marshal p384: %v", err)
	}
	if _, err := Sign(p384, []byte("x")); !errors.Is(err, ErrBadKey) {
		t.Errorf("sign p384: %v", err)
	}
}

func TestB64Strict(t *testing.T) {
	if _, err := DecodeB64("AA=="); err == nil {
		t.Error("padding accepted")
	}
	if _, err := DecodeB64("AB"); err == nil {
		t.Error("non-zero trailing bits accepted")
	}
	if b, err := DecodeB64(EncodeB64([]byte{0xfb, 0xff})); err != nil || len(b) != 2 {
		t.Errorf("round trip: %v", err)
	}
}

func TestTextHash(t *testing.T) {
	if TextHash("") != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatal("empty hash")
	}
	if OptionsHash(nil) != TextHash("") || OptionsHash([]string{"a", "b"}) != TextHash("a\nb") {
		t.Fatal("options hash")
	}
}
