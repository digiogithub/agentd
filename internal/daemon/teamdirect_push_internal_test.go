package daemon

import (
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/notify"
	"github.com/digiogithub/agentd/internal/proto"
)

func TestPushTeamDirect(t *testing.T) {
	f := newFakeFCM(t)
	s := pushServer(t, f, func(c *config.PushConfig) { c.On = []string{"question", "team_direct"} })
	if _, err := s.pushRegister(humanCaller, proto.PushRegisterArgs{Token: "DATA", Platform: "android", Name: "p", HostRef: "r", Mode: "data"}); err != nil {
		t.Fatal(err)
	}
	register(t, s, "NOTIF")
	from := "team:acme/beto/claude@db"
	// A local message to the human, or a team message to a session: no push.
	s.bus.publish(proto.EvMailQueued, "", "a@x", "human:me", map[string]any{"id": 1, "from": "a@x", "to": "human:me"})
	s.bus.publish(proto.EvMailQueued, "s1", from, "s1", map[string]any{"id": 2, "from": from, "to": "s1"})
	s.bus.publish(proto.EvMailQueued, "", from, "human:me", map[string]any{"id": 9, "from": from, "to": "human:me"})
	ms := f.wait(t, 2)
	time.Sleep(100 * time.Millisecond)
	if f.count() != 2 {
		t.Fatalf("messages = %d, want 2", f.count())
	}
	bt := byToken(ms)
	n := bt["NOTIF"][0]["notification"].(map[string]any)
	d := bt["NOTIF"][0]["data"].(map[string]any)
	if n["title"] != "beto te escribe" || n["body"] != "hst · equipo acme" {
		t.Fatalf("notification %v", n)
	}
	if d["v"] != "1" || d["host"] != "hst" || d["host_ref"] != "ref1" && d["host_ref"] != "" || d["reason"] != "team_direct" || d["team"] != "acme" ||
		d["message_id"] != "9" || d["link"] == "" {
		t.Fatalf("data %v", d)
	}
	dd := bt["DATA"][0]["data"].(map[string]any)
	if dd["title"] != "beto te escribe" || dd["tag"] != "hst/team/acme/direct/beto/team_direct" {
		t.Fatalf("data-mode %v", dd)
	}
	// Assign or dismiss withdraws it for data tokens.
	s.pushd.resolve(teamDirectPushKey("acme", "beto"), 9, proto.PushTeamDirect)
	ms = f.wait(t, 3)
	rd := byToken(ms)["DATA"][1]["data"].(map[string]any)
	if rd["reason"] != "resolved" || rd["resolves"] != "team_direct" || rd["message_id"] != "9" || rd["team"] != "acme" {
		t.Fatalf("resolved %v", rd)
	}
}

func TestNotifyTeamDirect(t *testing.T) {
	from := "team:acme/beto/claude@db"
	ev := proto.Event{Kind: proto.EvMailQueued, Time: time.Now(), Data: []byte(`{"id":5,"from":"` + from + `","to":"human:me"}`)}
	ne, ok := notifyEvent(ev, func(id int64) string { return "hello" })
	if !ok || ne.Reason != notify.TeamDirect || ne.User != "beto" || ne.Team != "acme" || ne.Text != "hello" {
		t.Fatalf("event %+v ok=%v", ne, ok)
	}
	if got := notify.Message(ne); got != "beto wrote to you in team acme" {
		t.Fatalf("message %q", got)
	}
	for _, d := range []string{`{"id":5,"from":"a@x","to":"human:me"}`, `{"id":5,"from":"` + from + `","to":"s1"}`,
		`{"id":5,"from":"` + from + `","to":"human:me","kind":"team_notice"}`} {
		if _, ok := notifyEvent(proto.Event{Kind: proto.EvMailQueued, Data: []byte(d)}, nil); ok {
			t.Fatalf("event %s must not notify", d)
		}
	}
	if cfg := config.Default(); !contains2(cfg.Push.On, "team_direct") && !contains2(config.DefaultPushOn, "team_direct") ||
		!contains2(config.DefaultDaemonNotifyOn, "team_direct") {
		t.Fatal("team_direct missing from the default on lists")
	}
}

func contains2(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
