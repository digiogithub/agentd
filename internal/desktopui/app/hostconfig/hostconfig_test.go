package hostconfig_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/app/hostconfig"
	"github.com/digiogithub/agentd/internal/proto"
)

const goodSA = `{"type":"service_account","project_id":"demo-fcm","client_email":"x@demo-fcm.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"}`

func init() { hostconfig.ApplyReloadDelay = 0 }

func open(t *testing.T) *apptest.Env {
	t.Helper()
	e := apptest.New(t, hostconfig.Path, 1400, 3600)
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Notificaciones push") }) {
		t.Fatalf("config not loaded; texts %q", e.UI.Texts())
	}
	return e
}

func lastSet(t *testing.T, e *apptest.Env) proto.ConfigSetArgs {
	t.Helper()
	calls := e.F.ConfigCalls()
	for i := len(calls) - 1; i >= 0; i-- {
		if calls[i].Op == "set" {
			return calls[i].Args
		}
	}
	t.Fatalf("no ConfigSet call: %+v", calls)
	return proto.ConfigSetArgs{}
}

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadSaveRelayAndApply(t *testing.T) {
	e := open(t)
	e.Has("Configuración del host", "estudio", "Relay", "URL del relay", "Etiqueta", "Alcance máximo de las invitaciones",
		"Token guardado en ~/.config/agentd/relay-join-token", "Avisar de", "Preguntas de un agente", "Permisos (menú en el terminal)",
		"Credenciales no válidas: credentials file not found", "Arrastra aquí el JSON de la cuenta de servicio", "Examinar…",
		"Equipos", "acme", "Entrega por defecto", "Menciones", "Salida por defecto", "Automática")
	if e.UI.HasText("Hay cambios sin aplicar") {
		t.Error("banner before any change")
	}
	e.Click("Activado")
	e.Fill("Token de unión", "s3cret-token")
	e.Click("Guardar relay")
	args := lastSet(t, e)
	if args.Relay == nil || args.Relay.Enabled || args.Relay.URL != "wss://relay.example.net" || args.Relay.MaxDevices != 16 ||
		args.JoinToken == nil || *args.JoinToken != "s3cret-token" || args.Push != nil || args.Teams != nil {
		t.Fatalf("relay save %+v", args)
	}
	if e.UI.HasText("s3cret-token") {
		t.Error("join token shown")
	}
	e.Has("Hay cambios sin aplicar", "Aplicar ahora")
	e.Click("Aplicar ahora")
	e.Click("Confirmar aplicar")
	calls := e.F.ConfigCalls()
	if calls[len(calls)-1].Op != "apply" || calls[len(calls)-1].HostID != "estudio" {
		t.Fatalf("calls %+v", calls)
	}
	if !e.Eventually(2*time.Second, func() bool { return !e.UI.HasText("Hay cambios sin aplicar") }) {
		t.Error("banner after applying")
	}
}

func TestSaveTeams(t *testing.T) {
	e := open(t)
	e.Click("Resumen")
	e.Fill("Patrones de secretos (uno por línea)", "sk-[a-z0-9]+")
	e.Click("Guardar equipos")
	args := lastSet(t, e)
	acme, ok := args.Teams["acme"]
	if !ok || args.Relay != nil || args.Push != nil || acme.Delivery != "digest" || len(acme.SecretPatterns) != 1 ||
		acme.SecretPatterns[0] != "sk-[a-z0-9]+" || acme.DigestInterval != "15m" {
		t.Fatalf("teams save %+v", args)
	}
}

func TestCheckCredentials(t *testing.T) {
	if p, err := hostconfig.CheckCredentials([]byte(goodSA)); err != nil || p != "demo-fcm" {
		t.Fatalf("good: %q %v", p, err)
	}
	for _, bad := range []string{`not json`, `{"type":"authorized_user","project_id":"x"}`, `{"type":"service_account"}`,
		strings.Repeat(" ", proto.MaxPushCredentialsBytes+1)} {
		if _, err := hostconfig.CheckCredentials([]byte(bad)); err == nil {
			t.Errorf("accepted %.30q", bad)
		}
	}
	if _, _, err := hostconfig.ReadCredentials(filepath.Join(t.TempDir(), "none.json")); err == nil {
		t.Error("missing file accepted")
	}
}

