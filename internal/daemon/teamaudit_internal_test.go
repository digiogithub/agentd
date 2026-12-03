package daemon

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/digiogithub/agentd/internal/auditlog"
)

// TestTeamAuditChainRotation: the daemon's team/audit.log is the shared
// hash-chained writer: 0600, one rotation past 20 MiB whose last hash starts
// the new file, a restart continues the chain.
func TestTeamAuditChainRotation(t *testing.T) {
	root := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{TeamRoot: root, Log: log}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.teamAudit("sent", map[string]any{"team": "acme", "id": i})
		}()
	}
	wg.Wait()
	p := filepath.Join(root, teamAuditName)
	if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("audit file %v %v", st, err)
	}
	pad := strings.Repeat("x", 1<<20)
	for i := 0; i < 22; i++ { // > 20 MiB: forces a rotation
		s.teamAudit("pad", map[string]any{"team": "acme", "pad": pad})
	}
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Fatal("no rotation past 20 MiB")
	}
	s2 := &Server{TeamRoot: root, Log: log} // a restart
	s2.teamAudit("after_restart", map[string]any{"team": "acme"})
	n, err := auditlog.Verify(p)
	if err != nil || n != 8+22+1 {
		t.Fatalf("verify %d %v", n, err)
	}
}
