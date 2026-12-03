package core_test

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/core"
	"github.com/digiogithub/agentd/internal/desktopui/teamgroup"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

func (f *fakeDaemon) sentGroupStatements() []team.SignedGroupStatement {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []team.SignedGroupStatement
	for _, raw := range f.groupStmts {
		var s team.SignedGroupStatement
		_ = json.Unmarshal(raw, &s)
		out = append(out, s)
	}
	return out
}

// groupFixture: jose (this daemon's user, desktop key) and ana in acme, with
// ana's approval group "ops" in the ledger, paged two entries at a time.
func groupFixture(t *testing.T) (*fakeDaemon, *team.RosterBody, *core.Backend) {
	t.Helper()
	fd := newFakeDaemon(t)
	store, key := memKey(t)
	res, body := askRoster(t, key)
	anaKey, _ := team.GenerateDeviceKey()
	// Rebuild the roster so ana's device is a key we hold (she signs the ledger).
	spki, _ := team.MarshalPublicKey(&anaKey.PublicKey)
	body.Members[1].Devices = []team.Device{{KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: "pc"}}
	raw, _ := json.Marshal(body)
	res.Body = team.EncodeB64(raw)
	res.Statement.Body = team.HashHex(raw)

	heads := map[string]string{}
	seqs := map[string]uint64{}
	add := func(user string, k *ecdsa.PrivateKey, st team.GroupStatement) {
		prev := team.GenesisPrev
		if seqs[user] > 0 {
			prev = heads[user]
		}
		seqs[user]++
		st.Team, st.User, st.Seq, st.Prev, st.Roster, st.At = "acme", user, seqs[user], prev, body.Version, team.FormatTime(time.Now())
		sig, err := team.SignStatement(k, st)
		if err != nil {
			t.Fatal(err)
		}
		fd.ledger = append(fd.ledger, team.LedgerEntry{LSeq: uint64(len(fd.ledger) + 1), SignedGroupStatement: team.SignedGroupStatement{GroupStatement: st, Signature: sig}})
		heads[user] = st.Hash()
	}
	add("ana", anaKey, team.GroupStatement{Kind: team.TypeGroupCreate, Group: "ops", Display: "Operaciones", Join: team.JoinApproval})
	add("ana", anaKey, team.GroupStatement{Kind: team.TypeGroupCreate, Group: "docs", Join: team.JoinOpen})
	add("ana", anaKey, team.GroupStatement{Kind: team.TypeGroupLeave, Group: "docs"})
	// jose owns "mine" (approval) and ana asked to join it.
	add("jose", key, team.GroupStatement{Kind: team.TypeGroupCreate, Group: "mine", Join: team.JoinApproval})
	add("ana", anaKey, team.GroupStatement{Kind: team.TypeGroupJoin, Group: "mine"})
	fd.members, fd.pageSize = res, 2
	return fd, body, newAskBackend(t, fd, store)
}

// joseCreate is jose's group_create of "mine" in the fixture ledger.
func joseCreate(fd *fakeDaemon) team.GroupStatement {
	for _, e := range fd.ledger {
		if e.User == "jose" {
			return e.GroupStatement
		}
	}
	return team.GroupStatement{}
}

func TestTeamGroupJoinSignsAgainstLedger(t *testing.T) {
	fd, body, b := groupFixture(t)
	ctx := context.Background()
	if _, err := b.TeamGroupJoin(ctx, backend.LocalHostID, "acme", "ops"); err != nil {
		t.Fatal(err)
	}
	sent := fd.sentGroupStatements()
	if len(sent) != 1 {
		t.Fatalf("sent %d statements", len(sent))
	}
	st := sent[0]
	if st.Kind != team.TypeGroupJoin || st.User != "jose" || st.Group != "ops" || st.Seq != 2 || st.Prev != joseCreate(fd).Hash() {
		t.Fatalf("statement %+v", st)
	}
	// What the hub does: fold the (paged) ledger and check the statement.
	gs := team.FoldGroups(body, fd.ledger[:len(fd.ledger)-1]) // the fake daemon appended the statement
	if state, err := gs.Check(st, time.Now()); err != nil || state != team.GroupStatePending {
		t.Fatalf("hub check: %q %v", state, err)
	}
}

func TestTeamGroupCreateLeaveApprove(t *testing.T) {
	fd, _, b := groupFixture(t)
	ctx := context.Background()
	h := backend.LocalHostID
	if _, err := b.TeamGroupCreate(ctx, h, "acme", "mio", "Mío", proto.TeamGroupJoinOpen); err != nil {
		t.Fatal(err)
	}
	// Bad names and taken ones never reach the daemon.
	if _, err := b.TeamGroupCreate(ctx, h, "acme", "ops", "", proto.TeamGroupJoinOpen); codeOf(err) != proto.CodeConflict {
		t.Fatalf("taken name: %v", err)
	}
	if _, err := b.TeamGroupCreate(ctx, h, "acme", "Mal Nombre", "", proto.TeamGroupJoinOpen); err == nil {
		t.Fatal("bad name accepted")
	}
	if _, err := b.TeamGroupLeave(ctx, h, "acme", "ops"); codeOf(err) != proto.CodeConflict {
		t.Fatalf("leave without being in: %v", err)
	}
	// Approve: no open request of beto.
	if _, err := b.TeamGroupApprove(ctx, h, "acme", "ops", "beto", true); codeOf(err) != proto.CodeConflict {
		t.Fatalf("approve nothing: %v", err)
	}
	if n := len(fd.sentGroupStatements()); n != 1 {
		t.Fatalf("%d statements sent, want only the create", n)
	}
	// The chain continues: jose's create of "mine" is seq 1, then these two.
	if _, err := b.TeamGroupJoin(ctx, h, "acme", "ops"); err != nil {
		t.Fatal(err)
	}
	sent := fd.sentGroupStatements()
	if len(sent) != 2 || sent[1].Seq != 3 || sent[1].Prev != sent[0].Hash() {
		t.Fatalf("chain %+v", sent)
	}
}

