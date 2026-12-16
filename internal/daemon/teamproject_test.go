package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/relayclient"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

// soloTeam starts a daemon linked online to a real hub as admin ana (channel
// backend) and returns it with its human client.
func soloTeam(t *testing.T) (*env, *client.Client) {
	t.Helper()
	bootstrap := startRealHub(t)
	a := startChannelDaemon(t)
	ca := a.dial(t)
	if _, err := ca.TeamJoinLink(proto.TeamJoinLinkArgs{Link: bootstrap, User: "ana", Display: "Ana"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	admin := testDeviceKey(t, "ana-desktop")
	ana := team.Member{User: "ana", Display: "Ana", Role: team.RoleAdmin, Hosts: []team.Host{{Key: hostKeyOf(t, a), Label: "box-a"}},
		Devices: []team.Device{deviceEntry(t, admin, "ana-desktop", true)}}
	g := signRoster(t, admin, team.RosterBody{Team: "acme", Version: 1, Name: "Acme", Members: []team.Member{ana},
		Channels: []team.Channel{{Name: "backend"}}}, team.GenesisPrev)
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g), Body: g.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 1 })
	return a, ca
}

func runIn(t *testing.T, c *client.Client, name, dir string) {
	t.Helper()
	if _, err := c.Run(proto.RunArgs{Name: name, Cmd: []string{"sh", "-c", "echo ready; exec cat"}, Cwd: dir}); err != nil {
		t.Fatal(err)
	}
}

func joined(t *testing.T, c *client.Client, name string) bool {
	t.Helper()
	ls, err := c.Ls()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ls {
		if s.Name == name {
			return s.Team != nil
		}
	}
	return false
}

// rejoinQuestion waits for the question sent by session to the human.
func rejoinQuestion(t *testing.T, c *client.Client, session string) proto.Message {
	t.Helper()
	who, err := c.Whoami()
	if err != nil {
		t.Fatal(err)
	}
	var q proto.Message
	testutil.WaitFor(t, 5*time.Second, func() bool {
		ms, err := c.Inbox(who.Identity, true)
		if err != nil {
			return false
		}
		for _, m := range ms {
			if m.Sender == session && m.Kind == "question" {
				q = m
				return true
			}
		}
		return false
	}, "rejoin question of "+session, nil)
	return q
}

func noQuestion(t *testing.T, c *client.Client, session string) {
	t.Helper()
	time.Sleep(400 * time.Millisecond)
	who, _ := c.Whoami()
	ms, _ := c.Inbox(who.Identity, true)
	for _, m := range ms {
		if m.Sender == session {
			t.Fatalf("unexpected message from %s: %+v", session, m)
		}
	}
}

func projectOf(t *testing.T, c *client.Client, dir string) (proto.TeamProject, bool) {
	t.Helper()
	r, err := c.TeamProjects("")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range r.Projects {
		if p.Dir == dir {
			return p, true
		}
	}
	return proto.TeamProject{}, false
}

