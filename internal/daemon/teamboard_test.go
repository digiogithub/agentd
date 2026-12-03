package daemon_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

// TestTeamBoardTwoDaemons: a joined session with cap board that sets its tasks
// shows on the other daemon's team_board; a session without the cap or not
// joined never does; no screen text, preview or cwd leaves the daemon.
func TestTeamBoardTwoDaemons(t *testing.T) {
	bootstrap := startRealHub(t)
	a := startChannelDaemon(t)
	ca := a.dial(t)
	if _, err := ca.TeamJoinLink(proto.TeamJoinLinkArgs{Link: bootstrap, User: "ana", Display: "Ana"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "ana pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	admin := testDeviceKey(t, "ana-desktop")
	ana := team.Member{User: "ana", Display: "Ana", Role: team.RoleAdmin, Hosts: []team.Host{{Key: hostKeyOf(t, a), Label: "box-a"}},
		Devices: []team.Device{deviceEntry(t, admin, "ana-desktop", true)}}
	body := team.RosterBody{Team: "acme", Version: 1, Name: "Acme", Members: []team.Member{ana},
		Channels: []team.Channel{{Name: "backend"}}}
	g := signRoster(t, admin, body, team.GenesisPrev)
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g), Body: g.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "ana online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 1 })
	inv, err := ca.TeamInvite(proto.TeamInviteArgs{Role: "member", TTL: "5m"})
	if err != nil {
		t.Fatal(err)
	}
	b := startChannelDaemon(t)
	cb := b.dial(t)
	if _, err := cb.TeamJoinLink(proto.TeamJoinLinkArgs{Link: inv.Link, User: "beto", Display: "Beto"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, cb, "beto pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	body.Version = 2
	body.Members = append(body.Members, team.Member{User: "beto", Display: "Beto", Role: team.RoleMember,
		Hosts: []team.Host{{Key: hostKeyOf(t, b), Label: "box-b"}}})
	g2 := signRoster(t, admin, body, hashOf(t, g))
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g2), Body: g2.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, cb, "beto online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })
	waitTeam(t, ca, "ana v2", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })

	for _, n := range []string{"api", "nocap", "lone"} {
		catSession(t, ca, n)
	}
	catSession(t, cb, "db")
	join := func(c *client.Client, name string, caps ...string) {
		t.Helper()
		if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: name, TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"}, Caps: caps}}); err != nil {
			t.Fatalf("join %s: %v", name, err)
		}
	}
	join(ca, "api", "post", "board")
	join(ca, "nocap", "post")
	join(cb, "db", "post", "board")

	sub, err := b.dial(t).Subscribe(proto.SubscribeArgs{Kinds: []string{proto.EvTeamBoard}}, 16)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Screen text and a task note: the screen text must never leave the host.
	const screenText = "SCREENONLYTEXT42"
	if err := ca.Type(proto.TypeArgs{Name: "api", Text: screenText, Submit: true}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"api", "nocap", "lone"} {
		sc := dialAsSrv(t, a.sock, a.srv, n)
		if _, err := sc.TasksSet([]proto.Task{{ID: "t1", Title: "work of " + n, Status: proto.TaskInProgress}, {ID: "t2", Title: "later", Status: proto.TaskPending}}); err != nil {
			t.Fatal(err)
		}
	}
	dbc := dialAsSrv(t, b.sock, b.srv, "db")
	if _, err := dbc.TasksSet([]proto.Task{{ID: "d1", Title: "migrate", Status: proto.TaskBlocked}}); err != nil {
		t.Fatal(err)
	}

	var res proto.TeamBoardResult
	testutil.WaitFor(t, 10*time.Second, func() bool {
		var err error
		res, err = cb.TeamBoard(proto.TeamBoardArgs{})
		return err == nil && boardHas(res, "ana", "api") && boardHas(res, "beto", "db")
	}, "ana/api on beto's board", func() string { b, _ := json.Marshal(res); return string(b) })

	if boardHas(res, "ana", "nocap") || boardHas(res, "ana", "lone") {
		t.Fatalf("sessions without cap board or not joined must not appear: %+v", res)
	}
	for _, m := range res.Members {
		for _, s := range m.Sessions {
			if m.User == "ana" && (len(s.Tasks) != 2 || s.Counts.InProgress != 1 || s.Counts.Pending != 1 || s.Tasks[0].Title != "work of api" ||
				len(s.Channels) != 1 || s.Channels[0] != "backend") {
				t.Fatalf("ana/api row %+v", s)
			}
		}
	}
	raw, _ := json.Marshal(res)
	ls, _ := ca.Ls()
	for _, si := range ls {
		if si.Name == "api" && !strings.Contains(si.Preview, screenText) {
			t.Logf("note: api preview is %q", si.Preview)
		}
	}
	for _, leak := range []string{screenText, "preview", "cwd"} {
		if strings.Contains(string(raw), `"`+leak+`"`) || (leak == screenText && strings.Contains(string(raw), leak)) {
			t.Fatalf("board leaks %q: %s", leak, raw)
		}
	}
	if res.Digest == "" || res.Team != "acme" {
		t.Fatalf("digest/team: %+v", res)
	}
	if nm, err := cb.TeamBoard(proto.TeamBoardArgs{SinceDigest: res.Digest}); err != nil || !nm.NotModified || len(nm.Members) != 0 {
		t.Fatalf("not_modified: %+v %v", nm, err)
	}

	// The hub's board.changed reached beto's daemon as team.board.
	got := false
	deadline := time.After(5 * time.Second)
	for !got {
		select {
		case ev := <-sub.Events:
			if ev.Kind == proto.EvTeamBoard {
				var d proto.TeamBoardEventData
				if json.Unmarshal(ev.Data, &d) != nil || d.Team != "acme" || d.Digest == "" {
					t.Fatalf("team.board data %s", ev.Data)
				}
				got = true
			}
		case <-deadline:
			t.Fatal("no team.board event")
		}
	}

	// A session is not allowed to read the team board.
	if _, err := dialAsSrv(t, b.sock, b.srv, "db").TeamBoard(proto.TeamBoardArgs{}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("session team_board: %v", err)
	}

	// Leaving removes the session from the other daemon's board.
	if _, err := ca.TeamLeave(proto.TeamLeaveArgs{Name: "api"}); err != nil {
		t.Fatal(err)
	}
	testutil.WaitFor(t, 10*time.Second, func() bool {
		r, err := cb.TeamBoard(proto.TeamBoardArgs{})
		return err == nil && !boardHas(r, "ana", "api")
	}, "api gone after leave", func() string { return "" })
}

func boardHas(r proto.TeamBoardResult, user, session string) bool {
	for _, m := range r.Members {
		if m.User != user {
			continue
		}
		for _, s := range m.Sessions {
			if s.Name == session {
				return true
			}
		}
	}
	return false
}
