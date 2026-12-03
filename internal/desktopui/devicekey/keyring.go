package devicekey

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"os"
	"sync"

	"github.com/zalando/go-keyring"

	"github.com/digiogithub/agentd/internal/team"
)

// Keychain entry: one key per install.
const (
	KeyringService = "agentd-desktop"
	KeyringAccount = "team-device-key"
)

// Backend kinds reported by Located.
const (
	BackendKeychain = "keychain"
	BackendFile     = "file"
)

// Located is implemented by stores that know where the key lives, so the UI
// can say so. Reason is empty unless the store is a fallback.
type Located interface {
	Backend() (kind, reason string)
}

// Keyring stores the key (the same PKCS#8 PEM the file store writes) in the
// OS keychain: Secret Service on Linux, Keychain on macOS, Credential Manager
// on Windows.
type Keyring struct{ mu sync.Mutex }

// NewKeyring returns the keychain store.
func NewKeyring() *Keyring { return &Keyring{} }

// Backend implements Located.
func (*Keyring) Backend() (string, string) { return BackendKeychain, "" }

// Load implements Store.
func (k *Keyring) Load() (*ecdsa.PrivateKey, Info, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.load()
}

func (k *Keyring) load() (*ecdsa.PrivateKey, Info, error) {
	s, err := keyring.Get(KeyringService, KeyringAccount)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil, Info{}, ErrNoKey
	}
	if err != nil {
		return nil, Info{}, fmt.Errorf("devicekey: keychain read: %w", err)
	}
	return parsePEM([]byte(s))
}

// Create implements Store.
func (k *Keyring) Create(name string) (*ecdsa.PrivateKey, Info, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if _, _, err := k.load(); err == nil {
		return nil, Info{}, errors.New("devicekey: a device key already exists")
	} else if !errors.Is(err, ErrNoKey) {
		return nil, Info{}, err
	}
	key, err := team.GenerateDeviceKey()
	if err != nil {
		return nil, Info{}, err
	}
	raw, err := encodePEM(key)
	if err != nil {
		return nil, Info{}, err
	}
	if err := keyring.Set(KeyringService, KeyringAccount, string(raw)); err != nil {
		return nil, Info{}, fmt.Errorf("devicekey: keychain write: %w", err)
	}
	info, err := infoOf(key, name)
	return key, info, err
}

// importPEM stores raw (already validated) when the keychain has no key, then
// reads it back and compares.
func (k *Keyring) importPEM(raw []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if err := keyring.Set(KeyringService, KeyringAccount, string(raw)); err != nil {
		return err
	}
	got, err := keyring.Get(KeyringService, KeyringAccount)
	if err != nil || got != string(raw) {
		return errors.New("devicekey: keychain read-back mismatch")
	}
	return nil
}

// fileFallback is the File store plus the reason the keychain was not used.
type fileFallback struct {
	*File
	reason string
}

// Backend implements Located.
func (f fileFallback) Backend() (string, string) { return BackendFile, f.reason }

// Default picks the store for this computer: the OS keychain when it answers,
// else the file store in dir (Backend() says which and why). With a keychain,
// a key file left by older versions is moved into it once: written, read back
// and compared, and only then removed. When the keychain already holds a key
// the file is left alone.
func Default(dir string) Store {
	if _, err := keyring.Get(KeyringService, KeyringAccount); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return fileFallback{File: NewFile(dir), reason: "no hay llavero del sistema disponible"}
	}
	kr := NewKeyring()
	migrate(kr, NewFile(dir))
	return kr
}

// migrate moves the key file into the keychain. Best effort: any failure
// leaves the file in place (still the only copy).
func migrate(kr *Keyring, f *File) {
	if _, _, err := kr.Load(); !errors.Is(err, ErrNoKey) {
		return // keychain has a key (or is unreadable): keep the file
	}
	raw, err := os.ReadFile(f.path())
	if err != nil {
		return
	}
	if _, _, err := parsePEM(raw); err != nil {
		return // never move something that is not a valid key
	}
	if err := kr.importPEM(raw); err != nil {
		return
	}
	_ = os.Remove(f.path())
}
