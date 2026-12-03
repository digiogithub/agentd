package devicekey

import (
	"errors"
	"os"
	"testing"

	"github.com/zalando/go-keyring"
)

func TestKeyringCreateLoad(t *testing.T) {
	keyring.MockInit()
	s := NewKeyring()
	if _, _, err := s.Load(); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Load = %v, want ErrNoKey", err)
	}
	k, info, err := s.Create("laptop")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Create("again"); err == nil {
		t.Fatal("second Create should fail")
	}
	k2, info2, err := s.Load()
	if err != nil || !k.Equal(k2) || info.KID != info2.KID {
		t.Fatalf("Load = %v %v", info2, err)
	}
}

func TestDefaultMigratesFile(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	fk, finfo, err := NewFile(dir).Create("x")
	if err != nil {
		t.Fatal(err)
	}
	st := Default(dir)
	if kind, why := st.(Located).Backend(); kind != BackendKeychain || why != "" {
		t.Fatalf("backend = %s %q", kind, why)
	}
	if _, err := os.Stat(NewFile(dir).path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file should be removed: %v", err)
	}
	k, info, err := st.Load()
	if err != nil || !k.Equal(fk) || info.KID != finfo.KID {
		t.Fatalf("migrated key differs: %v", err)
	}
}

func TestDefaultKeychainKeyWins(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	kk, _, err := NewKeyring().Create("kc")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := NewFile(dir).Create("f"); err != nil {
		t.Fatal(err)
	}
	st := Default(dir)
	if _, err := os.Stat(NewFile(dir).path()); err != nil {
		t.Fatalf("file must stay: %v", err)
	}
	got, _, err := st.Load()
	if err != nil || !got.Equal(kk) {
		t.Fatalf("keychain key must win: %v", err)
	}
}

func TestDefaultInvalidFileKept(t *testing.T) {
	keyring.MockInit()
	dir := t.TempDir()
	f := NewFile(dir)
	if err := os.WriteFile(f.path(), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	Default(dir)
	if _, err := os.Stat(f.path()); err != nil {
		t.Fatal("invalid file must not be removed")
	}
}

func TestDefaultNoKeychainFallsBackToFile(t *testing.T) {
	keyring.MockInitWithError(errors.New("no dbus"))
	t.Cleanup(keyring.MockInit)
	dir := t.TempDir()
	st := Default(dir)
	kind, why := st.(Located).Backend()
	if kind != BackendFile || why == "" {
		t.Fatalf("backend = %s %q", kind, why)
	}
	if _, _, err := st.Create("n"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(NewFile(dir).path()); err != nil {
		t.Fatal("fallback must write the file")
	}
}
