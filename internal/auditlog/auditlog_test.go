package auditlog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestChainRotationRestartAndTamper(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "audit.log")
	a := Open(p, 1000, time.Now)
	for i := 0; i < 20; i++ {
		if err := a.Write("sent", map[string]any{"team": "acme", "i": i}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Fatal("no rotation")
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode())
	}
	// Restart (new writer): the chain continues, also right after a rotation.
	a = Open(p, 1000, time.Now)
	if err := a.Write("restart", nil); err != nil {
		t.Fatal(err)
	}
	seen := 0
	n, err := VerifyEach(p, func([]byte) { seen++ })
	if err != nil || n != seen {
		t.Fatalf("verify %d %d %v", n, seen, err)
	}
	b, _ := os.ReadFile(p + ".1")
	if err := os.WriteFile(p+".1", []byte(strings.Replace(string(b), `"acme"`, `"evil"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(p); err == nil {
		t.Fatal("tampered log verifies")
	}
}

func TestNewFileChainsToRotatedLastHash(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.log")
	a := Open(p, 1, time.Now) // every entry rotates
	_ = a.Write("one", nil)
	_ = a.Write("two", nil)
	// The live file holds only "two"; its prev is the hash of "one".
	rotated, _ := os.ReadFile(p + ".1")
	live, _ := os.ReadFile(p)
	if !strings.Contains(string(live), `"prev":"`+hashHex([]byte(strings.TrimRight(string(rotated), "\n")))+`"`) {
		t.Fatalf("new file does not start from the rotated last hash: %s", live)
	}
	// A restart right after the rotation (empty live file missing) keeps it.
	_ = os.Remove(p)
	b := Open(p, 1000, time.Now)
	_ = b.Write("three", nil)
	if _, err := Verify(p); err != nil {
		t.Fatal(err)
	}
}