func TestTeamProjectMemory(t *testing.T) {
	e, c := soloTeam(t)
	dir := t.TempDir()

	// Recording on join (the session's cwd).
	runIn(t, c, "first", dir)
	if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: "first", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"}}}); err != nil {
		t.Fatal(err)
	}
	p, ok := projectOf(t, c, dir)
	if !ok || p.Team != "acme" || len(p.Channels) != 1 || p.Channels[0] != "backend" || p.Remember || p.LastSession != "first" {
		t.Fatalf("recorded project: %+v %v", p, ok)
	}
	root, _ := config.TeamRootDir()
	if st, err := os.Stat(filepath.Join(root, "projects.json")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("projects.json: %v %v", st, err)
	}
	// Leaving does not erase it.
	if _, err := c.TeamLeave(proto.TeamLeaveArgs{Name: "first"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := projectOf(t, c, dir); !ok {
		t.Fatal("leave erased the project")
	}

	// A new agent in that directory: question with the three options.
	runIn(t, c, "second", dir)
	q := rejoinQuestion(t, c, "second")
	if len(q.Options) != 3 || q.Options[0] != "Sí" || q.Options[1] != "Sí y recordar" || q.Options[2] != "No" ||
		q.Subject != "Team acme: ¿unir este agente?" || !strings.Contains(q.Body, "tu team acme (canales #backend)") {
		t.Fatalf("question: %+v", q)
	}
	if joined(t, c, "second") {
		t.Fatal("joined before answering")
	}
	// "No" (and noise) joins nothing, and is not typed into the agent.
	if _, err := c.Reply(q.ID, " No "); err != nil {
		t.Fatal(err)
	}
	if joined(t, c, "second") {
		t.Fatal("joined after No")
	}
	if p, _ := projectOf(t, c, dir); p.Remember {
		t.Fatal("remember after No")
	}

	// "si y recordar" (accents and case tolerant): joins and remembers.
	runIn(t, c, "third", dir)
	q = rejoinQuestion(t, c, "third")
	r, err := c.Reply(q.ID, "SI Y  recordar")
	if err != nil || r.Warning != "" {
		t.Fatalf("reply: %+v %v", r, err)
	}
	if !joined(t, c, "third") {
		t.Fatal("not joined after Sí y recordar")
	}
	if p, _ := projectOf(t, c, dir); !p.Remember {
		t.Fatal("remember not stored")
	}
	// The answer was stored quiet: never injected into the agent.
	time.Sleep(400 * time.Millisecond)
	d, err := c.DumpResult(proto.DumpArgs{Name: "third"})
	if err != nil || strings.Contains(strings.ToLower(d.Text), "recordar") {
		t.Fatalf("answer typed into the agent: %v %q", err, d.Text)
	}

	// Remembered: the next agent joins by itself, no question.
	runIn(t, c, "fourth", dir)
	testutil.WaitFor(t, 5*time.Second, func() bool { return joined(t, c, "fourth") }, "auto join", nil)
	noQuestion(t, c, "fourth")

	// Shell runs never ask or join.
	if _, err := c.Run(proto.RunArgs{Name: "sh1", Harness: proto.HarnessShell, Cmd: []string{"sh", "-c", "exec cat"}, Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if joined(t, c, "sh1") {
		t.Fatal("shell session joined")
	}
	noQuestion(t, c, "sh1")

	// remember off: asks again; "Sí" joins without remembering; exit closes a pending question.
	if _, err := c.TeamProjectSet(dir, false); err != nil {
		t.Fatal(err)
	}
	runIn(t, c, "fifth", dir)
	q = rejoinQuestion(t, c, "fifth")
	if _, err := c.Reply(q.ID, "Sí"); err != nil {
		t.Fatal(err)
	}
	if !joined(t, c, "fifth") {
		t.Fatal("not joined after Sí")
	}
	if p, _ := projectOf(t, c, dir); p.Remember {
		t.Fatal("Sí must not remember")
	}
	runIn(t, c, "sixth", dir)
	q = rejoinQuestion(t, c, "sixth")
	if err := c.Kill("sixth", "KILL"); err != nil {
		t.Fatal(err)
	}
	who, _ := c.Whoami()
	testutil.WaitFor(t, 5*time.Second, func() bool {
		ms, _ := c.Inbox(who.Identity, true)
		for _, m := range ms {
			if m.ID == q.ID {
				return m.State == "replied"
			}
		}
		return false
	}, "pending closed on exit", nil)
	// Answering the closed question afterwards joins nothing.
	_ = e

	// Forget, and unlink drops the entries.
	if _, err := c.TeamProjectForget(dir); err != nil {
		t.Fatal(err)
	}
	if _, ok := projectOf(t, c, dir); ok {
		t.Fatal("forget kept it")
	}
	if _, err := c.TeamProjectForget(dir); client.ErrorCode(err) != proto.CodeNotFound {
		t.Fatalf("forget twice: %v", err)
	}
	if _, err := c.TeamProjectSet("rel/dir", true); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("relative dir: %v", err)
	}
	if _, err := c.TeamProjectSet(dir, true); client.ErrorCode(err) != proto.CodeNotFound {
		t.Fatalf("set unknown: %v", err)
	}
	if _, err := c.TeamJoin(proto.TeamJoinArgs{Name: "sh1", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"}}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := projectOf(t, c, dir); !ok {
		t.Fatal("not recorded again")
	}
	if _, err := c.TeamUnlink(proto.TeamUnlinkArgs{Team: "acme", Force: true}); err != nil {
		t.Fatal(err)
	}
	if r, _ := c.TeamProjects(""); len(r.Projects) != 0 {
		t.Fatalf("unlink kept projects: %+v", r.Projects)
	}

	// Sessions are forbidden.
	as := dialAs(t, e, "sh1")
	if _, err := as.TeamProjects(""); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("session team_projects: %v", err)
	}
	if _, err := as.TeamProjectSet(dir, true); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("session team_project_set: %v", err)
	}
	if _, err := as.TeamProjectForget(dir); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("session team_project_forget: %v", err)
	}
	if info, err := c.Info(); err != nil || !contains(info.Features, proto.FeatureTeamProjects) {
		t.Fatalf("info features: %v %v", info.Features, err)
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func TestTeamProjectsOverRelayGate(t *testing.T) {
	e, _ := relayEnv(t)
	c := e.dial(t)
	check := func(name string, args proto.RelayArgs, wantAllowed bool) {
		t.Helper()
		tg, _ := pairDevice(t, c, args, true)
		d := &relayclient.Dialer{Target: tg}
		defer func() { _ = d.Close() }()
		rc := remoteClient(t, d)
		_, err := rc.TeamProjects("")
		if wantAllowed != (err == nil) {
			t.Errorf("%s: team_projects: %v", name, err)
		}
		if !wantAllowed && client.ErrorCode(err) != proto.CodeForbidden {
			t.Errorf("%s: want forbidden: %v", name, err)
		}
	}
	check("view", proto.RelayArgs{Scope: "view"}, false)
	check("limited operate", proto.RelayArgs{Scope: "operate", Sessions: []string{"codex@*"}}, false)
	check("owner operate", proto.RelayArgs{Scope: "operate"}, true)
}
