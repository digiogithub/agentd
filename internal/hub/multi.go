package hub

// Several teams in one hub process. A state dir holds the first team directly
// (the layout of a one-team hub, unchanged) and every other one in
// teams/<name>/, each a complete state dir of its own: host key (so its own
// relay route), hub.db, lock and audit log. Multi runs one Server per dir. The
// teams share the process and nothing else, so no check inside a Server has to
// know that other teams exist.
//
// The dirs are scanned again every few seconds: a team created with
// `agentd-hub init` while the hub runs is served without a restart, a team
// that failed to open is tried again, and a team whose dir is gone is stopped.
// One broken team never stops the others.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/team"
)

// TeamsDirName is the directory of the additional teams inside a state dir.
const TeamsDirName = "teams"

// DefaultRescan is how often a running hub looks for new and removed teams.
const DefaultRescan = 5 * time.Second

// hasTeam reports whether dir is an initialised team state dir.
func hasTeam(dir string) bool {
	for _, f := range []string{HostKeyFileName, DBFileName} {
		if fi, err := os.Lstat(filepath.Join(dir, f)); err != nil || !fi.Mode().IsRegular() {
			return false
		}
	}
	return true
}

// TeamDirs lists the team state dirs under root: root itself when it holds a
// team, then teams/<name>/ sorted by name.
func TeamDirs(root string) ([]string, error) {
	var out []string
	if hasTeam(root) {
		out = append(out, root)
	}
	ents, err := os.ReadDir(filepath.Join(root, TeamsDirName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return out, err
	}
	var more []string
	for _, e := range ents {
		d := filepath.Join(root, TeamsDirName, e.Name())
		if e.IsDir() && validTeamDir(e.Name()) && hasTeam(d) {
			more = append(more, d)
		}
	}
	sort.Strings(more)
	return append(out, more...), nil
}

// validTeamDir: a team name that is also a plain directory name ("." and ".."
// match the name charset).
func validTeamDir(name string) bool { return team.ValidName(name) && name != "." && name != ".." }

// TeamName reads the team a state dir holds ("" when none was recorded).
func TeamName(dir string) (string, error) {
	st, err := hubstore.Open(filepath.Join(dir, DBFileName))
	if err != nil {
		return "", err
	}
	defer st.Close()
	return st.Meta(context.Background(), hubstore.MetaTeam)
}

// FindTeam returns the state dir of a team under root ("" when root does not
// hold it). An unreadable dir is skipped unless it is the one named after the
// team.
func FindTeam(root, name string) (string, error) {
	dirs, err := TeamDirs(root)
	if err != nil {
		return "", err
	}
	for _, d := range dirs {
		n, err := TeamName(d)
		if err != nil && filepath.Base(d) == name && d != root {
			return "", fmt.Errorf("hub: %s: %w", d, err)
		}
		if err == nil && n == name {
			return d, nil
		}
	}
	return "", nil
}

// InitDir is the state dir `agentd-hub init` uses for a team: the one that
// already holds it, root itself while root has no team, else teams/<name>/.
func InitDir(root, name string) (string, error) {
	if !validTeamDir(name) {
		return "", fmt.Errorf("hub: bad team name %q ([a-z0-9._-]{1,64})", name)
	}
	if d, err := FindTeam(root, name); err != nil || d != "" {
		return d, err
	}
	if _, err := os.Lstat(filepath.Join(root, DBFileName)); errors.Is(err, os.ErrNotExist) {
		return root, nil
	}
	// root has a database: free only if no team was recorded in it.
	cur, err := TeamName(root)
	if err != nil {
		return "", fmt.Errorf("hub: %s: %w", root, err)
	}
	if cur == "" {
		return root, nil
	}
	return filepath.Join(root, TeamsDirName, name), nil
}

// MultiConfig configures Multi. Team is the template of every team's Config:
// Dir, JoinToken and Log are filled per team.
type MultiConfig struct {
	Root      string
	Team      Config
	JoinToken func(dir string) string // relay join token of the team in dir (nil = none)
	Log       *slog.Logger
	Rescan    time.Duration // default DefaultRescan
}

// Multi serves every team of a state dir.
type Multi struct {
	cfg MultiConfig
	log *slog.Logger

	scanMu sync.Mutex // one scan at a time
	mu     sync.Mutex
	teams  map[string]*Server // by state dir
	failed map[string]string  // dir -> last error logged
	closed bool
	stop   chan struct{}
	done   chan struct{}
}

// OpenMulti opens and starts every team under cfg.Root, then keeps scanning
// until Close. It fails when no team could be started.
func OpenMulti(cfg MultiConfig) (*Multi, error) {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Rescan <= 0 {
		cfg.Rescan = DefaultRescan
	}
	m := &Multi{cfg: cfg, log: cfg.Log, teams: map[string]*Server{}, failed: map[string]string{},
		stop: make(chan struct{}), done: make(chan struct{})}
	err := m.scan()
	if len(m.Servers()) == 0 {
		close(m.done)
		_ = m.Close()
		if err == nil {
			err = fmt.Errorf("hub: %s is not initialised (run agentd-hub init)", cfg.Root)
		}
		return nil, err
	}
	go m.loop()
	return m, nil
}

func (m *Multi) loop() {
	defer close(m.done)
	t := time.NewTicker(m.cfg.Rescan)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			_ = m.scan()
		}
	}
}

