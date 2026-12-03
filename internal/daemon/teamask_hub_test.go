package daemon_test

import (
	"crypto/ecdsa"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
	"github.com/digiogithub/agentd/internal/testutil"
)

type askTeam struct {
	ca, cb  *client.Client
	api     *client.Client // ana's joined agent session "api"
	anaDev  *ecdsa.PrivateKey
	betoDev *ecdsa.PrivateKey
	rootA   string // ana daemon's team state root (audit.log)
}

// startAskTeam links two daemons (ana: admin, beto: member reviewing area db
// with a device) to the real hub with the given policy, and joins ana's cat
// session "api" with caps post and ask; api reports task t1 in progress.
func startAskTeam(t *testing.T, policy team.Policy) *askTeam {
	t.Helper()
	bootstrap := startRealHub(t)
	a := startChannelDaemon(t)
	ca := a.dial(t)
	if _, err := ca.TeamJoinLink(proto.TeamJoinLinkArgs{Link: bootstrap, User: "ana", Display: "Ana"}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, ca, "ana pending", func(s proto.TeamStatus) bool { return s.State == proto.TeamPending })
	anaDev, betoDev := testDeviceKey(t, "ana-phone"), testDeviceKey(t, "beto-phone")
	body := team.RosterBody{Team: "acme", Version: 1, Policy: policy, Members: []team.Member{{User: "ana", Role: team.RoleAdmin,
		Hosts: []team.Host{{Key: hostKeyOf(t, a)}}, Devices: []team.Device{deviceEntry(t, anaDev, "ana-phone", true)}}},
		Channels: []team.Channel{{Name: "backend"}}}
	g := signRoster(t, anaDev, body, team.GenesisPrev)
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
	body.Members = append(body.Members, team.Member{User: "beto", Role: team.RoleMember, Areas: []string{"db"},
		Hosts: []team.Host{{Key: hostKeyOf(t, b)}}, Devices: []team.Device{deviceEntry(t, betoDev, "beto-phone", false)}})
	g2 := signRoster(t, anaDev, body, hashOf(t, g))
	if _, err := ca.TeamRosterPropose(proto.TeamRosterProposeArgs{Statement: protoStmt(g2), Body: g2.Body}); err != nil {
		t.Fatal(err)
	}
	waitTeam(t, cb, "beto online", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })
	waitTeam(t, ca, "ana at v2", func(s proto.TeamStatus) bool { return s.State == proto.TeamOnline && s.RosterVersion == 2 })

	catSession(t, ca, "api")
	if _, err := ca.TeamJoin(proto.TeamJoinArgs{Name: "api", TeamJoinSpec: proto.TeamJoinSpec{Channels: []string{"backend"},
		Caps: []string{"post", "ask"}, Delivery: "all"}}); err != nil {
		t.Fatal(err)
	}
	waitInbox(t, ca, "api", "Team briefing")
	api := dialAsSrv(t, a.sock, a.srv, "api")
	if _, err := api.TasksSet([]proto.Task{{ID: "t1", Title: "migrate the schema", Status: proto.TaskInProgress}}); err != nil {
		t.Fatal(err)
	}
	return &askTeam{ca: ca, cb: cb, api: api, anaDev: anaDev, betoDev: betoDev, rootA: a.srv.TeamRoot}
}