func TestCredentialsDropAndSave(t *testing.T) {
	e := open(t)
	zone, ok := e.UI.Find("Arrastra aquí el JSON de la cuenta de servicio")
	if !ok {
		t.Fatal("no drop zone")
	}
	bad := writeFile(t, "bad.json", `{"type":"user"}`)
	if !e.UI.DropFiles(zone.X+zone.W/2, zone.Y+zone.H/2, bad) {
		t.Fatal("drop zone did not take the file")
	}
	if !e.Eventually(2*time.Second, func() bool {
		return e.UI.HasText("Error: No es el JSON de una cuenta de servicio de Google (falta \"type\": \"service_account\")")
	}) {
		t.Fatalf("bad file not refused; texts %q", e.UI.Texts())
	}
	e.Click("Guardar push")
	if args := lastSet(t, e); args.PushCredentials != nil {
		t.Fatalf("bad credentials sent")
	}

	good := writeFile(t, "sa.json", goodSA)
	zone, _ = e.UI.Find("Arrastra aquí el JSON de la cuenta de servicio") // the banner moved it
	e.UI.DropFiles(zone.X+zone.W/2, zone.Y+zone.H/2, good)
	if !e.Eventually(2*time.Second, func() bool {
		return e.UI.HasText("Listo para enviar: sa.json · proyecto demo-fcm. Pulsa «Guardar» para guardarlo en el host (0600).")
	}) {
		t.Fatalf("good file not taken; texts %q", e.UI.Texts())
	}
	if e.UI.HasText("BEGIN PRIVATE KEY") {
		t.Error("credentials content shown")
	}
	e.Click("Preguntas de un agente") // toggle a reason off
	e.Click("Guardar push")
	args := lastSet(t, e)
	if args.Push == nil || !bytes.Equal(args.PushCredentials, []byte(goodSA)) || args.Relay != nil {
		t.Fatalf("push save %+v", args.Push)
	}
	if len(args.Push.On) != 3 || args.Push.On[0] != "permission" || args.Push.On[1] != "team_direct" || args.Push.On[2] != "approval" || args.Push.Debounce != "30s" {
		t.Errorf("push section %+v", *args.Push)
	}
	e.Has("Credenciales válidas · proyecto demo-fcm", "Hay cambios sin aplicar")
}

func TestWindowDropRoutedToPage(t *testing.T) {
	e := open(t)
	good := writeFile(t, "sa.json", goodSA)
	if !e.A.DropFiles([]string{good}) {
		t.Fatal("page did not take a window drop")
	}
	if !e.Eventually(2*time.Second, func() bool {
		return e.UI.HasText("Listo para enviar: sa.json · proyecto demo-fcm. Pulsa «Guardar» para guardarlo en el host (0600).")
	}) {
		t.Fatalf("window drop not handled; texts %q", e.UI.Texts())
	}
	e.A.Navigate("/agents")
	e.Settle()
	if e.A.DropFiles([]string{good}) {
		t.Error("hidden page took a drop")
	}
}

func TestUnsupportedAndRelayDevice(t *testing.T) {
	e := apptest.New(t, "", 1400, 3600)
	e.F.SetConfigUnsupported("estudio", true)
	e.F.SetRelayScope("nube", "admin")
	e.A.Navigate(hostconfig.Path)
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText(hostconfig.UnsupportedText) }) {
		t.Fatalf("unsupported not explained; texts %q", e.UI.Texts())
	}
	// An owner admin relay device: push and teams only, apply on the host.
	e.Click("nube")
	if !e.Eventually(3*time.Second, func() bool { return e.UI.HasText("Notificaciones push") }) {
		t.Fatalf("relay host not loaded; texts %q", e.UI.Texts())
	}
	e.Has("Este dispositivo no puede cambiar el relay: un ajuste erróneo cortaría su propia conexión. Cámbialo desde el propio host o por SSH.")
	if e.UI.HasText("Guardar relay") {
		t.Error("relay save offered to a relay device")
	}
	e.Click("Guardar push")
	e.Has("Hay cambios sin aplicar", "Aplica con `agentd daemon upgrade` en el host (desde aquí no se puede recargar el daemon).")
	if e.UI.HasText("Aplicar ahora") {
		t.Error("apply offered over the relay")
	}
}

func TestSaveDelivery(t *testing.T) {
	e := open(t)
	e.Has("Entrega de mensajes", "Cuándo inyectar", "Esperar a que esté libre", "Inyectar sin esperar",
		"Quién atiende un mensaje nuevo", "El agente en marcha", "Lanzar un agente nuevo")
	if e.UI.HasText("Agentes lanzados a la vez por sesión") {
		t.Error("spawn_max shown while the running agent takes messages")
	}
	e.Click("Inyectar sin esperar")
	e.Click("Lanzar un agente nuevo")
	e.Has("Agentes lanzados a la vez por sesión")
	e.Fill("Sesiones a las que se aplica (una por línea, vacío = todas)", "claude@*\n\ncodex@web")
	e.Click("Guardar entrega de mensajes")
	args := lastSet(t, e)
	d := args.Delivery
	if d == nil || args.Push != nil || args.Teams != nil || d.Mode != "immediate" || d.OnMessage != "spawn" || d.SpawnMax != 3 ||
		strings.Join(d.Sessions, ",") != "claude@*,codex@web" {
		t.Fatalf("delivery save %+v", d)
	}
	e.Has("Hay cambios sin aplicar")
}

func TestDeliveryArgs(t *testing.T) {
	if _, msg := hostconfig.DeliveryArgs(proto.ConfigDelivery{}, "0", ""); msg == "" {
		t.Error("spawn max 0 accepted")
	}
	if _, msg := hostconfig.DeliveryArgs(proto.ConfigDelivery{}, "", "["); msg == "" {
		t.Error("bad glob accepted")
	}
	d, msg := hostconfig.DeliveryArgs(proto.ConfigDelivery{Mode: "idle", OnMessage: "spawn_if_busy"}, " 5 ", " a@* ")
	if msg != "" || d.SpawnMax != 5 || len(d.Sessions) != 1 || d.Sessions[0] != "a@*" {
		t.Fatalf("%+v %q", d, msg)
	}
}
