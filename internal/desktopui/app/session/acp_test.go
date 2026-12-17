package session_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app/agents"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/app/session"
	"github.com/digiogithub/agentd/internal/desktopui/backend/fake"
)

const acpPath = "/agents/s/estudio/agentd/" + fake.ACPSession

func acpEnv(t *testing.T, path string) *apptest.Env {
	e := apptest.New(t, "", 1400, 900)
	e.F.SeedACPSession()
	e.Settle()
	e.A.Navigate(path)
	e.Settle()
	return e
}

func detail(e *apptest.Env) *session.View {
	v, _ := e.Root.AreaView("agents").(*agents.View)
	if v == nil {
		return nil
	}
	return v.Detail()
}

func TestACPSessionIsChatOnly(t *testing.T) {
	e := acpEnv(t, acpPath+"?tab=terminal")
	d := detail(e)
	if d == nil || d.Tab() != session.TabChat {
		t.Fatalf("ACP session not on the chat tab")
	}
	e.Has(fake.ACPSession, "ACP · claude-code-acp 0.9.0", "Añade el cliente ACP con un agente falso para los tests.",
		"Permitir Edit internal/acp/client.go", "Permitir una vez", "Rechazar", "Mensaje para el agente")
	for _, s := range []string{"Terminal", "Control", "Observar"} {
		if e.UI.HasText(s) {
			t.Errorf("%q shown on an ACP session", s)
		}
	}
	d.SetTab(session.TabTerminal)
	e.Settle()
	if d.Tab() != session.TabChat {
		t.Errorf("SetTab reached the terminal of an ACP session")
	}
}

func TestACPPermissionIsChoose(t *testing.T) {
	e := acpEnv(t, acpPath)
	e.F.Delay = time.Hour // the turn stays working
	e.Click("Permitir una vez")
	e.Click("Responder")
	acts := e.F.Acts()
	if len(acts) != 1 {
		t.Fatalf("acts %+v", acts)
	}
	a := acts[0].Args
	if a.Action != "choose" || a.OptionID != "allow_once" || a.Revision != 9 || a.Epoch != fake.Epoch {
		t.Errorf("act %+v", a)
	}
	// The agent works now: Detener is act interrupt.
	if !e.Eventually(time.Second, func() bool { return e.UI.HasText("Detener") }) {
		t.Fatalf("no Detener while working: %q", e.UI.Texts())
	}
	e.Click("Detener")
	acts = e.F.Acts()
	if len(acts) != 2 || acts[1].Args.Action != "interrupt" {
		t.Errorf("acts %+v", acts)
	}
}

func TestACPTagInAgentsList(t *testing.T) {
	e := acpEnv(t, "/agents")
	e.Has(fake.ACPSession, "ACP")
}
