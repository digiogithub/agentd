package newsession_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestRelayViewCannotLaunch(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	e.F.SetRelayScope("nube", backend.ScopeView)
	e.Settle()
	e.A.Navigate("/new/nube")
	e.Settle()
	e.Has("nube", "Este dispositivo no puede lanzar sesiones en nube (permiso solo ver).")
	e.Click("Lanzar")
	if l := e.F.Launched(); len(l) != 0 {
		t.Errorf("launched %+v", l)
	}
}

// An operate owner device launches agents over the relay; the agent tiles
// follow the daemon's harness_bins.
func TestRelayOperateLaunchesAgent(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	e.F.SetHarnesses("nube", []proto.HarnessBin{{Name: "claude", Available: true}, {Name: "codex", Available: true}, {Name: "gemini"}})
	e.A.Navigate("/new/nube")
	e.Settle()
	e.Has("agentd 0.6.2 · relay · operar", "Por relay: solo sesiones agentd (sin zellij, tmux ni explorar carpetas).",
		"landing", "Claude Code, instalado", "Gemini CLI, no encontrado en el host", "Pando, en el host")
	if e.UI.HasText("Explorar…") || e.UI.HasText("Instalar…") {
		t.Errorf("folder browser or install offered over the relay")
	}
	e.Click("Gemini CLI, no encontrado en el host") // selected, but nothing to launch
	e.Click("Lanzar")
	if l := e.F.Launched(); len(l) != 0 {
		t.Fatalf("launched a missing harness: %+v", l)
	}
	e.Click("Codex, instalado")
	e.Click("Lanzar")
	l := e.F.Launched()
	want := backend.LaunchSpec{HostID: "nube", Where: backend.SourceAgentd, Project: "landing", Harness: "codex"}
	if len(l) != 1 || l[0] != want {
		t.Fatalf("launched %+v, want %+v", l, want)
	}
	if !e.Eventually(time.Second, func() bool { return e.A.Router.Path() == "/agents/s/nube/agentd/codex@landing" }) {
		t.Errorf("path %q", e.A.Router.Path())
	}
}

// Solo terminal over the relay: the daemon's login shell (run_shell).
func TestRelayOperateOpensTerminal(t *testing.T) {
	e := apptest.New(t, "/new/nube", 1400, 900)
	e.Click("Solo terminal")
	e.Has("Por relay: shell de login en la carpeta del proyecto, gestionado por agentd.", "shell@landing")
	if e.UI.HasText("PRIMER MENSAJE (OPCIONAL)") {
		t.Errorf("first message offered for a terminal")
	}
	e.Click("Lanzar")
	l := e.F.Launched()
	want := backend.LaunchSpec{HostID: "nube", Where: backend.SourceAgentd, Project: "landing", TerminalOnly: true}
	if len(l) != 1 || l[0] != want {
		t.Fatalf("launched %+v, want %+v", l, want)
	}
}

// On an SSH host the daemon's lookup wins over the shell detection for
// agentd sessions (a CLI in ~/.bun/bin is found by run, not by sh -lc).
func TestDaemonHarnessBinsOverrideDetection(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	e.F.SetHarnesses("estudio", []proto.HarnessBin{{Name: "opencode", Available: true}, {Name: "claude", Available: true}})
	e.A.Navigate("/new/estudio")
	e.Settle()
	e.Has("opencode, instalado", "Claude Code, instalado · 2.4", "Gemini CLI, Instalar…")
}
