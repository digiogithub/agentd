package watches_test

import (
	"slices"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/app/watches"
	"github.com/digiogithub/agentd/internal/proto"
)

func page(t *testing.T) *apptest.Env {
	t.Helper()
	e := apptest.New(t, watches.Path, 1300, 1900)
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("cola-trabajos") }) {
		t.Fatal("the page did not load")
	}
	return e
}

func last(t *testing.T, e *apptest.Env, action string) proto.WatchArgs {
	t.Helper()
	var out *proto.WatchArgs
	e.Eventually(2*time.Second, func() bool {
		for _, a := range e.F.WatchCalls("estudio") {
			if a.Action == action {
				out = &a
			}
		}
		return out != nil
	})
	if out == nil {
		t.Fatalf("no %s call: %+v", action, e.F.WatchCalls("estudio"))
	}
	e.Settle()
	return *out
}

func pick(t *testing.T, e *apptest.Env, item string) {
	t.Helper()
	if err := e.UI.ChooseMenuItem(item); err != nil {
		t.Fatalf("%v; menu %q", err, e.UI.Menu())
	}
	e.Settle()
}

// fill types into the input labeled label.
func fill(e *apptest.Env, label, text string) {
	e.T.Helper()
	e.Click(label)
	e.UI.Type(text)
	e.Settle()
}

func TestPageAndBadge(t *testing.T) {
	e := page(t)
	e.Has("POR APROBAR · 1", "AGENTES SUSCRITOS · 2", "Filtro: contiene ERROR|panic", "En pausa", "Con fallos",
		"imap: login: authentication failed", "Extensión imap · cada 1 min")
	ar, _ := app.Lookup("watch")
	if n := ar.Badge(e.A); n != 1 {
		t.Fatalf("badge = %d", n)
	}
}

func TestApproveSendsTheHashOnScreen(t *testing.T) {
	e := page(t)
	e.Click("Revisar la fuente cola-trabajos")
	if !e.Eventually(2*time.Second, func() bool { return e.UI.HasText("Aprobar") }) {
		t.Fatal("no review")
	}
	// It changes behind the dialog: refused, and the new text is shown.
	e.F.ChangeWatchProposal("estudio", "cola-trabajos", "h9")
	e.Settle()
	e.Click("Aprobar")
	if a := last(t, e, proto.WatchSourceApprove); a.Hash != "h3" || a.Source != "cola-trabajos" {
		t.Fatalf("approve = %+v", a)
	}
	e.Has("La propuesta cambió o ya se decidió: esto es lo que hay ahora.")
	n := len(e.F.WatchCalls("estudio"))
	e.Settle()
	if len(e.F.WatchCalls("estudio")) != n {
		t.Fatal("it retried by itself")
	}
	e.Click("Aprobar")
	if a := last(t, e, proto.WatchSourceApprove); a.Hash != "h9" {
		t.Fatalf("approve = %+v", a)
	}
	if watches.Pending(e.A.Live) != 0 {
		t.Fatal("still pending")
	}
}

func TestSubscriptionActions(t *testing.T) {
	e := page(t)
	e.Click("Pausar w1")
	if a := last(t, e, proto.WatchPause); a.ID != "w1" {
		t.Fatalf("%+v", a)
	}
	e.Click("Cancelar w1")
	if slices.ContainsFunc(e.F.WatchCalls("estudio"), func(a proto.WatchArgs) bool { return a.Action == proto.WatchRm }) {
		t.Fatal("removed without asking")
	}
	e.Click("Cancelar suscripción")
	last(t, e, proto.WatchRm)
	e.Has("AGENTES SUSCRITOS · 1")
}

func TestSubscribeWithATest(t *testing.T) {
	e := page(t)
	e.Click("Suscribir agente errores-web")
	e.Settle()
	fill(e, "Filtro del aviso", "ERROR")
	e.Click("Probar filtro")
	if a := last(t, e, proto.WatchTest); a.Match != "ERROR" {
		t.Fatalf("%+v", a)
	}
	e.Has("Coinciden 1 de 5. Texto externo:", "ERROR base de datos no disponible")
	e.Click("Agente que recibe los avisos")
	e.Settle()
	pick(t, e, "claude@docs")
	e.Click("Suscribir")
	if a := last(t, e, proto.WatchAdd); a.Session != "claude@docs" || a.Source != "errores-web" || a.Match != "ERROR" {
		t.Fatalf("%+v", a)
	}
}

func TestCreateExtensionSource(t *testing.T) {
	e := page(t)
	e.Click("Nueva fuente")
	e.Settle()
	fill(e, "Nombre de la fuente", "buzon")
	e.Click("Extensión de la fuente")
	e.Settle()
	pick(t, e, "imap")
	e.Settle()
	fill(e, "Opción server", "mail.example.com")
	e.Click("Crear fuente")
	e.Has("Falta password")
	fill(e, "Opción password", "${env:MAIL}")
	e.Click("Crear fuente")
	a := last(t, e, proto.WatchSourceAdd)
	if a.Source != "buzon" || a.Def.Ext != "imap" || a.Def.EverySec != 60 || a.Def.Options["password"] != "${env:MAIL}" || a.Def.Options["server"] != "mail.example.com" {
		t.Fatalf("%+v %+v", a, a.Def)
	}
}
