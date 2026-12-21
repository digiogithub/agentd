package app

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/backend/fake"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

func TestBatchCoalescesPushes(t *testing.T) {
	q := &QueueDispatcher{}
	var got [][]int
	b := NewBatch(q.Update, func(items []int) { got = append(got, items) })
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Add(1)
		go func() { defer wg.Done(); b.Push(i) }()
	}
	wg.Wait()
	q.Drain()
	if len(got) != 1 || len(got[0]) != 100 {
		t.Errorf("batches %d", len(got))
	}
}

func TestPermissionDetection(t *testing.T) {
	f := fake.New()
	perm := f.View("claude@webapp")
	if !IsPermission(perm) || AllowOption(perm).ID != "w1" || DenyOption(perm).ID != "w3" {
		t.Errorf("claude@webapp permission: %v %+v %+v", IsPermission(perm), AllowOption(perm), DenyOption(perm))
	}
	q := f.View("codex@api")
	if IsPermission(q) || !Pending(q) {
		t.Errorf("codex@api is a question with options")
	}
	if IsPermission(f.View("pando@agentd")) || Pending(f.View("pando@agentd")) {
		t.Error("working session pending")
	}
	yn := &proto.View{Dialog: &proto.ViewDialog{Question: "Continue?"}, Options: []proto.ViewOption{{ID: "y", Label: "y", Kind: "yesno"}}}
	if !IsPermission(yn) {
		t.Error("yes/no menu is a permission")
	}
}

func TestGroupOf(t *testing.T) {
	cases := map[string]Group{"waiting": GroupNeedsAnswer, "working": GroupWorking, "starting": GroupWorking, "idle": GroupDone, "exited": GroupDone}
	for st, g := range cases {
		if got := GroupOf(backend.Session{Status: st}, nil); got != g {
			t.Errorf("%s: %d, want %d", st, got, g)
		}
	}
}