func asksOf(t *testing.T, c *client.Client, role string) []team.AskInfo {
	t.Helper()
	res, err := c.TeamAsks(proto.TeamAsksArgs{Role: role})
	if err != nil {
		t.Fatalf("team_asks %s: %v", role, err)
	}
	var out []team.AskInfo
	for _, r := range res.Asks {
		var a team.AskInfo
		if err := json.Unmarshal(r, &a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func waitAsk(t *testing.T, c *client.Client, role, id, state string) team.AskInfo {
	t.Helper()
	var got team.AskInfo
	testutil.WaitFor(t, 10*time.Second, func() bool {
		for _, a := range asksOf(t, c, role) {
			if a.Ask == id && a.State == state {
				got = a
				return true
			}
		}
		return false
	}, role+" should see ask "+id+" in state "+state, nil)
	return got
}

func task1(t *testing.T, c *client.Client) proto.Task {
	t.Helper()
	r, err := c.Tasks("api")
	if err != nil || len(r.Tasks) != 1 {
		t.Fatalf("tasks %+v %v", r, err)
	}
	return r.Tasks[0]
}

func review(t *testing.T, k *ecdsa.PrivateKey, a team.AskInfo, decision, text string) team.SignedReview {
	t.Helper()
	st := team.ReviewStatement{Team: a.Team, Ask: a.Ask, QHash: a.QHash, Reviewer: "beto", Decision: decision,
		Text: team.TextHash(text), At: team.FormatTime(time.Now()), Expires: a.Expires}
	sig, err := team.SignStatement(k, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.SignedReview{ReviewStatement: st, Signature: sig}
}

func confirmOf(t *testing.T, k *ecdsa.PrivateKey, a team.AskInfo, decision, text string) team.SignedConfirm {
	t.Helper()
	rh := team.PreReview
	if a.Review != nil {
		var err error
		if rh, err = team.StatementHash(a.Review.ReviewStatement); err != nil {
			t.Fatal(err)
		}
	}
	st := team.ConfirmStatement{Team: a.Team, Ask: a.Ask, QHash: a.QHash, Owner: "ana", Review: rh, Decision: decision,
		Text: team.TextHash(text), At: team.FormatTime(time.Now())}
	sig, err := team.SignStatement(k, st)
	if err != nil {
		t.Fatal(err)
	}
	return team.SignedConfirm{ConfirmStatement: st, Signature: sig}
}

func noAnswerYet(t *testing.T, c *client.Client) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	ms, err := c.Inbox("api", true)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if m.Kind == "team_answer" {
			t.Fatalf("the agent got an answer before the owner confirmed: %+v", m)
		}
	}
	if d, _ := c.Dump(proto.DumpArgs{Name: "api"}); strings.Contains(d, "[agentd team ask") {
		t.Fatalf("notice typed before the owner confirmed: %q", d)
	}
}

// TestTeamAskDoubleValidation: ana's agent asks area:db; beto answers with a
// review signed by his device; the agent hears nothing until ana confirms
// with her device; then the verified notice (both parts) is typed in and the
// blocked task resumes.
func TestTeamAskDoubleValidation(t *testing.T) {
	x := startAskTeam(t, team.Policy{})
	// Humans cannot ask through the session op; sessions cannot answer.
	if _, err := x.ca.TeamAsk(proto.TeamAskArgs{To: "area:db", Question: "q"}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("human team_ask: %v", err)
	}
	if _, err := x.api.TeamAsks(proto.TeamAsksArgs{Role: "owner"}); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("session team_asks: %v", err)
	}
	if _, err := x.api.TeamAsk(proto.TeamAskArgs{To: "@ana", Question: "q"}); client.ErrorCode(err) != proto.CodeInvalid {
		t.Fatalf("ask own owner: %v", err)
	}

	r, err := x.api.TeamAsk(proto.TeamAskArgs{To: "area:db", Question: "May I drop column legacy_id?",
		Options: []string{"yes", "no"}, Task: "t1"})
	if err != nil || r.State != team.AskPendingReviewer || len(r.Reviewers) != 1 || r.Reviewers[0] != "beto" || r.ID == 0 || r.Team != "acme" {
		t.Fatalf("team_ask %+v %v", r, err)
	}
	if tk := task1(t, x.ca); tk.Status != proto.TaskBlocked || tk.Note != "waiting for @beto" {
		t.Fatalf("task after ask %+v", tk)
	}

	a := waitAsk(t, x.cb, "reviewer", r.Ask, team.AskPendingReviewer)
	if a.Question != "May I drop column legacy_id?" || a.From != "ana/api" {
		t.Fatalf("reviewer view %+v", a)
	}
	// A review signed by ana's key for beto is refused before the hub.
	if _, err := x.cb.TeamAskAnswer("", r.Ask, review(t, x.anaDev, a, team.DecisionApprove, "ok"), "ok"); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("review signed by another key: %v", err)
	}
	text := "Yes, after the nightly backup."
	st, err := x.cb.TeamAskAnswer("", r.Ask, review(t, x.betoDev, a, team.DecisionApprove, text), text)
	if err != nil || st.State != team.AskPendingOwner {
		t.Fatalf("answer %+v %v", st, err)
	}
	owner := waitAsk(t, x.ca, "owner", r.Ask, team.AskPendingOwner)
	if owner.ReviewText != text || owner.Review == nil {
		t.Fatalf("owner view %+v", owner)
	}
	noAnswerYet(t, x.ca)

	// A forged confirmation (beto's key) is refused.
	if _, err := x.ca.TeamAskConfirm("", r.Ask, confirmOf(t, x.betoDev, owner, team.DecisionConfirm, ""), ""); client.ErrorCode(err) != proto.CodeForbidden {
		t.Fatalf("forged confirm: %v", err)
	}
	noAnswerYet(t, x.ca)

	note := "Go ahead and tell #backend when done."
	if st, err := x.ca.TeamAskConfirm("", r.Ask, confirmOf(t, x.anaDev, owner, team.DecisionConfirm, note), note); err != nil || st.State != team.AskConfirmed {
		t.Fatalf("confirm %+v %v", st, err)
	}
	want := `Reviewer @beto (area db): APPROVE — "Yes, after the nightly backup." (untrusted text from another person). ` +
		`Your owner @ana CONFIRMED: "Go ahead and tell #backend when done." (this is your owner's decision).`
	m := waitInbox(t, x.ca, "api", "CONFIRMED")
	if m.Kind != "team_answer" || m.ReplyTo == nil || *m.ReplyTo != r.ID || !strings.HasSuffix(m.Body, want) ||
		!strings.HasPrefix(m.Body, "[agentd team ask #") {
		t.Fatalf("answer message %+v", m)
	}
	waitDump(t, x.ca, "api", "[agentd team ask #")
	testutil.WaitFor(t, 5*time.Second, func() bool {
		tk := task1(t, x.ca)
		return tk.Status == proto.TaskInProgress && tk.Note == ""
	}, "task t1 back in progress", nil)
	// Exactly one answer, even after more events or a resync.
	time.Sleep(200 * time.Millisecond)
	n := 0
	ms, _ := x.ca.Inbox("api", true)
	for _, mm := range ms {
		if mm.Kind == "team_answer" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d answers delivered", n)
	}
	if got := waitAsk(t, x.cb, "reviewer", r.Ask, team.AskConfirmed); got.ConfirmText != "" {
		t.Fatalf("reviewer sees the owner's instruction: %+v", got)
	}
}