// scan starts the teams that are not running and stops those whose dir is
// gone. It returns the joined errors of the teams that did not start.
func (m *Multi) scan() error {
	m.scanMu.Lock()
	defer m.scanMu.Unlock()
	dirs, err := TeamDirs(m.cfg.Root)
	if err != nil {
		m.note(m.cfg.Root, err)
		return err
	}
	found := map[string]bool{}
	var errs []error
	for _, d := range dirs {
		found[d] = true
		m.mu.Lock()
		_, running := m.teams[d]
		closed := m.closed
		m.mu.Unlock()
		if closed {
			return errors.Join(errs...)
		}
		if running {
			continue
		}
		if err := m.start(d); err != nil {
			m.note(d, err)
			errs = append(errs, err)
			continue
		}
		delete(m.failed, d)
	}
	var gone []*Server
	m.mu.Lock()
	for d, s := range m.teams {
		if !found[d] {
			gone = append(gone, s)
			delete(m.teams, d)
		}
	}
	m.mu.Unlock()
	for _, s := range gone {
		m.log.Warn("hub: team state dir is gone; team stopped", "team", s.Team())
		_ = s.Close()
	}
	return errors.Join(errs...)
}

// note logs a team's error once until it changes (scanMu held).
func (m *Multi) note(dir string, err error) {
	if m.failed[dir] == err.Error() {
		return
	}
	m.failed[dir] = err.Error()
	m.log.Error("hub: team not served (tried again periodically)", "dir", dir, "err", err)
}

func (m *Multi) start(dir string) error {
	cfg := m.cfg.Team
	cfg.Dir = dir
	if m.cfg.JoinToken != nil {
		cfg.JoinToken = m.cfg.JoinToken(dir)
	}
	name, err := TeamName(dir)
	if err != nil {
		return fmt.Errorf("hub: %s: %w", dir, err)
	}
	cfg.Log = m.log.With("team", name)
	s, err := Open(cfg)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		_ = s.Close()
		return errors.New("hub: closing")
	}
	for d, o := range m.teams {
		// A copied dir would fight for the same route; the same name twice is
		// a mistake nobody could tell apart.
		if o.Team() == s.Team() || o.Route() == s.Route() {
			_ = s.Close()
			return fmt.Errorf("hub: %s holds the same team or host key as %s", dir, d)
		}
	}
	if err := s.Start(); err != nil {
		_ = s.Close()
		return err
	}
	m.teams[dir] = s
	m.log.Info("hub: serving team", "team", s.Team(), "route", s.Route(), "relay", s.RelayURL(), "roster_version", s.RosterVersion())
	return nil
}

// Servers lists the running teams sorted by name.
func (m *Multi) Servers() []*Server {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Server, 0, len(m.teams))
	for _, s := range m.teams {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Team() < out[j].Team() })
	return out
}

// Close stops every team in parallel.
func (m *Multi) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	close(m.stop)
	m.mu.Unlock()
	<-m.done
	servers := m.Servers()
	errs := make([]error, len(servers))
	var wg sync.WaitGroup
	for i, s := range servers {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = s.Close() }()
	}
	wg.Wait()
	return errors.Join(errs...)
}
