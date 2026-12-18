package acpinstall

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Layout under the adapters directory (config.ACPAdaptersDir):
//
//	<dir>/<harness>/<version>/                npm prefix of one install (0700)
//	<dir>/<harness>/<version>/agentd-acp.json  Manifest, written last
//	<dir>/<harness>/current -> <version>       relative symlink, replaced atomically
//
// A version directory without a readable manifest is not an install (an
// interrupted one is staged under .staging-* and never renamed into place).
const (
	manifestName = "agentd-acp.json"
	currentName  = "current"
	stagingPref  = ".staging-"
)

// Manifest describes one installed adapter version.
type Manifest struct {
	Harness   string `json:"harness"`
	Package   string `json:"package"`
	Version   string `json:"version"`
	Integrity string `json:"integrity"`
	// Bin is the absolute path of the package's bin script (package.json bin).
	Bin string `json:"bin"`
	// Node is the node binary found at install time ("" = none recorded):
	// Command runs the bin with it so a daemon whose PATH lacks node (nvm,
	// systemd --user) still starts it.
	Node        string    `json:"node,omitempty"`
	InstalledAt time.Time `json:"installed_at"`
}

// Installed is one installed version.
type Installed struct {
	Manifest
	// Dir is the version directory.
	Dir string `json:"dir"`
	// Current marks the version `current` points at.
	Current bool `json:"current,omitempty"`
}

// Command is the argv that starts the installed adapter: [node, bin] when
// the recorded node is still an executable, else [bin] (its shebang).
func (i Installed) Command() []string {
	if i.Node != "" && isExec(i.Node) {
		return []string{i.Node, i.Bin}
	}
	return []string{i.Bin}
}

func isExec(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir() && fi.Mode().Perm()&0o111 != 0
}

func readManifest(dir string) (Installed, error) {
	b, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return Installed{}, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return Installed{}, fmt.Errorf("%s: %w", filepath.Join(dir, manifestName), err)
	}
	return Installed{Manifest: m, Dir: dir}, nil
}

// List returns the installed versions of a harness, newest install first,
// with the current one marked. A harness never installed is an empty list.
func List(dir, harness string) ([]Installed, error) {
	if _, err := Lookup(harness); err != nil {
		return nil, err
	}
	hdir := filepath.Join(dir, harness)
	ents, err := os.ReadDir(hdir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cur, _ := currentVersion(hdir)
	var out []Installed
	for _, e := range ents {
		if !e.IsDir() || !ValidVersion(e.Name()) {
			continue
		}
		in, err := readManifest(filepath.Join(hdir, e.Name()))
		if err != nil || in.Version != e.Name() || in.Harness != harness {
			continue
		}
		in.Current = e.Name() == cur
		out = append(out, in)
	}
	slices.SortFunc(out, func(a, b Installed) int { return b.InstalledAt.Compare(a.InstalledAt) })
	return out, nil
}

func currentVersion(hdir string) (string, error) {
	t, err := os.Readlink(filepath.Join(hdir, currentName))
	if err != nil {
		return "", err
	}
	if !ValidVersion(t) {
		return "", fmt.Errorf("acp: %s points at %q", filepath.Join(hdir, currentName), t)
	}
	return t, nil
}

// Current returns the install `current` points at (ErrNotInstalled when
// none or when it points at a version that is gone).
func Current(dir, harness string) (Installed, error) {
	if _, err := Lookup(harness); err != nil {
		return Installed{}, err
	}
	hdir := filepath.Join(dir, harness)
	v, err := currentVersion(hdir)
	if err != nil {
		return Installed{}, fmt.Errorf("%w: %s", ErrNotInstalled, harness)
	}
	return Get(dir, harness, v)
}

// Get returns one installed version.
func Get(dir, harness, version string) (Installed, error) {
	if _, err := Lookup(harness); err != nil {
		return Installed{}, err
	}
	if !ValidVersion(version) {
		return Installed{}, fmt.Errorf("acp: invalid version %q", version)
	}
	in, err := readManifest(filepath.Join(dir, harness, version))
	if err != nil || in.Version != version || in.Harness != harness {
		return Installed{}, fmt.Errorf("%w: %s %s", ErrNotInstalled, harness, version)
	}
	cur, _ := currentVersion(filepath.Join(dir, harness))
	in.Current = cur == version
	if !isFile(in.Bin) {
		return Installed{}, fmt.Errorf("%w: %s %s (bin %s missing)", ErrNotInstalled, harness, version, in.Bin)
	}
	return in, nil
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// ForProgram returns the current managed install serving an acp_cmd whose
// program is program (base name = an adapter's Bin).
func ForProgram(dir, program string) (Installed, bool) {
	a, ok := ByBin(program)
	if !ok || dir == "" {
		return Installed{}, false
	}
	in, err := Current(dir, a.Harness)
	return in, err == nil
}

// Owner reports which managed install an ACP argv runs: the first two
// elements are checked for an absolute path inside <dir>/<harness>/<version>/.
func Owner(dir string, argv []string) (harness, version string, ok bool) {
	if dir == "" {
		return "", "", false
	}
	for i, a := range argv {
		if i > 1 {
			break
		}
		if !filepath.IsAbs(a) {
			continue
		}
		rel, err := filepath.Rel(dir, a)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) < 3 || !ValidVersion(parts[1]) {
			continue
		}
		if _, err := Lookup(parts[0]); err != nil {
			continue
		}
		return parts[0], parts[1], true
	}
	return "", "", false
}

// Use points `current` at an installed version (rollback).
func Use(dir, harness, version string) (Installed, error) {
	in, err := Get(dir, harness, version)
	if err != nil {
		return Installed{}, err
	}
	if err := setCurrent(filepath.Join(dir, harness), version); err != nil {
		return Installed{}, err
	}
	in.Current = true
	return in, nil
}

// setCurrent replaces the current symlink atomically (symlink + rename).
func setCurrent(hdir, version string) error {
	tmp := filepath.Join(hdir, fmt.Sprintf(".current-%d", time.Now().UnixNano()))
	if err := os.Symlink(version, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(hdir, currentName)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Remove deletes one installed version, or every version and the pointer
// when version is "". Removing the current version needs force (running ACP
// sessions may use it); the pointer is then removed too.
func Remove(dir, harness, version string, force bool) ([]string, error) {
	if _, err := Lookup(harness); err != nil {
		return nil, err
	}
	hdir := filepath.Join(dir, harness)
	cur, _ := currentVersion(hdir)
	var targets []string
	if version == "" {
		list, err := List(dir, harness)
		if err != nil {
			return nil, err
		}
		for _, in := range list {
			targets = append(targets, in.Version)
		}
	} else {
		if !ValidVersion(version) {
			return nil, fmt.Errorf("acp: invalid version %q", version)
		}
		if _, err := os.Stat(filepath.Join(hdir, version)); err != nil {
			return nil, fmt.Errorf("%w: %s %s", ErrNotInstalled, harness, version)
		}
		targets = []string{version}
	}
	if slices.Contains(targets, cur) && !force {
		return nil, fmt.Errorf("acp: %s %s is the current version (use --force, or install another one first)", harness, cur)
	}
	var removed []string
	for _, v := range targets {
		if v == cur {
			if err := os.Remove(filepath.Join(hdir, currentName)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return removed, err
			}
		}
		if err := os.RemoveAll(filepath.Join(hdir, v)); err != nil {
			return removed, err
		}
		removed = append(removed, v)
	}
	return removed, nil
}
