package hub

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

// Invite codes are the Noise IKpsk2 pre-shared key, so the hub must recover
// them to answer a pairing: a salted hash is not enough. They are stored
// sealed with AES-256-GCM under a key derived from the hub's X25519 private
// key (host_key.json), with the invite id as additional data, so hub.db alone
// (a backup, a copy) does not reveal live codes.

const sealInfo = "agentd-hub invite code v1"

func sealKey(dhPriv []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, dhPriv, nil, sealInfo, 32)
}

func sealCode(dhPriv []byte, id string, code []byte) ([]byte, error) {
	k, err := sealKey(dhPriv)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return g.Seal(nonce, nonce, code, []byte(id)), nil
}

func openCode(dhPriv []byte, id string, sealed []byte) ([]byte, error) {
	k, err := sealKey(dhPriv)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	if len(sealed) < g.NonceSize() {
		return nil, errors.New("hub: sealed invite code too short")
	}
	return g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], []byte(id))
}