func TestFormat(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{10 * time.Second: "ahora", 3 * time.Minute: "hace 3 min", 2 * time.Hour: "hace 2 h",
		26 * time.Hour: "hace 1 día", 50 * time.Hour: "hace 2 días"} {
		if got := RelativeTime(now.Add(-d), now); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
	if Plural(1, "sesión", "sesiones") != "1 sesión" || Plural(7, "sesión", "sesiones") != "7 sesiones" {
		t.Error("plural")
	}
	s := backend.Session{HostID: "estudio", Source: backend.SourceAgentd, Name: "codex@api", Harness: "codex"}
	if AvatarLetter(s) != "X" || SessionTitle(s) != "codex@api" {
		t.Error("avatar/title")
	}
	if SessionTitle(backend.Session{Source: backend.SourceZellij, Name: "main"}) != "zellij · main" {
		t.Error("mux title")
	}
	p := SessionPath(s)
	if p != "/agents/s/estudio/agentd/codex@api" {
		t.Errorf("path %q", p)
	}
	if SessionKeyFromRoute("estudio", "agentd", "codex@api") != s.Key() {
		t.Error("key from route")
	}
}

func TestConflictViewAndHostKey(t *testing.T) {
	f := fake.New()
	s, _ := f.SessionByName("codex@api")
	_, err := f.Act(context.Background(), s, proto.ActArgs{Name: s.Name, Action: "choose", OptionID: "a1", Revision: 1, Epoch: fake.Epoch})
	if proto.CodeOf(err) != proto.CodeConflict {
		t.Fatalf("err %v", err)
	}
	if v := ConflictView(err); v == nil || v.Revision != 57 {
		t.Errorf("conflict view %+v", v)
	}
	if ErrorText(err) != "El menú cambió: revisa la pregunta actualizada" {
		t.Errorf("text %q", ErrorText(err))
	}
	if HostKeyFingerprint(&backend.HostKeyError{Fingerprint: "SHA256:x"}) != "SHA256:x" || HostKeyFingerprint(errors.New("x")) != "" {
		t.Error("host key fingerprint")
	}
}

func TestPrefsPersist(t *testing.T) {
	p := filepath.Join(t.TempDir(), "d", "settings.json")
	a := NewPrefs(p)
	if !a.Get().NotifyWaiting || a.Get().Theme != kit.ModeDark {
		t.Errorf("defaults %+v", a.Get())
	}
	if err := a.Update(func(s *Settings) { s.NotifyExit, s.Theme = true, kit.ModeLight }); err != nil {
		t.Fatal(err)
	}
	b := NewPrefs(p)
	if !b.Get().NotifyExit || b.Get().Theme != kit.ModeLight {
		t.Errorf("reloaded %+v", b.Get())
	}
}

// Chat fonts and line spacing: defaults, known values, unknown fallbacks,
// persistence.
func TestChatReadingPrefs(t *testing.T) {
	var s Settings
	if s.ChatFontOrDefault() != ChatFontSans || s.ChatLineHeightOrDefault() != ChatLineNormal || s.ChatLineScale() != 1 {
		t.Errorf("defaults %q %q %v", s.ChatFontOrDefault(), s.ChatLineHeightOrDefault(), s.ChatLineScale())
	}
	s.ChatFont, s.ChatLineHeight = "comic", "huge"
	if s.ChatFontOrDefault() != ChatFontSans || s.ChatLineHeightOrDefault() != ChatLineNormal || s.ChatLineScale() != 1 {
		t.Errorf("unknown values %q %q", s.ChatFontOrDefault(), s.ChatLineHeightOrDefault())
	}
	for _, f := range ChatFonts {
		s.ChatFont = f
		if s.ChatFontOrDefault() != f {
			t.Errorf("font %q -> %q", f, s.ChatFontOrDefault())
		}
	}
	if got := ChatFamily(ChatFontLegible); got != kit.FontLegible+", sans-serif" {
		t.Errorf("legible family %q", got)
	}
	if got := ChatFamily(ChatFontReading); got != kit.FontReading+", serif" {
		t.Errorf("reading family %q", got)
	}
	s.ChatLineHeight = ChatLineCompact
	compact := s.ChatLineScale()
	s.ChatLineHeight = ChatLineWide
	if wide := s.ChatLineScale(); !(compact < 1 && wide > 1) {
		t.Errorf("scales compact %v wide %v", compact, wide)
	}

	p := filepath.Join(t.TempDir(), "settings.json")
	a := NewPrefs(p)
	if err := a.Update(func(s *Settings) { s.ChatFont, s.ChatLineHeight = ChatFontReading, ChatLineWide }); err != nil {
		t.Fatal(err)
	}
	if got := NewPrefs(p).Get(); got.ChatFont != ChatFontReading || got.ChatLineHeight != ChatLineWide {
		t.Errorf("reloaded %+v", got)
	}
}

type fakeShell struct {
	focused bool
	sent    []string
	clicks  []func()
}

func (f *fakeShell) Notify(id, title, body string, onClick func()) {
	f.sent = append(f.sent, title+"|"+body)
	f.clicks = append(f.clicks, onClick)
}
func (f *fakeShell) Focused() bool { return f.focused }

func TestNotifierTransitions(t *testing.T) {
	a := NewContext(context.Background(), nil, nil)
	sh := &fakeShell{}
	a.SetShell(sh)
	n := StartNotifier(a)
	now := time.Now()
	n.Now = func() time.Time { return now }
	s := backend.Session{HostID: "h", Source: backend.SourceAgentd, Name: "claude@x", Status: "working"}
	emit := func(st string) {
		prev := a.Live.Sessions
		next := s
		next.Status = st
		a.Live.Sessions = []backend.Session{next}
		if prev == nil {
			prev = []backend.Session{}
		}
		for _, fn := range a.Live.OnSessions {
			fn(prev, a.Live.Sessions)
		}
	}
	a.Live.Sessions = []backend.Session{s}
	emit("waiting")
	emit("working")
	emit("idle")
	emit("working")
	emit("idle") // within 30 s: grouped
	emit("exited")
	if len(sh.sent) != 2 || sh.sent[0] != "claude@x|Espera tu respuesta" || sh.sent[1] != "claude@x|Turno terminado" {
		t.Errorf("sent %q", sh.sent)
	}
	// Muted sessions and a focused window get nothing.
	_ = a.Prefs.Update(func(st *Settings) { st.Muted = []Mute{{Session: s.Key(), Until: now.Add(time.Hour)}} })
	emit("waiting")
	sh.focused = true
	_ = a.Prefs.Update(func(st *Settings) { st.Muted = nil })
	emit("working")
	emit("waiting")
	if len(sh.sent) != 2 {
		t.Errorf("sent %q", sh.sent)
	}
}

func TestNotifierBoards(t *testing.T) {
	a := NewContext(context.Background(), nil, nil)
	sh := &fakeShell{}
	a.SetShell(sh)
	n := StartNotifier(a)
	now := time.Now()
	n.Now = func() time.Time { return now }
	task := func(st string) proto.Task {
		return proto.Task{ID: "t1", Title: "Prueba del relay", Status: st, Note: "falta el token"}
	}
	board := func(tasks []proto.Task, qs ...proto.BoardQuestion) []backend.HostBoard {
		return []backend.HostBoard{{HostID: "h", Board: proto.BoardResult{Sessions: []proto.BoardSession{
			{Name: "codex@relay", Status: "idle", Tasks: tasks, Questions: qs}}}}}
	}
	var prev []backend.HostBoard
	emit := func(next []backend.HostBoard) {
		for _, fn := range a.Live.OnBoards {
			fn(prev, next)
		}
		prev = next
	}
	q := proto.BoardQuestion{ID: 7, Body: "¿Migro ahora?", Options: []string{"Sí", "No"}}
	emit(board([]proto.Task{task(proto.TaskBlocked)}, q)) // first board: baseline only
	emit(board([]proto.Task{task(proto.TaskBlocked)}, q))
	if len(sh.sent) != 0 {
		t.Fatalf("baseline notified: %q", sh.sent)
	}
	emit(board([]proto.Task{task(proto.TaskInProgress)}))
	emit(board([]proto.Task{task(proto.TaskBlocked)}, proto.BoardQuestion{ID: 8, Body: "¿Y los tests?"}))
	want := []string{"codex@relay pregunta|¿Y los tests?", "codex@relay · tarea bloqueada|Prueba del relay · falta el token"}
	if len(sh.sent) != 2 || sh.sent[0] != want[0] || sh.sent[1] != want[1] {
		t.Errorf("sent %q, want %q", sh.sent, want)
	}
	// A question opens the agent's questions screen; a blocked task the Panel.
	q2 := &QueueDispatcher{}
	a.SetDispatcher(q2)
	for i, want := range []string{AgentQuestionsPath("h", "codex@relay"), PanelPath} {
		sh.clicks[i]()
		q2.Drain()
		if got := a.Router.Location(); got != want {
			t.Errorf("click %d opened %q, want %q", i, got, want)
		}
	}
	// Settings off and mutes silence them.
	_ = a.Prefs.Update(func(st *Settings) { st.NotifyQuestion, st.NotifyBlocked = false, false })
	emit(board([]proto.Task{task(proto.TaskInProgress)}))
	emit(board([]proto.Task{task(proto.TaskBlocked)}, proto.BoardQuestion{ID: 9, Body: "¿Otra?"}))
	_ = a.Prefs.Update(func(st *Settings) {
		st.NotifyQuestion, st.NotifyBlocked = true, true
		st.Muted = []Mute{{Session: BoardSessionKey("h", "codex@relay"), Until: now.Add(time.Hour)}}
	})
	emit(board([]proto.Task{task(proto.TaskInProgress)}))
	emit(board([]proto.Task{task(proto.TaskBlocked)}, proto.BoardQuestion{ID: 10, Body: "¿Una más?"}))
	if len(sh.sent) != 2 {
		t.Errorf("silenced notifications sent: %q", sh.sent)
	}
	if !DefaultSettings.NotifyQuestion || !DefaultSettings.NotifyBlocked {
		t.Errorf("defaults %+v", DefaultSettings)
	}
}

func TestNotifierGroupRequests(t *testing.T) {
	a := NewContext(context.Background(), nil, nil)
	sh := &fakeShell{}
	a.SetShell(sh)
	StartNotifier(a)
	teams := func(pending ...string) []backend.HostTeam {
		g := proto.TeamGroup{Name: "backend", Display: "Backend", Owners: []string{"jose"}, Members: []string{"jose"}}
		for _, u := range pending {
			g.Pending = append(g.Pending, proto.TeamGroupRequest{User: u, Request: "h-" + u})
		}
		other := proto.TeamGroup{Name: "docs", Owners: []string{"ana"}, Members: []string{"ana"},
			Pending: []proto.TeamGroupRequest{{User: "carla", Request: "h-c"}}}
		return []backend.HostTeam{{HostID: "h", Status: backend.TeamStatus{TeamStatus: proto.TeamStatus{Team: "acme"}},
			Groups: &proto.TeamGroupsResult{Team: "acme", Groups: []proto.TeamGroup{g, other}, Self: proto.TeamGroupSelf{User: "jose"}}}}
	}
	var prev []backend.HostTeam
	emit := func(next []backend.HostTeam) {
		for _, fn := range a.Live.OnTeams {
			fn(prev, next)
		}
		prev = next
	}
	emit(nil)
	emit(teams("ana")) // a team that was not listed: baseline
	emit(teams("ana")) // unchanged
	if len(sh.sent) != 0 {
		t.Fatalf("baseline notified: %q", sh.sent)
	}
	emit(teams("ana", "beto"))
	if len(sh.sent) != 1 || sh.sent[0] != "Solicitud de grupo|@beto quiere entrar en «Backend»" {
		t.Fatalf("sent %q", sh.sent)
	}
	// The request of a group ana owns (carla in docs) never notified.
	emit(teams())
	emit(teams("beto"))
	if len(sh.sent) != 2 {
		t.Fatalf("sent %q", sh.sent)
	}
}

func TestNotifierTeamAsks(t *testing.T) {
	a := NewContext(context.Background(), nil, nil)
	sh := &fakeShell{}
	a.SetShell(sh)
	n := StartNotifier(a)
	now := time.Now()
	n.Now = func() time.Time { return now }
	mk := func(id, role, from, state string) backend.HostAsk {
		return backend.HostAsk{Role: role, AskInfo: team.AskInfo{AskStatement: team.AskStatement{Ask: id, From: from, To: "@jose",
			Question: "¿Puedo  tocar\nel índice?"}, State: state}}
	}
	teams := func(asks ...backend.HostAsk) []backend.HostTeam {
		return []backend.HostTeam{{HostID: "h", Status: backend.TeamStatus{TeamStatus: proto.TeamStatus{Team: "acme"}}, Asks: asks}}
	}
	var prev []backend.HostTeam
	emit := func(next []backend.HostTeam) {
		for _, fn := range a.Live.OnTeams {
			fn(prev, next)
		}
		prev = next
	}
	rev := mk("a1", backend.AskRoleReviewer, "ana/claude@db", team.AskPendingReviewer)
	emit(nil)        // first load: baseline only
	emit(teams(rev)) // a team that was not listed: baseline
	emit(teams(rev)) // unchanged
	if len(sh.sent) != 0 {
		t.Fatalf("baseline notified: %q", sh.sent)
	}
	own := mk("a2", backend.AskRoleOwner, "jose/pando@agentd", team.AskPendingOwner)
	own.Review = &team.SignedReview{ReviewStatement: team.ReviewStatement{Reviewer: "beto", Decision: team.DecisionChanges}}
	rev2 := mk("a3", backend.AskRoleReviewer, "carla/codex@api", team.AskPendingReviewer)
	emit(teams(rev, rev2, own))
	want := []string{"carla te pide una revisión|¿Puedo tocar el índice?",
		"pando@agentd · respuesta pendiente de confirmar|beto pidió cambios · ¿Puedo tocar el índice?"}
	if len(sh.sent) != 2 || sh.sent[0] != want[0] || sh.sent[1] != want[1] {
		t.Fatalf("sent %q, want %q", sh.sent, want)
	}
	// A review opens the Panel; my agent's ask opens its questions screen.
	qd := &QueueDispatcher{}
	a.SetDispatcher(qd)
	for i, want := range []string{PanelPath, AgentQuestionsPath("h", "pando@agentd")} {
		sh.clicks[i]()
		qd.Drain()
		if got := a.Router.Location(); got != want {
			t.Errorf("click %d opened %q, want %q", i, got, want)
		}
	}
	// owner_first: the question before review.
	pre := mk("a4", backend.AskRoleOwner, "jose/claude@docs", team.AskPendingOwnerPre)
	emit(teams(rev, rev2, own, pre))
	if len(sh.sent) != 3 || sh.sent[2] != "claude@docs quiere hacer una consulta|¿Puedo tocar el índice?" {
		t.Fatalf("sent %q", sh.sent)
	}
	// An ask that is not waiting for me (another state), a closed list, the
	// setting off and the owner's mute send nothing.
	emit(teams(mk("a5", backend.AskRoleOwner, "jose/pando@agentd", team.AskPendingReviewer)))
	_ = a.Prefs.Update(func(st *Settings) { st.NotifyQuestion = false })
	emit(teams(mk("a6", backend.AskRoleReviewer, "ana/claude@db", team.AskPendingReviewer)))
	_ = a.Prefs.Update(func(st *Settings) {
		st.NotifyQuestion = true
		st.Muted = []Mute{{Session: BoardSessionKey("h", "pando@agentd"), Until: now.Add(time.Hour)}}
	})
	emit(teams(mk("a7", backend.AskRoleOwner, "jose/pando@agentd", team.AskPendingOwner)))
	if len(sh.sent) != 3 {
		t.Errorf("silenced notifications sent: %q", sh.sent)
	}
}

func TestNotifierTeamMessages(t *testing.T) {
	a := NewContext(context.Background(), nil, nil)
	sh := &fakeShell{}
	a.SetShell(sh)
	n := StartNotifier(a)
	n.Now = time.Now
	msg := func(id int64, user string) proto.BoardTeamMessage {
		return proto.BoardTeamMessage{ID: id, Team: "acme", FromUser: user, Body: "hola"}
	}
	board := func(ms ...proto.BoardTeamMessage) []backend.HostBoard {
		return []backend.HostBoard{{HostID: "h", Board: proto.BoardResult{Sessions: []proto.BoardSession{}, TeamMessages: ms}}}
	}
	var prev []backend.HostBoard
	emit := func(next []backend.HostBoard) {
		for _, fn := range a.Live.OnBoards {
			fn(prev, next)
		}
		prev = next
	}
	emit(board(msg(1, "ana"))) // first board: baseline
	emit(board(msg(1, "ana")))
	if len(sh.sent) != 0 {
		t.Fatalf("baseline notified: %q", sh.sent)
	}
	emit(board(msg(1, "ana"), msg(2, "beto")))
	if len(sh.sent) != 1 || sh.sent[0] != "Mensaje de equipo|beto te escribe en acme" {
		t.Fatalf("sent %q", sh.sent)
	}
	qd := &QueueDispatcher{}
	a.SetDispatcher(qd)
	sh.clicks[0]()
	qd.Drain()
	if got := a.Router.Location(); got != PanelPath {
		t.Errorf("click opened %q, want the Panel", got)
	}
	// Answered ones are not new; the setting off silences.
	emit(board(msg(2, "beto")))
	_ = a.Prefs.Update(func(st *Settings) { st.NotifyQuestion = false })
	emit(board(msg(2, "beto"), msg(3, "carla")))
	if len(sh.sent) != 1 {
		t.Errorf("silenced notification sent: %q", sh.sent)
	}
}

func TestNotifierApprovals(t *testing.T) {
	a := NewContext(context.Background(), nil, nil)
	sh := &fakeShell{}
	a.SetShell(sh)
	n := StartNotifier(a)
	n.Now = time.Now
	board := func(as ...proto.BoardApproval) []backend.HostBoard {
		return []backend.HostBoard{{HostID: "h", Board: proto.BoardResult{Sessions: []proto.BoardSession{}, Approvals: as}}}
	}
	var prev []backend.HostBoard
	emit := func(next []backend.HostBoard) {
		for _, fn := range a.Live.OnBoards {
			fn(prev, next)
		}
		prev = next
	}
	ap := func(id string) proto.BoardApproval { return proto.BoardApproval{ID: id, Session: "claude@x"} }
	emit(board(ap("a1"))) // baseline
	emit(board(ap("a1")))
	if len(sh.sent) != 0 {
		t.Fatalf("baseline notified: %q", sh.sent)
	}
	emit(board(ap("a1"), ap("a2")))
	if len(sh.sent) != 1 || sh.sent[0] != "Aprobación pendiente|claude@x · apruébala en tu móvil" {
		t.Fatalf("sent %q", sh.sent)
	}
}
