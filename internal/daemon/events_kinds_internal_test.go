package daemon

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestEveryEventKindSubscribable guards against a bus kind declared in
// internal/proto (Ev* constants) that op subscribe refuses as unknown: a
// client asking for it would lose its whole subscription.
func TestEveryEventKindSubscribable(t *testing.T) {
	control := map[string]bool{"hello": true, "resync": true, "heartbeat": true, "bye": true}
	re := regexp.MustCompile(`\bEv[A-Za-z]+\s*=\s*"([a-z._]+)"`)
	files, err := filepath.Glob("../proto/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob proto: %v (%d files)", err, len(files))
	}
	seen := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			kind := m[1]
			if control[kind] {
				continue
			}
			seen++
			if !validKind(kind) {
				t.Errorf("event kind %q (%s) is not in knownKinds: subscribe would refuse it", kind, filepath.Base(f))
			}
		}
	}
	if seen < 20 {
		t.Fatalf("found only %d event kinds; the pattern no longer matches internal/proto", seen)
	}
}
