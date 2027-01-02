package settings_test

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	_ "github.com/digiogithub/agentd/internal/desktopui/app/settings"
	"github.com/digiogithub/agentd/internal/desktopui/backend/fake"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/version"
)

func TestTogglesAndThemePersist(t *testing.T) {
	e := apptest.New(t, "/settings", 1400, 2600)
	e.Has("Ajustes", "AVISARME CUANDO", "Un agente espera respuesta", "Permisos, preguntas y planes", "Termina un turno",
		"Agrupado cada 30 s por sesión", "Una sesión se cierra", "Incluye el código de salida", "Responder desde el aviso",
		"SILENCIADAS", "Ninguna sesión silenciada", "SEGURIDAD", "Claves SSH", "DISPOSITIVOS", "APARIENCIA",
		"Oscuro", "Claro", "Sistema")
	if e.UI.HasText("Pedir huella para aprobar") {
		t.Error("biometrics shown on desktop")
	}
	e.Click("Una sesión se cierra")
	if !e.A.Prefs.Get().NotifyExit {
		t.Error("NotifyExit not saved")
	}
	e.Has("Preguntas", "Un agente te pregunta por el buzón", "Tareas bloqueadas", "Un agente marca una tarea como bloqueada")
	e.Click("Preguntas")
	e.Click("Tareas bloqueadas")
	if s := e.A.Prefs.Get(); s.NotifyQuestion || s.NotifyBlocked {
		t.Errorf("question/blocked toggles not saved: %v %v", s.NotifyQuestion, s.NotifyBlocked)
	}
	// The top bar is off by default; the switch saves it.
	if e.A.Prefs.Get().TopBar {
		t.Error("top bar on by default")
	}
	e.Click("Barra superior")
	if !e.A.Prefs.Get().TopBar {
		t.Error("TopBar not saved")
	}
	e.Click("Claro")
	if e.A.Prefs.Get().Theme != kit.ModeLight || kit.Current().Dark {
		t.Errorf("theme %q dark %v", e.A.Prefs.Get().Theme, kit.Current().Dark)
	}
	e.Click("Oscuro")
}

func TestMutesAndKey(t *testing.T) {
	e := apptest.New(t, "/settings", 1400, 900)
	_ = e.A.Prefs.Update(func(s *app.Settings) {
		y, m, d := time.Now().Date()
		s.Muted = []app.Mute{{Session: "estudio/agentd/claude@docs", Label: "claude@docs", Until: time.Date(y, m, d+1, 12, 0, 0, 0, time.Local)}}
	})
	e.Settle()
	e.Has("claude@docs", "hasta mañana")
	e.Click("Quitar silencio de claude@docs")
	if len(e.A.Prefs.Get().Muted) != 0 {
		t.Error("mute not removed")
	}
	e.Click("Claves SSH, 1 ed25519")
	if !e.Eventually(time.Second, func() bool { return e.UI.HasText(fake.PublicKeyLine) }) {
		t.Fatalf("key dialog %q", e.UI.Texts())
	}
	e.Click("Copiar clave pública")
	if e.UI.Clipboard() != fake.PublicKeyLine {
		t.Errorf("clipboard %q", e.UI.Clipboard())
	}
}

func TestChatFontSettings(t *testing.T) {
	e := apptest.New(t, "/settings", 1400, 2600)
	e.Has("VISTA CHAT", "Tamaño del texto", "14.5 pt", "Tipo de letra", "Sans", "Serif", "Monoespaciada")
	e.Click("Texto más grande")
	if got := e.A.Prefs.Get().ChatSize(); got != 15.5 {
		t.Errorf("size %v", got)
	}
	e.Click("Serif")
	if got := e.A.Prefs.Get().ChatFont; got != app.ChatFontSerif {
		t.Errorf("font %q", got)
	}
	e.Has("15.5 pt")

	e.Has("Legible (Atkinson Hyperlegible)", "Lectura (Literata)", "Interlineado", "Compacto", "Normal", "Amplio")
	if got := e.A.Prefs.Get().ChatLineHeightOrDefault(); got != app.ChatLineNormal {
		t.Errorf("default line height %q", got)
	}
	e.Click("Lectura (Literata)")
	e.Click("Amplio")
	if s := e.A.Prefs.Get(); s.ChatFont != app.ChatFontReading || s.ChatLineHeight != app.ChatLineWide {
		t.Errorf("settings %+v", s)
	}
	e.Click("Legible (Atkinson Hyperlegible)")
	e.Click("Compacto")
	if s := e.A.Prefs.Get(); s.ChatFont != app.ChatFontLegible || s.ChatLineHeight != app.ChatLineCompact {
		t.Errorf("settings %+v", s)
	}
}

