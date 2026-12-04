package app

import (
	"context"
	"testing"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestNotifierAccessRequests(t *testing.T) {
	a := NewContext(context.Background(), nil, nil)
	sh := &fakeShell{}
	a.SetShell(sh)
	StartNotifier(a)
	teams := func(members []string, devices ...string) []backend.HostTeam {
		p := &proto.TeamPendingResult{Members: []proto.TeamPendingMember{}, Devices: []proto.TeamPendingDevice{}}
		for _, u := range members {
			p.Members = append(p.Members, proto.TeamPendingMember{User: u})
		}
		for _, d := range devices {
			p.Devices = append(p.Devices, proto.TeamPendingDevice{User: "ana", KID: d, Name: "Móvil"})
		}
		return []backend.HostTeam{{HostID: "h", Status: backend.TeamStatus{TeamStatus: proto.TeamStatus{Team: "acme", Role: "admin"}}, Pending: p}}
	}
	var prev []backend.HostTeam
	emit := func(next []backend.HostTeam) {
		for _, fn := range a.Live.OnTeams {
			fn(prev, next)
		}
		prev = next
	}
	emit(nil)
	emit(teams([]string{"beto"})) // first time the team is listed: baseline
	emit(teams([]string{"beto"}))
	if len(sh.sent) != 0 {
		t.Fatalf("baseline notified: %q", sh.sent)
	}
	emit(teams([]string{"beto", "carla"}, "k1"))
	if len(sh.sent) != 2 || sh.sent[0] != "Solicitud de acceso|carla quiere entrar en acme" ||
		sh.sent[1] != "Solicitud de acceso|Nuevo dispositivo de ana en acme" {
		t.Fatalf("sent %q", sh.sent)
	}
	// The click opens the Equipo area on that team.
	if len(sh.clicks) != 2 {
		t.Fatalf("clicks %d", len(sh.clicks))
	}
	q := &QueueDispatcher{}
	a.SetDispatcher(q)
	sh.clicks[0]()
	q.Drain()
	if got := a.Router.Location(); got != TeamPathFor("h", "acme") {
		t.Errorf("click opened %q", got)
	}
	// Off: nothing.
	_ = a.Prefs.Update(func(s *Settings) { s.NotifyTeamPending = false })
	emit(teams([]string{"beto", "carla", "dani"}, "k1"))
	if len(sh.sent) != 2 {
		t.Errorf("notified while off: %q", sh.sent)
	}
	if !DefaultSettings.NotifyTeamPending {
		t.Error("NotifyTeamPending must default on")
	}
	// Badge helpers.
	a.Live.Teams = teams([]string{"beto"}, "k1")
	if n := TeamAttention(a.Live); n != 2 || !a.Live.HasTeams() {
		t.Errorf("team attention %d", n)
	}
	reqs := AccessRequests(a.Live, "other")
	if len(reqs) != 0 {
		t.Errorf("host filter %v", reqs)
	}
}

func TestDropHandlersNewestFirst(t *testing.T) {
	a := NewContext(context.Background(), nil, nil)
	var got []string
	offA := a.OnFileDrop(func(p []string) bool { got = append(got, "a:"+p[0]); return true })
	offB := a.OnFileDrop(func(p []string) bool { got = append(got, "b:"+p[0]); return false })
	if !a.DropFiles([]string{"/x.json"}) {
		t.Fatal("not taken")
	}
	if len(got) != 2 || got[0] != "b:/x.json" || got[1] != "a:/x.json" {
		t.Errorf("order %q", got)
	}
	offA()
	got = nil
	if a.DropFiles([]string{"/y"}) || len(got) != 1 {
		t.Errorf("after off: %q", got)
	}
	offB()
	if a.DropFiles([]string{"/z"}) || a.DropFiles(nil) {
		t.Error("taken with no handler")
	}
}
