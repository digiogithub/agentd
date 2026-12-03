package devicekey

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/digiogithub/agentd/internal/team"
)

func TestFileCreateLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "desk")
	s := NewFile(dir)
	if _, _, err := s.Load(); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Load before Create: %v", err)
	}
	k, info, err := s.Create("portatil")
	if err != nil {
		t.Fatal(err)
	}
	if info.HW || info.Level != "software" || !team.ValidKID(info.KID) || info.Name != "portatil" {
		t.Errorf("info %+v", info)
	}
	st, err := os.Stat(filepath.Join(dir, FileName))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("file mode: %v %v", st, err)
	}
	if d, _ := os.Stat(dir); d.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v", d.Mode().Perm())
	}
	k2, info2, err := NewFile(dir).Load()
	if err != nil {
		t.Fatal(err)
	}
	if info2.KID != info.KID || !k2.Equal(k) {
		t.Error("loaded key differs")
	}
	sig, err := team.Sign(k2, []byte("x"))
	if err != nil || team.Verify(info.PubSPKI, []byte("x"), sig) != nil {
		t.Error("signature with the loaded key does not verify")
	}
	if _, _, err := s.Create("otra"); err == nil {
		t.Error("second Create must fail")
	}
}

func TestFileRejectsGarbage(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, FileName), []byte("nope"), 0o600)
	if _, _, err := NewFile(dir).Load(); err == nil || errors.Is(err, ErrNoKey) {
		t.Errorf("garbage file: %v", err)
	}
}

func TestMemory(t *testing.T) {
	m := NewMemory()
	if _, _, err := m.Load(); !errors.Is(err, ErrNoKey) {
		t.Fatal(err)
	}
	_, i, err := m.Create("x")
	if err != nil {
		t.Fatal(err)
	}
	_, j, err := m.Load()
	if err != nil || i.KID != j.KID {
		t.Fatal("memory load")
	}
}
