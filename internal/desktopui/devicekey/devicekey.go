// Package devicekey holds this computer's team device key: the ES256 (P-256)
// key that signs roster statements, reviews and confirmations (design
// docs/design/team-channels.md §4). The Store interface lets an OS-keychain
// implementation replace the file one later. Nothing here logs, prints or
// returns key material except through Load/Create to the caller that signs.
package devicekey

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/digiogithub/agentd/internal/team"
)

// FileName is the key file inside the desktop directory.
const FileName = "team_device_key.pem"

// Storage levels (team.Level*).
const LevelSoftware = team.LevelSoftware

// ErrNoKey is returned by Load when no device key exists yet.
var ErrNoKey = errors.New("devicekey: no device key yet")

// Info describes a device key without exposing the private half.
type Info struct {
	KID     string // team.KeyID of the public key
	PubSPKI []byte // SPKI DER
	HW      bool   // hardware-backed (TEE, StrongBox, Secure Enclave)
	Level   string // strongbox | tee | se | software
	Name    string // device name given at creation (file store: not persisted)
}

// Pub is the public key as team.EncodeB64 of the SPKI DER.
func (i Info) Pub() string { return team.EncodeB64(i.PubSPKI) }

// Store keeps the device key.
type Store interface {
	// Load returns the key, or ErrNoKey.
	Load() (*ecdsa.PrivateKey, Info, error)
	// Create makes and stores a new key (error when one exists).
	Create(name string) (*ecdsa.PrivateKey, Info, error)
}

func infoOf(k *ecdsa.PrivateKey, name string) (Info, error) {
	spki, err := team.MarshalPublicKey(&k.PublicKey)
	if err != nil {
		return Info{}, err
	}
	return Info{KID: team.KeyID(spki), PubSPKI: spki, Level: LevelSoftware, Name: name}, nil
}

// File stores the key as PKCS#8 PEM, mode 0600, in Dir.
type File struct {
	Dir string
	mu  sync.Mutex
}

// NewFile returns the file store of dir (usually remote.Dir()).
func NewFile(dir string) *File { return &File{Dir: dir} }

func (f *File) path() string { return filepath.Join(f.Dir, FileName) }

// Load implements Store.
func (f *File) Load() (*ecdsa.PrivateKey, Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.load()
}

func (f *File) load() (*ecdsa.PrivateKey, Info, error) {
	raw, err := os.ReadFile(f.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil, Info{}, ErrNoKey
	}
	if err != nil {
		return nil, Info{}, fmt.Errorf("devicekey: read: %w", err)
	}
	return parsePEM(raw)
}

// Create implements Store.
func (f *File) Create(name string) (*ecdsa.PrivateKey, Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, _, err := f.load(); err == nil {
		return nil, Info{}, errors.New("devicekey: a device key already exists")
	} else if !errors.Is(err, ErrNoKey) {
		return nil, Info{}, err
	}
	k, err := team.GenerateDeviceKey()
	if err != nil {
		return nil, Info{}, err
	}
	pemBytes, err := encodePEM(k)
	if err != nil {
		return nil, Info{}, err
	}
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return nil, Info{}, fmt.Errorf("devicekey: create dir: %w", err)
	}
	tmp, err := os.CreateTemp(f.Dir, ".devicekey-*")
	if err != nil {
		return nil, Info{}, fmt.Errorf("devicekey: write: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		tmp.Close()
		return nil, Info{}, err
	}
	if _, err := tmp.Write(pemBytes); err != nil {
		tmp.Close()
		return nil, Info{}, fmt.Errorf("devicekey: write: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, Info{}, err
	}
	if err := os.Rename(tmp.Name(), f.path()); err != nil {
		return nil, Info{}, fmt.Errorf("devicekey: write: %w", err)
	}
	info, err := infoOf(k, name)
	return k, info, err
}

// Memory is an in-memory store (tests, the fake backend mode).
type Memory struct {
	mu   sync.Mutex
	key  *ecdsa.PrivateKey
	name string
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory { return &Memory{} }

// Load implements Store.
func (m *Memory) Load() (*ecdsa.PrivateKey, Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.key == nil {
		return nil, Info{}, ErrNoKey
	}
	i, err := infoOf(m.key, m.name)
	return m.key, i, err
}

// Create implements Store.
func (m *Memory) Create(name string) (*ecdsa.PrivateKey, Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.key != nil {
		return nil, Info{}, errors.New("devicekey: a device key already exists")
	}
	k, err := team.GenerateDeviceKey()
	if err != nil {
		return nil, Info{}, err
	}
	m.key, m.name = k, name
	i, err := infoOf(k, name)
	return k, i, err
}

// parsePEM decodes the PKCS#8 PEM both the file and the keychain store keep.
func parsePEM(raw []byte) (*ecdsa.PrivateKey, Info, error) {
	blk, _ := pem.Decode(raw)
	if blk == nil {
		return nil, Info{}, errors.New("devicekey: key is not PEM")
	}
	k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
	if err != nil {
		return nil, Info{}, errors.New("devicekey: key is not PKCS#8")
	}
	pk, ok := k.(*ecdsa.PrivateKey)
	if !ok {
		return nil, Info{}, errors.New("devicekey: key is not ECDSA")
	}
	info, err := infoOf(pk, "")
	if err != nil {
		return nil, Info{}, errors.New("devicekey: key is not P-256")
	}
	return pk, info, nil
}

func encodePEM(k *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}
