package acpinstall

import (
	"bytes"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// DefaultRegistry is the npm registry the adapters come from.
const DefaultRegistry = "https://registry.npmjs.org"

// Limits of one install.
const (
	maxMetadataBytes = 4 << 20
	maxTarballBytes  = 128 << 20
	httpTimeout      = 2 * time.Minute
)

// ErrNoNode: node or npm is missing (both are needed to install).
var ErrNoNode = errors.New("node and npm are required to install ACP adapters")

// ErrIntegrity: the tarball or the registry metadata does not match the
// expected sha512 integrity.
var ErrIntegrity = errors.New("integrity check failed")

// Installer runs the package manager step: install the (already verified)
// tarball into prefix. NPM is the real one; tests use a fake.
type Installer interface {
	Install(ctx context.Context, prefix, tarball string) error
}

// NPM installs with `npm install --omit=dev --no-audit --no-fund --prefix
// <prefix> <tarball>`. The package's own dependencies come from npm's
// registry with npm's checks (only the adapter tarball is pinned).
type NPM struct {
	Path   string // npm binary
	Env    []string
	Stdout io.Writer
	Stderr io.Writer
}

// Install implements Installer.
func (n NPM) Install(ctx context.Context, prefix, tarball string) error {
	cmd := exec.CommandContext(ctx, n.Path, "install", "--omit=dev", "--no-audit", "--no-fund", "--prefix", prefix, tarball)
	cmd.Dir = prefix
	cmd.Env = n.Env
	cmd.Stdout, cmd.Stderr = n.Stdout, n.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("npm install: %w", err)
	}
	return nil
}

// Manager installs adapters into Dir.
type Manager struct {
	Dir string
	// Registry is the npm registry base URL (DefaultRegistry when empty).
	Registry string
	// Client is the HTTP client (a 2 minute timeout client when nil).
	Client *http.Client
	// Installer is the package manager step (NPM with the npm found by
	// LookPath when nil; node and npm must then both be found).
	Installer Installer
	// LookPath finds node and npm (exec.LookPath when nil).
	LookPath func(name string) (string, error)
	// Log receives progress lines (nil = none).
	Log io.Writer
}

// Tools reports the node and npm binaries LookPath finds ("" = missing).
func (m *Manager) Tools() (node, npm string) {
	lp := m.LookPath
	if lp == nil {
		lp = exec.LookPath
	}
	if p, err := lp("node"); err == nil {
		node = absOr(p)
	}
	if p, err := lp("npm"); err == nil {
		npm = absOr(p)
	}
	return node, npm
}

