package hub

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/team"
)

func initTeam(t *testing.T, root, name, relay string) (string, team.Invite) {
	t.Helper()
	dir, err := InitDir(root, name)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Init(InitOptions{Dir: dir, Team: name, RelayURL: relay})
	if err != nil {
		t.Fatal(err)
	}
	return dir, res.Invite
}

func openMulti(t *testing.T, root string) *Multi {
	t.Helper()
	m, err := OpenMulti(MultiConfig{Root: root, Rescan: 20 * time.Millisecond,
		Team: Config{MinBackoff: 20 * time.Millisecond, MaxBackoff: 50 * time.Millisecond}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

func online(m *Multi, names ...string) func() bool {
	return func() bool {
		ss := m.Servers()
		if len(ss) != len(names) {
			return false
		}
		for i, s := range ss {
			if s.Team() != names[i] || s.LinkState() != "online" {
				return false
			}
		}
		return true
	}
}

// TestMultiServesTeamsApart: two teams in one process, a third added while it
// runs, a broken one that stops nobody, one removed.
func TestMultiServesTeamsApart(t *testing.T) {
	relay := startRelay(t)
	root := filepath.Join(t.TempDir(), "hub")
	if _, err := OpenMulti(MultiConfig{Root: root}); err == nil {
		t.Fatal("empty state dir served")
	}
	first, invA := initTeam(t, root, "acme", relay)
	second, invZ := initTeam(t, root, "zeta", relay)
	if first != root || second != filepath.Join(root, TeamsDirName, "zeta") || invA.Route == invZ.Route {
		t.Fatalf("dirs %s %s", first, second)
	}
	// Broken before the start: a database that is not one.
	broken := filepath.Join(root, TeamsDirName, "broken")
	if err := os.MkdirAll(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{HostKeyFileName, DBFileName} {
		if err := os.WriteFile(filepath.Join(broken, f), []byte("not a database, not a key"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := openMulti(t, root)
	waitFor(t, "two teams online", online(m, "acme", "zeta"))

	// An invite opens its own team only.
	ana := newMember(t, "ana")
	cross := invA
	cross.Route, cross.HubKey = invZ.Route, invZ.HubKey
	if r, err := ana.pair(context.Background(), cross); err == nil && r.T == "pending" {
		t.Fatalf("acme invite accepted by zeta: %+v", r)
	}
	if r, err := ana.pair(context.Background(), invA); err != nil || r.T != "pending" || r.Team != "acme" {
		t.Fatalf("pair %+v %v", r, err)
	}
	for _, s := range m.Servers() {
		s.mu.Lock()
		n := len(s.pending)
		s.mu.Unlock()
		if want := map[string]int{"acme": 1, "zeta": 0}[s.Team()]; n != want {
			t.Fatalf("%s: %d pending, want %d", s.Team(), n, want)
		}
	}

	// Added while it runs.
	initTeam(t, root, "mono", relay)
	waitFor(t, "third team online", online(m, "acme", "mono", "zeta"))

	// Repaired: the dir becomes a copy of zeta, refused (same key and team).
	for _, f := range []string{HostKeyFileName, DBFileName} {
		b, err := os.ReadFile(filepath.Join(second, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(broken, f), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if !online(m, "acme", "mono", "zeta")() {
		t.Fatal("a copied dir was served or stopped another team")
	}

	// Moved away: that team stops, the others go on.
	if err := os.Rename(second, filepath.Join(t.TempDir(), "zeta")); err != nil {
		t.Fatal(err)
	}
	// The hub's scan may still be creating files in the broken dir (it
	// retries it): remove until it stays gone.
	for i := 0; ; i++ {
		err := os.RemoveAll(broken)
		if err == nil {
			break
		}
		if i == 50 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	waitFor(t, "zeta stopped", online(m, "acme", "mono"))
}

// TestPairAgain: a roster host that unlinked is admitted again with an invite
// for the same user, and for nobody else.
func TestPairAgain(t *testing.T) {
	h, m, mux, _ := bootstrapped(t, Config{})
	var inv team.InviteResult
	if err := call(mux, team.OpInvite, team.InviteArgs{Role: team.RoleMember}, &inv); err != nil {
		t.Fatal(err)
	}
	link, err := team.ParseInvite(inv.Link)
	if err != nil {
		t.Fatal(err)
	}
	user := m.user
	m.user = "mallory"
	if r, err := m.pair(context.Background(), link); err != nil || r.T != "denied" {
		t.Fatalf("other user %+v %v", r, err)
	}
	m.user = user
	if r, err := m.pair(context.Background(), link); err != nil || r.T != "pending" {
		t.Fatalf("same user %+v %v", r, err)
	}
	h.mu.Lock()
	n := len(h.pending)
	h.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d pending members for a member that is in the roster", n)
	}
	if r, err := m.pair(context.Background(), link); err == nil && r.T == "pending" {
		t.Fatal("the invite worked twice")
	}
}
