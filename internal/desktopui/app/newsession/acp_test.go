package newsession_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/app/newsession"
	"github.com/digiogithub/agentd/internal/proto"
)

func form(e *apptest.Env) *newsession.View {
	v, _ := e.Root.AreaView("newsession").(*newsession.View)
	return v
}

func TestModeDefaultsToTerminal(t *testing.T) {
	e := apptest.New(t, "/new/estudio", 1400, 900)
	e.Has("MODO", "Terminal", "ACP", "Terminal: el agente corre en un PTY; chat leído de la pantalla y pestaña Terminal.", "en modo terminal")
	if v := form(e); v == nil || v.Mode() != newsession.ModeTerminal {
		t.Fatalf("mode not terminal")
	}
}

func TestModeDefaultFromSettingsLaunchesACP(t *testing.T) {
	e := apptest.New(t, "", 1400, 900)
	if err := e.A.Prefs.Update(func(s *app.Settings) { s.LaunchMode = app.LaunchACP }); err != nil {
		t.Fatal(err)
	}
	e.A.Navigate("/new/estudio")
	e.Settle()
	e.Has("ACP: el agente habla Agent Client Protocol con agentd. Solo chat, sin terminal.", "en modo ACP (solo chat)")
	e.Click("api")
	e.Click("Lanzar")
	l := e.F.Launched()
	if len(l) != 1 || l[0].Mode != proto.RunModeACP || l[0].Harness != "claude" {
		t.Fatalf("launched %+v", l)
	}
	if !e.Eventually(time.Second, func() bool { return e.A.Router.Path() == "/agents/s/estudio/agentd/claude@api" }) {
		t.Fatalf("path %q", e.A.Router.Path())
	}
	s, ok := e.A.Live.Session("estudio/agentd/claude@api")
	if !ok || !s.ACP() {
		t.Errorf("session %+v not ACP", s)
	}
}

func TestACPDisabledForAgentWithoutAdapter(t *testing.T) {
	e := apptest.New(t, "", 1400, 900)
	_ = e.A.Prefs.Update(func(s *app.Settings) { s.LaunchMode = app.LaunchACP })
	e.A.Navigate("/new/estudio")
	e.Settle()
	e.Click("Pando, instalado · 1.9")
	e.Has("Pando no tiene adaptador ACP en el host.", "en modo terminal")
	e.Click("ACP")
	if form(e).Mode() != newsession.ModeTerminal {
		t.Errorf("disabled ACP was selectable")
	}
	e.Click("Lanzar")
	if l := e.F.Launched(); len(l) != 1 || l[0].Mode != proto.RunModeTerminal {
		t.Fatalf("launched %+v", l)
	}
}

func TestACPDisabledWithoutDaemonFeature(t *testing.T) {
	e := apptest.New(t, "", 1400, 900)
	e.F.SetACP("estudio", false)
	_ = e.A.Prefs.Update(func(s *app.Settings) { s.LaunchMode = app.LaunchACP })
	e.A.Navigate("/new/estudio")
	e.Settle()
	e.Has("El daemon no soporta ACP: actualiza agentd.", "en modo terminal")
	e.Click("Lanzar")
	// An older daemon rejects the field: no mode is sent.
	if l := e.F.Launched(); len(l) != 1 || l[0].Mode != "" {
		t.Fatalf("launched %+v", l)
	}
}

func TestModeHiddenForTerminalAndMultiplexers(t *testing.T) {
	e := apptest.New(t, "/new/estudio", 1400, 900)
	e.Click("Solo terminal")
	if e.UI.HasText("MODO") {
		t.Errorf("MODO shown for Solo terminal")
	}
	e.Click("Agente")
	e.Click("zellij")
	if e.UI.HasText("MODO") {
		t.Errorf("MODO shown for zellij")
	}
}