func absOr(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

func (m *Manager) logf(format string, a ...any) {
	if m.Log != nil {
		fmt.Fprintf(m.Log, format+"\n", a...)
	}
}

// Options of an install.
type Options struct {
	// Version to install ("" = the pinned version of this build).
	Version string
	// Force reinstalls a version that is already installed.
	Force bool
	// KeepCurrent installs without moving `current`.
	KeepCurrent bool
}

// Result of an install.
type Result struct {
	Installed
	// Already: the version was installed before (nothing downloaded).
	Already bool `json:"already,omitempty"`
	// Previous is the version `current` pointed at before ("" = none).
	Previous string `json:"previous,omitempty"`
	// Pinned: Version is this build's pin.
	Pinned bool `json:"pinned"`
}

// Install installs a harness's adapter (the pinned version unless
// opt.Version) and points `current` at it. The previous versions stay on
// disk (rollback with Use; delete with Remove).
func (m *Manager) Install(ctx context.Context, harness string, opt Options) (Result, error) {
	ad, err := Lookup(harness)
	if err != nil {
		return Result{}, err
	}
	version := opt.Version
	if version == "" {
		version = ad.Version
	}
	if !ValidVersion(version) {
		return Result{}, fmt.Errorf("acp: invalid version %q", version)
	}
	if m.Dir == "" {
		return Result{}, errors.New("acp: no adapters directory")
	}
	hdir := filepath.Join(m.Dir, harness)
	if err := mkdirPrivate(hdir); err != nil {
		return Result{}, err
	}
	unlock, err := lockDir(hdir)
	if err != nil {
		return Result{}, err
	}
	defer unlock()

	res := Result{Pinned: version == ad.Version}
	res.Previous, _ = currentVersion(hdir)
	if in, err := Get(m.Dir, harness, version); err == nil && !opt.Force {
		res.Installed, res.Already = in, true
		if !opt.KeepCurrent && res.Previous != version {
			if err := setCurrent(hdir, version); err != nil {
				return Result{}, err
			}
		}
		res.Current = !opt.KeepCurrent || res.Previous == version
		return res, nil
	}

	node, npm := m.Tools()
	inst := m.Installer
	if inst == nil {
		if node == "" || npm == "" {
			return Result{}, fmt.Errorf("%w (node %s, npm %s): install Node.js >= 22 with npm, then retry", ErrNoNode, found(node), found(npm))
		}
		inst = NPM{Path: npm, Env: npmEnv(node), Stdout: m.Log, Stderr: m.Log}
	}

	want := ""
	if version == ad.Version {
		want = ad.Integrity
	}
	meta, err := m.metadata(ctx, ad.Package, version)
	if err != nil {
		return Result{}, err
	}
	if want != "" && meta.Dist.Integrity != want {
		return Result{}, fmt.Errorf("%w: registry metadata of %s@%s has integrity %q, this build pins %q", ErrIntegrity, ad.Package, version, meta.Dist.Integrity, want)
	}
	if want == "" {
		want = meta.Dist.Integrity
	}
	if !strings.Contains(want, "sha512-") {
		return Result{}, fmt.Errorf("%w: %s@%s has no sha512 integrity in the registry metadata", ErrIntegrity, ad.Package, version)
	}

	stage, err := os.MkdirTemp(hdir, stagingPref)
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(stage)
	if err := os.Chmod(stage, 0o700); err != nil {
		return Result{}, err
	}
	tgz := filepath.Join(stage, "package.tgz")
	m.logf("downloading %s@%s", ad.Package, version)
	if err := m.download(ctx, meta.Dist.Tarball, tgz, want); err != nil {
		return Result{}, err
	}
	prefix := filepath.Join(stage, "prefix")
	if err := mkdirPrivate(prefix); err != nil {
		return Result{}, err
	}
	m.logf("installing %s@%s (integrity verified)", ad.Package, version)
	if err := inst.Install(ctx, prefix, tgz); err != nil {
		return Result{}, err
	}
	binRel, err := packageBin(filepath.Join(prefix, "node_modules", filepath.FromSlash(ad.Package)), ad)
	if err != nil {
		return Result{}, err
	}
	final := filepath.Join(hdir, version)
	man := Manifest{
		Harness: harness, Package: ad.Package, Version: version, Integrity: want,
		Bin:  filepath.Join(final, "node_modules", filepath.FromSlash(ad.Package), binRel),
		Node: node, InstalledAt: time.Now().UTC(),
	}
	b, _ := json.MarshalIndent(man, "", "  ")
	if err := os.WriteFile(filepath.Join(prefix, manifestName), append(b, '\n'), 0o600); err != nil {
		return Result{}, err
	}
	// Move the old copy of the same version aside (Force), then rename the
	// staged prefix into place.
	var old string
	if _, err := os.Lstat(final); err == nil {
		old = filepath.Join(stage, "old")
		if err := os.Rename(final, old); err != nil {
			return Result{}, err
		}
	}
	if err := os.Rename(prefix, final); err != nil {
		if old != "" {
			_ = os.Rename(old, final)
		}
		return Result{}, err
	}
	if !opt.KeepCurrent {
		if err := setCurrent(hdir, version); err != nil {
			return Result{}, err
		}
	}
	in, err := Get(m.Dir, harness, version)
	if err != nil {
		return Result{}, err
	}
	res.Installed = in
	return res, nil
}

func found(p string) string {
	if p == "" {
		return "not found"
	}
	return p
}

// npmEnv: the caller's environment with node's directory first on PATH, so
// npm and the package scripts run with the node that was found.
func npmEnv(node string) []string {
	env := os.Environ()
	dir := filepath.Dir(node)
	for i, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			env[i] = "PATH=" + dir + string(os.PathListSeparator) + v
			return env
		}
	}
	return append(env, "PATH="+dir)
}

type npmMeta struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Dist    struct {
		Tarball   string `json:"tarball"`
		Integrity string `json:"integrity"`
	} `json:"dist"`
}

func (m *Manager) client() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	return &http.Client{Timeout: httpTimeout}
}