func TestColourSchemePersistsAndApplies(t *testing.T) {
	e := apptest.New(t, "/settings", 1400, 3600)
	t.Cleanup(func() { kit.SetSchemes("", "") })
	e.Has("Esquema oscuro", "Esquema claro", "Moka (Catppuccin)", "Nord", "Crema")
	e.Click("Nord")
	if got := e.A.Prefs.Get().DarkScheme; got != kit.SchemeNord {
		t.Fatalf("DarkScheme %q", got)
	}
	e.Settle()
	if kit.Current().Bg != kit.ResolveScheme(true, kit.SchemeNord).Bg {
		t.Error("nord not applied live")
	}
	e.Click("Crema")
	if got := e.A.Prefs.Get().LightScheme; got != kit.SchemeCream {
		t.Errorf("LightScheme %q", got)
	}
}

func TestAboutShowsAppAndDaemonVersions(t *testing.T) {
	e := apptest.New(t, "/settings", 1400, 4200)
	e.Has("ACERCA DE", "agentd-desktop (esta app)", version.Version, "agentd 0.6.2", "agentd 0.6.1",
		"agentd-desktop "+version.Version) // the last one is the sidebar footer
}

func TestTeamPendingToggleAndConfigLink(t *testing.T) {
	e := apptest.New(t, "/settings", 1400, 2600)
	e.Has("Solicitudes de acceso", "Alguien o un dispositivo pide entrar en un equipo que administras")
	if !e.A.Prefs.Get().NotifyTeamPending {
		t.Fatal("NotifyTeamPending off by default")
	}
	e.Click("Solicitudes de acceso")
	if e.A.Prefs.Get().NotifyTeamPending {
		t.Error("NotifyTeamPending not saved")
	}
	e.Click("Configuración del host, relay, push y equipos (config.toml)")
	if p := e.A.Router.Path(); p != app.ConfigPath {
		t.Errorf("path %q", p)
	}
}

func TestHideToolsSetting(t *testing.T) {
	e := apptest.New(t, "/settings", 1400, 3200)
	e.Has("Ocultar herramientas")
	e.Click("Ocultar herramientas")
	if !e.A.Prefs.Get().ChatHideTools {
		t.Error("ChatHideTools not saved")
	}
	e.Click("Ocultar herramientas")
	if e.A.Prefs.Get().ChatHideTools {
		t.Error("ChatHideTools not cleared")
	}
}

func TestLaunchModePersists(t *testing.T) {
	e := apptest.New(t, "/settings", 1400, 2600)
	e.Has("AGENTES", "Modo de lanzamiento por defecto", "Terminal (lectura de pantalla)", "ACP")
	if e.A.Prefs.Get().LaunchModeOrDefault() != app.LaunchTerminal {
		t.Fatalf("default %q", e.A.Prefs.Get().LaunchMode)
	}
	e.Click("ACP")
	if got := e.A.Prefs.Get().LaunchMode; got != app.LaunchACP {
		t.Errorf("launch mode %q", got)
	}
	e.Click("Terminal (lectura de pantalla)")
	if got := e.A.Prefs.Get().LaunchMode; got != app.LaunchTerminal {
		t.Errorf("launch mode %q", got)
	}
}
