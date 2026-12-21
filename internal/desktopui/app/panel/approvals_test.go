package panel_test

import (
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app/panel"
)

func TestApprovalCardReadOnlyAndCounted(t *testing.T) {
	e := newPanelSize(t, 1500, 1400)
	base := panel.AttentionCount(e.A)
	before := strings.Join(e.UI.Texts(), "\n")
	qBase := panel.QuestionCount(e.A.Live)
	e.F.SeedApproval("estudio", "pando@agentd", "ap1", time.Now().Add(10*time.Minute))
	if !e.Eventually(2*time.Second, func() bool { return len(panel.ApprovalItems(e.A.Live, "")) == 1 }) {
		t.Fatalf("approval never reached the Live state; texts %q", e.UI.Texts())
	}
	e.Settle()
	e.Has("Aprobación pendiente", "pando@agentd pide una aprobación. Apruébala o recházala en tu móvil.")
	joined := strings.Join(e.UI.Texts(), "\n")
	if !strings.Contains(joined, "caduca") {
		t.Errorf("no expiry text in %q", joined)
	}
	for _, bad := range []string{"Aprobar", "Denegar", "Rechazar"} {
		if strings.Count(joined, bad) > strings.Count(before, bad) {
			t.Errorf("approval card shows %q", bad)
		}
	}
	if n := panel.AttentionCount(e.A); n != base+1 {
		t.Errorf("badge %d, want %d", n, base+1)
	}
	if n := panel.QuestionCount(e.A.Live); n != qBase {
		t.Errorf("Preguntas window count %d, want %d", n, qBase)
	}
}
