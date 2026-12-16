package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// TeamLink is $STATE/team/<name>/link.json: how this daemon reaches the hub
// (written by `team join`).
type TeamLink struct {
	RelayURL string    `json:"relay_url"`
	Route    string    `json:"route"`
	HubKey   string    `json:"hub_key"` // base64url X25519
	Genesis  string    `json:"genesis"` // hex
	User     string    `json:"user"`
	Team     string    `json:"team"`
	JoinedAt time.Time `json:"joined_at"`
}

// TeamJoin is one session's membership in a team channel set.
type TeamJoin struct {
	Session  string    `json:"session"`
	Team     string    `json:"team"`
	Channels []string  `json:"channels"`
	Caps     []string  `json:"caps"`
	Delivery string    `json:"delivery,omitempty"`
	Outbound string    `json:"outbound,omitempty"`
	JoinedAt time.Time `json:"joined_at"`
	// Group is the one group the session joined ("" = none; design §18.7).
	Group string `json:"group,omitempty"`
}

// TeamJoinsFile is $STATE/team/joins.json.
type TeamJoinsFile struct {
	Joins []TeamJoin `json:"joins"`
}

// Names of the files inside the team directories.
const (
	teamLinkName   = "link.json"
	teamRosterName = "roster.json"
	teamJoinsName  = "joins.json"
)

// The functions below exist twice: with an explicit team root directory
// (…In, for daemons that keep their team state elsewhere, e.g. tests running
// two daemons in one process) and with the default root $STATE/team.

func defaultRoot() (string, error) { return TeamRootDir() }

// TeamDirIn is <root>/<name>.
func TeamDirIn(root, name string) (string, error) {
	if err := validTeamName(name); err != nil {
		return "", err
	}
	return filepath.Join(root, name), nil
}

func teamFileIn(root, team, name string) (string, error) {
	d, err := TeamDirIn(root, team)
	if err != nil {
		return "", err
	}
	return filepath.Join(d, name), nil
}

// LinkFile is the path of link.json of a team.
func LinkFile(team string) (string, error) {
	return withRoot(func(r string) (string, error) { return LinkFileIn(r, team) })
}

// LinkFileIn is <root>/<team>/link.json.
func LinkFileIn(root, team string) (string, error) { return teamFileIn(root, team, teamLinkName) }

// RosterFile is the path of roster.json of a team.
func RosterFile(team string) (string, error) {
	return withRoot(func(r string) (string, error) { return RosterFileIn(r, team) })
}

// RosterFileIn is <root>/<team>/roster.json.
func RosterFileIn(root, team string) (string, error) { return teamFileIn(root, team, teamRosterName) }

// JoinsFile is the path of joins.json.
func JoinsFile() (string, error) {
	return withRoot(func(r string) (string, error) { return JoinsFileIn(r), nil })
}

// JoinsFileIn is <root>/joins.json.
func JoinsFileIn(root string) string { return filepath.Join(root, teamJoinsName) }

func withRoot(f func(root string) (string, error)) (string, error) {
	r, err := defaultRoot()
	if err != nil {
		return "", err
	}
	return f(r)
}

// LoadTeamLink reads link.json; a missing file is the zero value, nil error.
func LoadTeamLink(team string) (TeamLink, error) {
	r, err := defaultRoot()
	if err != nil {
		return TeamLink{}, err
	}
	return LoadTeamLinkIn(r, team)
}

// LoadTeamLinkIn is LoadTeamLink under root.
func LoadTeamLinkIn(root, team string) (TeamLink, error) {
	var l TeamLink
	p, err := LinkFileIn(root, team)
	if err != nil {
		return l, err
	}
	_, err = readPrivateJSON(p, &l)
	return l, err
}

// SaveTeamLink writes link.json atomically (0600, dir 0700).
func SaveTeamLink(team string, l TeamLink) error {
	r, err := defaultRoot()
	if err != nil {
		return err
	}
	return SaveTeamLinkIn(r, team, l)
}

// SaveTeamLinkIn is SaveTeamLink under root.
func SaveTeamLinkIn(root, team string, l TeamLink) error {
	p, err := LinkFileIn(root, team)
	if err != nil {
		return err
	}
	return writePrivateJSON(p, l)
}

// LoadTeamRoster reads roster.json as opaque JSON (nil when missing). The
// internal/team package owns its meaning.
func LoadTeamRoster(team string) (json.RawMessage, error) {
	r, err := defaultRoot()
	if err != nil {
		return nil, err
	}
	return LoadTeamRosterIn(r, team)
}

// LoadTeamRosterIn is LoadTeamRoster under root.
func LoadTeamRosterIn(root, team string) (json.RawMessage, error) {
	p, err := RosterFileIn(root, team)
	if err != nil {
		return nil, err
	}
	var raw json.RawMessage
	ok, err := readPrivateJSON(p, &raw)
	if err != nil || !ok {
		return nil, err
	}
	return raw, nil
}

// SaveTeamRoster writes roster.json atomically; raw must be valid JSON.
func SaveTeamRoster(team string, raw json.RawMessage) error {
	r, err := defaultRoot()
	if err != nil {
		return err
	}
	return SaveTeamRosterIn(r, team, raw)
}

