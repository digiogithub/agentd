package agents_test

import (
	"context"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app/agents"
	"github.com/digiogithub/agentd/internal/desktopui/app/apptest"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
)

func TestReviewQueueOrder(t *testing.T) {
	now := time.Now()
	s := func(name, status string, att bool, ago time.Duration) backend.Session {
		return backend.Session{HostID: "h", Source: backend.SourceAgentd, Name: name, Status: status, Attention: att, Updated: now.Add(-ago)}
	}
	q := agents.ReviewQueue([]backend.Session{
		s("old-news", "idle", true, time.Hour),
		s("quiet", "idle", false, 0),
		s("gone", "exited", true, 0),
		s("asks-old", "waiting", false, 2*time.Hour),
		s("new-news", "idle", true, time.Minute),
		s("asks-new", "waiting", true, time.Minute),
		{HostID: "h", Source: backend.SourceZellij, Name: "mux", Status: "waiting", Attention: true},
	})
	var got []string
	for _, x := range q {
		got = append(got, x.Name)
	}
	want := []string{"asks-new", "asks-old", "new-news", "old-news"}
	if len(got) != len(want) {
		t.Fatalf("queue %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("queue %v, want %v", got, want)
		}
	}
}

func TestReviewWalksTheAgentsWithNews(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	e.Has("Revisar novedades · 3", "claude@webapp, codex@api y 1 más")
	e.Click("Revisar novedades · 3")
	e.Has("Revisar novedades", "1 de 3 · estudio · webapp", "COLA · 3", "Siguiente", "Anterior")
	rv, _ := e.Root.AreaView("review").(*agents.Review)
	if rv == nil {
		t.Fatal("review area not built")
	}
	q, idx := rv.Queue()
	if len(q) != 3 || q[0] != "estudio/agentd/claude@webapp" || q[1] != "vps-hetzner/agentd/codex@api" || q[2] != "estudio/agentd/claude@docs" || idx != 0 {
		t.Fatalf("queue %v idx %d", q, idx)
	}
	e.UI.Key(0, ui.KeyJ)
	e.Settle()
	e.Has("2 de 3 · vps-hetzner · api")
	e.UI.Key(0, ui.KeyRight)
	e.Settle()
	e.Has("3 de 3 · estudio · docs")
	// Looking at a finished turn acks it, as opening the session does.
	if !e.Eventually(2*time.Second, func() bool {
		s, ok := e.A.Live.Session("estudio/agentd/claude@docs")
		return ok && !s.Attention
	}) {
		t.Errorf("claude@docs still has attention after its card was shown")
	}
	e.UI.Key(0, ui.KeyK)
	e.Settle()
	e.Has("2 de 3 · vps-hetzner · api")
	e.Click("Siguiente")
	e.Click("Siguiente")
	e.Has("Al día", "Volver a Agentes")
	// The queue keeps the acked session: indexes never change while open.
	if q, _ := rv.Queue(); len(q) != 3 {
		t.Errorf("queue shrank to %v", q)
	}
	e.UI.Key(0, ui.KeyEscape)
	e.Settle()
	if p := e.A.Router.Path(); p != "/agents" {
		t.Errorf("Esc left the review at %q", p)
	}
}

func TestReviewEnterOpensTheSession(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	e.Click("Revisar novedades · 3")
	e.UI.Key(0, ui.KeyEnter)
	e.Settle()
	if p := e.A.Router.Path(); p != "/agents/s/estudio/agentd/claude@webapp" {
		t.Errorf("Enter opened %q", p)
	}
}

func TestReviewKeysLeaveTheComposerAlone(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	e.Click("Revisar novedades · 3")
	e.Click("Mensaje para el agente")
	e.UI.Key(0, ui.KeyJ)
	e.UI.Type("j")
	e.Settle()
	rv := e.Root.AreaView("review").(*agents.Review)
	if _, idx := rv.Queue(); idx != 0 {
		t.Errorf("typing in the composer moved the review to %d", idx)
	}
}

func TestReviewQueueGrowsAtTheEnd(t *testing.T) {
	e := apptest.New(t, "/agents", 1400, 900)
	e.Click("Revisar novedades · 3")
	rv := e.Root.AreaView("review").(*agents.Review)
	s, ok := e.A.Live.Session("estudio/agentd/codex@webapp")
	if !ok {
		t.Fatal("codex@webapp not listed")
	}
	if _, err := e.A.Backend.Act(context.Background(), s, proto.ActArgs{Action: "prompt", Text: "sigue"}); err != nil {
		t.Fatal(err)
	}
	if !e.Eventually(3*time.Second, func() bool { q, _ := rv.Queue(); return len(q) == 4 }) {
		q, _ := rv.Queue()
		t.Fatalf("queue %v", q)
	}
	if q, idx := rv.Queue(); q[3] != "estudio/agentd/codex@webapp" || idx != 0 {
		t.Errorf("queue %v idx %d", q, idx)
	}
}