// metadata fetches <registry>/<package>/<version>.
func (m *Manager) metadata(ctx context.Context, pkg, version string) (npmMeta, error) {
	base := m.Registry
	if base == "" {
		base = DefaultRegistry
	}
	u := strings.TrimRight(base, "/") + "/" + url.PathEscape(pkg) + "/" + url.PathEscape(version)
	if err := checkURL(u); err != nil {
		return npmMeta{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return npmMeta{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := m.client().Do(req)
	if err != nil {
		return npmMeta{}, fmt.Errorf("acp: registry: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return npmMeta{}, fmt.Errorf("acp: %s@%s not found in the registry", pkg, version)
	}
	if resp.StatusCode != http.StatusOK {
		return npmMeta{}, fmt.Errorf("acp: registry answered %s for %s@%s", resp.Status, pkg, version)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetadataBytes+1))
	if err != nil {
		return npmMeta{}, fmt.Errorf("acp: registry: %w", err)
	}
	if len(body) > maxMetadataBytes {
		return npmMeta{}, fmt.Errorf("acp: registry metadata of %s@%s too large", pkg, version)
	}
	var meta npmMeta
	if err := json.Unmarshal(body, &meta); err != nil {
		return npmMeta{}, fmt.Errorf("acp: registry metadata of %s@%s: %w", pkg, version, err)
	}
	if meta.Name != pkg || meta.Version != version || meta.Dist.Tarball == "" {
		return npmMeta{}, fmt.Errorf("acp: registry metadata does not describe %s@%s", pkg, version)
	}
	return meta, nil
}

// checkURL: https, or http only on a loopback host.
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("acp: bad url: %w", err)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		h := u.Hostname()
		if h == "localhost" {
			return nil
		}
		if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
			return nil
		}
	}
	return fmt.Errorf("acp: refusing %s url %s (https only)", u.Scheme, u.Redacted())
}

// download fetches the tarball to path and checks it against the sha512
// SRI integrity before returning; a mismatch removes the file.
func (m *Manager) download(ctx context.Context, tarball, path, integrity string) error {
	if err := checkURL(tarball); err != nil {
		return err
	}
	want, err := sha512Of(integrity)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tarball, nil)
	if err != nil {
		return err
	}
	resp, err := m.client().Do(req)
	if err != nil {
		return fmt.Errorf("acp: download: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("acp: download answered %s", resp.Status)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha512.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, maxTarballBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("acp: download: %w", err)
	}
	if n > maxTarballBytes {
		_ = os.Remove(path)
		return fmt.Errorf("acp: tarball larger than %d bytes", maxTarballBytes)
	}
	if got := h.Sum(nil); !bytes.Equal(got, want) {
		_ = os.Remove(path)
		return fmt.Errorf("%w: tarball sha512 %s, expected %s", ErrIntegrity, hex.EncodeToString(got[:8]), hex.EncodeToString(want[:8]))
	}
	return nil
}

// sha512Of extracts the sha512 digest of an SRI string (space separated
// hash-options; other algorithms are ignored).
func sha512Of(sri string) ([]byte, error) {
	for _, f := range strings.Fields(sri) {
		b64, ok := strings.CutPrefix(f, "sha512-")
		if !ok {
			continue
		}
		if i := strings.IndexByte(b64, '?'); i >= 0 {
			b64 = b64[:i]
		}
		d, err := base64.StdEncoding.DecodeString(b64)
		if err != nil || len(d) != sha512.Size {
			return nil, fmt.Errorf("%w: malformed sha512 integrity", ErrIntegrity)
		}
		return d, nil
	}
	return nil, fmt.Errorf("%w: no sha512 integrity", ErrIntegrity)
}

// packageBin reads the installed package.json and returns the relative path
// of its bin script (bin as a string, or the entry named ad.Bin, or the only
// entry). The script must be a regular file inside the package.
func packageBin(pkgDir string, ad Adapter) (string, error) {
	b, err := os.ReadFile(filepath.Join(pkgDir, "package.json"))
	if err != nil {
		return "", fmt.Errorf("acp: %s not installed by npm: %w", ad.Package, err)
	}
	var pj struct {
		Name string          `json:"name"`
		Bin  json.RawMessage `json:"bin"`
	}
	if err := json.Unmarshal(b, &pj); err != nil {
		return "", fmt.Errorf("acp: %s/package.json: %w", ad.Package, err)
	}
	if pj.Name != ad.Package {
		return "", fmt.Errorf("acp: installed package is %q, expected %q", pj.Name, ad.Package)
	}
	var rel string
	var one string
	var many map[string]string
	switch {
	case json.Unmarshal(pj.Bin, &one) == nil && one != "":
		rel = one
	case json.Unmarshal(pj.Bin, &many) == nil && len(many) > 0:
		if r, ok := many[ad.Bin]; ok {
			rel = r
		} else if len(many) == 1 {
			for _, r := range many {
				rel = r
			}
		}
	}
	if rel == "" {
		return "", fmt.Errorf("acp: %s has no bin %q in package.json", ad.Package, ad.Bin)
	}
	rel = filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("acp: %s bin %q leaves the package", ad.Package, rel)
	}
	if !isFile(filepath.Join(pkgDir, rel)) {
		return "", fmt.Errorf("acp: %s bin %s missing after install", ad.Package, rel)
	}
	return rel, nil
}

func mkdirPrivate(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// lockDir takes an exclusive flock on <dir>/.lock (one install per harness at
// a time).
func lockDir(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