// SaveTeamRosterIn is SaveTeamRoster under root.
func SaveTeamRosterIn(root, team string, raw json.RawMessage) error {
	p, err := RosterFileIn(root, team)
	if err != nil {
		return err
	}
	if !json.Valid(raw) {
		return errors.New("config: roster is not valid JSON")
	}
	return writePrivateBytes(p, raw)
}

// LoadTeamJoins reads joins.json; a missing file is empty.
func LoadTeamJoins() (TeamJoinsFile, error) {
	r, err := defaultRoot()
	if err != nil {
		return TeamJoinsFile{}, err
	}
	return LoadTeamJoinsIn(r)
}

// LoadTeamJoinsIn is LoadTeamJoins under root.
func LoadTeamJoinsIn(root string) (TeamJoinsFile, error) {
	var f TeamJoinsFile
	_, err := readPrivateJSON(JoinsFileIn(root), &f)
	return f, err
}

// SaveTeamJoins writes joins.json atomically.
func SaveTeamJoins(f TeamJoinsFile) error {
	r, err := defaultRoot()
	if err != nil {
		return err
	}
	return SaveTeamJoinsIn(r, f)
}

// SaveTeamJoinsIn is SaveTeamJoins under root.
func SaveTeamJoinsIn(root string, f TeamJoinsFile) error {
	if f.Joins == nil {
		f.Joins = []TeamJoin{}
	}
	return writePrivateJSON(JoinsFileIn(root), f)
}

// readPrivateJSON decodes path into v. It reports false (no error) when the
// file does not exist. The file must be 0600-ish and its directory 0700.
func readPrivateJSON(path string, v any) (bool, error) {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err := checkPrivateDir(filepath.Dir(path)); err != nil {
		return false, err
	}
	if err := checkPrivateFile(path); err != nil {
		return false, fmt.Errorf("config: %w", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return false, fmt.Errorf("config: read %s: %w", path, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return false, fmt.Errorf("config: parse %s: %w", path, err)
	}
	return true, nil
}

func writePrivateJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("config: encode %s: %w", path, err)
	}
	return writePrivateBytes(path, append(b, '\n'))
}

// writePrivateBytes creates the directory (0700) on demand and replaces path
// atomically: temp file in the same dir, fsync, rename, fsync of the dir.
func writePrivateBytes(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("config: create %s: %w", dir, err)
	}
	if err := checkPrivateDir(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("config: write %s: %w", path, err)
	}
	name := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(name)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("config: write %s: %w", path, err)
	}
	if _, err := tmp.Write(b); err != nil {
		return fmt.Errorf("config: write %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("config: sync %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("config: write %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("config: replace %s: %w", path, err)
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// ---- project team memory (AGED-US-0079) ----

// TeamProject is what the daemon remembers of a project directory whose
// agents were joined to a team: the join spec of the last one and whether a
// new agent there joins without asking.
type TeamProject struct {
	Team        string    `json:"team"`
	Group       string    `json:"group,omitempty"`
	Channels    []string  `json:"channels"`
	Caps        []string  `json:"caps"`
	Delivery    string    `json:"delivery,omitempty"`
	Outbound    string    `json:"outbound,omitempty"`
	Remember    bool      `json:"remember"`
	LastSession string    `json:"last_session"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// TeamProjectPending is an open rejoin question: the project directory and
// the session it was asked for.
type TeamProjectPending struct {
	Dir     string `json:"dir"`
	Session string `json:"session"`
}

// TeamProjectsFile is $STATE/team/projects.json: projects by directory and
// the open rejoin questions by mailbox message id (decimal).
type TeamProjectsFile struct {
	Projects map[string]TeamProject        `json:"projects"`
	Pending  map[string]TeamProjectPending `json:"pending"`
}

const teamProjectsName = "projects.json"

// ProjectsFile is the path of projects.json.
func ProjectsFile() (string, error) {
	return withRoot(func(r string) (string, error) { return ProjectsFileIn(r), nil })
}

// ProjectsFileIn is <root>/projects.json.
func ProjectsFileIn(root string) string { return filepath.Join(root, teamProjectsName) }

// LoadTeamProjectsIn reads projects.json under root; a missing file is empty.
func LoadTeamProjectsIn(root string) (TeamProjectsFile, error) {
	var f TeamProjectsFile
	_, err := readPrivateJSON(ProjectsFileIn(root), &f)
	if f.Projects == nil {
		f.Projects = map[string]TeamProject{}
	}
	if f.Pending == nil {
		f.Pending = map[string]TeamProjectPending{}
	}
	return f, err
}

// SaveTeamProjectsIn writes projects.json atomically (0600).
func SaveTeamProjectsIn(root string, f TeamProjectsFile) error {
	if f.Projects == nil {
		f.Projects = map[string]TeamProject{}
	}
	if f.Pending == nil {
		f.Pending = map[string]TeamProjectPending{}
	}
	return writePrivateJSON(ProjectsFileIn(root), f)
}