func TestTeamGroupApproveSignsTheRequest(t *testing.T) {
	fd, body, b := groupFixture(t)
	ctx := context.Background()
	if _, err := b.TeamGroupApprove(ctx, backend.LocalHostID, "acme", "mine", "ana", true); err != nil {
		t.Fatal(err)
	}
	sent := fd.sentGroupStatements()
	if len(sent) != 1 {
		t.Fatalf("sent %d", len(sent))
	}
	st := sent[0]
	// The request hash is the hash of ana's group_join, as the hub expects.
	var join team.LedgerEntry
	for _, e := range fd.ledger {
		if e.Kind == team.TypeGroupJoin {
			join = e
		}
	}
	if st.Kind != team.TypeGroupApprove || st.Member != "ana" || st.Decision != team.GroupDecisionApprove || st.Request != join.GroupStatement.Hash() {
		t.Fatalf("statement %+v (join hash %s)", st.GroupStatement, join.GroupStatement.Hash())
	}
	// The fake daemon appended it: the folded state has ana as a member.
	if !team.FoldGroups(body, fd.ledger).IsMember("ana", "mine") {
		t.Fatal("ana is not a member after the approval")
	}
	// Deciding twice is a conflict and sends nothing.
	if _, err := b.TeamGroupApprove(ctx, backend.LocalHostID, "acme", "mine", "ana", false); codeOf(err) != proto.CodeConflict {
		t.Fatalf("second decision: %v", err)
	}
	if n := len(fd.sentGroupStatements()); n != 1 {
		t.Fatalf("%d sent", n)
	}
}

func codeOf(err error) string {
	var re *proto.RemoteError
	if errors.As(err, &re) {
		return re.Code
	}
	var ce *proto.CodedError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

func TestTeamGroupNeedsDeviceKey(t *testing.T) {
	fd, _, _ := groupFixture(t)
	b := newAskBackend(t, fd, nil)
	if _, err := b.TeamGroupJoin(context.Background(), backend.LocalHostID, "acme", "ops"); err == nil {
		t.Fatal("signed without a device key")
	}
	other, _ := memKey(t) // a key the roster does not list
	b2 := newAskBackend(t, fd, other)
	if _, err := b2.TeamGroupJoin(context.Background(), backend.LocalHostID, "acme", "ops"); !errors.Is(err, teamgroup.ErrKeyNotInRoster) {
		t.Fatalf("foreign key: %v", err)
	}
	if n := len(fd.sentGroupStatements()); n != 0 {
		t.Fatalf("%d statements sent", n)
	}
}

func TestWatchTeamsGroupsAndBoardView(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	fd.mu.Lock()
	fd.groupsRes = proto.TeamGroupsResult{Team: "acme", Groups: []proto.TeamGroup{{Name: "ops", Join: "open", Owners: []string{"jose"},
		Members: []string{"jose"}, Pending: []proto.TeamGroupRequest{{User: "ana", Request: "h"}}}}, Self: proto.TeamGroupSelf{User: "jose", Groups: []string{"ops"}}}
	fd.teamBoard = proto.TeamBoardResult{Team: "acme", Digest: "t1", Members: []proto.TeamBoardMember{}, Asks: []proto.TeamBoardAsk{}, Leases: []proto.TeamBoardLease{}}
	fd.mu.Unlock()
	opts := sshOpts(dir, fd.sock)
	opts.BoardDebounce = 20 * time.Millisecond
	b := newBackend(t, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := b.WatchTeams(ctx, true)
	got := waitTeams(t, ch, "groups", func(ts []backend.HostTeam) bool { return len(ts) == 1 && ts[0].Groups != nil && ts[0].Board != nil })
	if rq := got[0].GroupRequests(); len(rq) != 1 || rq[0].Request.User != "ana" || rq[0].Group.Name != "ops" {
		t.Fatalf("requests %+v", rq)
	}
	// A new board view is fetched with its scope and group.
	if err := b.TeamBoardView(ctx, backend.LocalHostID, "acme", proto.TeamBoardScopeGroups, "ops"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		calls := fd.teamBoardCalls()
		if last := calls[len(calls)-1]; last.Group == "ops" && last.Scope == proto.TeamBoardScopeGroups {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("view never asked: %+v", calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGroupsAbsentOnOlderDaemon(t *testing.T) {
	dir := isolate(t)
	fd := newFakeDaemon(t)
	fd.mu.Lock()
	fd.noGroups = true
	fd.mu.Unlock()
	opts := sshOpts(dir, fd.sock)
	opts.BoardDebounce = 20 * time.Millisecond
	b := newBackend(t, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := waitTeams(t, b.WatchTeams(ctx, false), "teams", func(ts []backend.HostTeam) bool { return len(ts) == 1 && ts[0].GroupsErr != "" })
	if got[0].Groups != nil || len(got[0].GroupRequests()) != 0 {
		t.Fatalf("groups %+v", got[0].Groups)
	}
}
