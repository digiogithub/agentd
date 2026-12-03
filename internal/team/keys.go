// Package team is the pure core of team channels (design
// docs/design/team-channels.md): ES256 device keys and key ids, the signed
// statements (roster, review, confirm, force_release) and the ask hash, the
// roster body and its admin-signed chain, team addresses and the wire types of
// the member daemon ⇄ agentd-hub protocol. It does no I/O; shared by the hub,
// the daemon, the CLI and the desktop, and pinned for the Dart client by
// testdata/statements.json.
package team

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// B64 is the base64 flavour of the team protocol: URL safe, no padding,
// strict (non-zero trailing bits are refused, so one value has one encoding).
var B64 = base64.RawURLEncoding.Strict()

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// KIDLen is the length of a key id ("k" + 16 base32 characters).
const KIDLen = 17

// Key and signature errors.
var (
	ErrBadKey       = errors.New("team: not a P-256 SPKI public key")
	ErrBadSignature = errors.New("team: signature does not verify")
	ErrUnknownKID   = errors.New("team: unknown key id")
)

// EncodeB64 encodes b with B64.
func EncodeB64(b []byte) string { return B64.EncodeToString(b) }

// DecodeB64 decodes a B64 string.
func DecodeB64(s string) ([]byte, error) { return B64.DecodeString(s) }

// GenerateDeviceKey makes a new ES256 device key. Device private keys exist in
// Go only for tests and the desktop's keychain-held key; this package never
// stores them.
func GenerateDeviceKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// DeviceKeyFromScalar rebuilds a P-256 private key from its 32-byte big-endian
// scalar (keychain storage, test vectors).
func DeviceKeyFromScalar(d []byte) (*ecdsa.PrivateKey, error) {
	return ecdsa.ParseRawPrivateKey(elliptic.P256(), d)
}

// MarshalPublicKey returns the SPKI DER of a P-256 public key.
func MarshalPublicKey(pub *ecdsa.PublicKey) ([]byte, error) {
	if pub == nil || pub.Curve != elliptic.P256() {
		return nil, ErrBadKey
	}
	return x509.MarshalPKIXPublicKey(pub)
}

// ParsePublicKey parses an SPKI DER public key. Only P-256 keys in canonical
// DER (the bytes MarshalPublicKey would produce) are accepted, so one key has
// exactly one key id.
func ParsePublicKey(spki []byte) (*ecdsa.PublicKey, error) {
	k, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadKey, err)
	}
	pub, ok := k.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		return nil, ErrBadKey
	}
	again, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil || !bytes.Equal(again, spki) {
		return nil, fmt.Errorf("%w: non-canonical DER", ErrBadKey)
	}
	return pub, nil
}

// KeyID is the id of a device key: "k" + the first 16 characters of the
// lowercase, unpadded base32 of SHA-256(SPKI DER).
func KeyID(spki []byte) string {
	sum := sha256.Sum256(spki)
	return "k" + strings.ToLower(b32.EncodeToString(sum[:]))[:KIDLen-1]
}

// ValidKID reports whether s has the shape of a key id.
func ValidKID(s string) bool {
	if len(s) != KIDLen || s[0] != 'k' {
		return false
	}
	for _, r := range s[1:] {
		if !(r >= 'a' && r <= 'z' || r >= '2' && r <= '7') {
			return false
		}
	}
	return true
}

// Sign returns the ES256 signature (ASN.1 DER) of statement bytes. The
// signature is randomized; verifiers must not expect a given value.
func Sign(priv *ecdsa.PrivateKey, statement []byte) ([]byte, error) {
	if priv == nil || priv.Curve != elliptic.P256() {
		return nil, ErrBadKey
	}
	sum := sha256.Sum256(statement)
	return ecdsa.SignASN1(rand.Reader, priv, sum[:])
}

// Verify checks an ES256 DER signature of statement bytes against an SPKI DER
// public key.
func Verify(pubSPKI, statement, derSig []byte) error {
	pub, err := ParsePublicKey(pubSPKI)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(statement)
	if !ecdsa.VerifyASN1(pub, sum[:], derSig) {
		return ErrBadSignature
	}
	return nil
}

// HashHex is the lowercase hex SHA-256 of b.
func HashHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// TextHash is the lowercase hex SHA-256 of a text (statement text fields;
// the empty text hashes to SHA-256 of "").
func TextHash(s string) string { return HashHex([]byte(s)) }

// validHash reports whether s is a lowercase hex SHA-256.
func validHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