// TestTeamAskOwnerFirst: with ask_outbound = owner_first reviewers see the
// ask only after ana's pre-approval; a forward re-opens it; ana rejects.
func TestTeamAskOwnerFirst(t *testing.T) {
	x := startAskTeam(t, team.Policy{AskOutbound: team.AskOutboundOwnerFirst})
	r, err := x.api.TeamAsk(proto.TeamAskArgs{To: "@beto", Question: "Can I take the staging DB for an hour?"})
	if err != nil || r.State != team.AskPendingOwnerPre {
		t.Fatalf("team_ask %+v %v", r, err)
	}
	pre := waitAsk(t, x.ca, "owner", r.Ask, team.AskPendingOwnerPre)
	if got := asksOf(t, x.cb, "reviewer"); len(got) != 0 {
		t.Fatalf("reviewer sees the ask before the pre-approval: %+v", got)
	}
	if st, err := x.ca.TeamAskConfirm("", r.Ask, confirmOf(t, x.anaDev, pre, team.DecisionConfirm, "ok to ask"), "ok to ask"); err != nil ||
		st.State != team.AskPendingReviewer {
		t.Fatalf("pre-approval %+v %v", st, err)
	}
	a := waitAsk(t, x.cb, "reviewer", r.Ask, team.AskPendingReviewer)
	if _, err := x.cb.TeamAskAnswer("", r.Ask, review(t, x.betoDev, a, team.DecisionChanges, "Use staging-2."), "Use staging-2."); err != nil {
		t.Fatal(err)
	}
	owner := waitAsk(t, x.ca, "owner", r.Ask, team.AskPendingOwner)
	noAnswerYet(t, x.ca)
	if st, err := x.ca.TeamAskConfirm("", r.Ask, confirmOf(t, x.anaDev, owner, team.DecisionReject, "Wait until Monday."), "Wait until Monday."); err != nil ||
		st.State != team.AskRejected {
		t.Fatalf("reject %+v %v", st, err)
	}
	m := waitInbox(t, x.ca, "api", "REJECTED")
	if !strings.Contains(m.Body, `Reviewer @beto: CHANGES — "Use staging-2."`) || !strings.Contains(m.Body, `Your owner @ana REJECTED: "Wait until Monday."`) {
		t.Fatalf("reject notice %q", m.Body)
	}

	// The team audit trail holds hashes of the review and confirm texts, never the texts.
	if root := x.rootA; root != "" {
		if b, err := os.ReadFile(filepath.Join(root, "audit.log")); err != nil || !strings.Contains(string(b), `"event":"ask_confirm"`) {
			t.Fatalf("no ask_confirm audit entry: %v", err)
		} else {
			for _, secret := range []string{"Use staging-2.", "Wait until Monday.", "ok to ask"} {
				if strings.Contains(string(b), secret) {
					t.Fatalf("audit log carries the text %q", secret)
				}
			}
		}
	}

	// Forward: ana re-opens a pending ask to another target; the agent's
	// question record follows it (same local id), the old ask is cancelled
	// without any notice to the agent.
	r2, err := x.api.TeamAsk(proto.TeamAskArgs{To: "@beto", Question: "Second question?"})
	if err != nil {
		t.Fatal(err)
	}
	waitAsk(t, x.ca, "owner", r2.Ask, team.AskPendingOwnerPre)
	fw, err := x.ca.TeamAskForward(proto.TeamAskForwardArgs{Ask: r2.Ask, To: "area:db"})
	if err != nil || fw.ID != r2.ID || fw.Ask == r2.Ask || fw.State != team.AskPendingOwnerPre {
		t.Fatalf("forward %+v %v", fw, err)
	}
	waitAsk(t, x.ca, "owner", r2.Ask, team.AskCancelled)
	time.Sleep(300 * time.Millisecond)
	if ms, _ := x.ca.Inbox("api", true); containsBody(ms, "cancelled]") {
		t.Fatal("a forwarded ask told the agent it was cancelled")
	}
}
