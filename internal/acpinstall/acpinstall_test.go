package acpinstall

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const testPkg = "@agentclientprotocol/claude-agent-acp"

// fakeTarball is an npm-style tarball (entries under package/) with a tiny
// bin script.
func fakeTarball(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	pj, _ := json.Marshal(map[string]any{"name": testPkg, "version": version, "bin": map[string]string{"claude-agent-acp": "dist/index.js"}})
	for _, f := range []struct {
		name string
		mode int64
		body []byte
	}{
		{"package/package.json", 0o644, pj},
		{"package/dist/index.js", 0o755, []byte("#!/bin/sh\necho fake acp " + version + "\n")},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(f.body)
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func sri(b []byte) string {
	s := sha512.Sum512(b)
	return "sha512-" + base64.StdEncoding.EncodeToString(s[:])
}

// fakeInstaller extracts the tarball like npm would (prefix/node_modules/<pkg>).
type fakeInstaller struct{ calls atomic.Int32 }

func (f *fakeInstaller) Install(_ context.Context, prefix, tarball string) error {
	f.calls.Add(1)
	fh, err := os.Open(tarball)
	if err != nil {
		return err
	}
	defer fh.Close()
	gz, err := gzip.NewReader(fh)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	root := filepath.Join(prefix, "node_modules", filepath.FromSlash(testPkg))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(h.Name, "package/")
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		b, _ := io.ReadAll(tr)
		if err := os.WriteFile(p, b, os.FileMode(h.Mode)); err != nil {
			return err
		}
	}
}

// registry serves metadata and tarballs for versions; integrityOverride
// replaces the advertised integrity when set.
func registry(t *testing.T, tarballs map[string][]byte, integrityOverride string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var downloads atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.EscapedPath()
		if v, ok := strings.CutPrefix(path, "/tgz/"); ok {
			downloads.Add(1)
			_, _ = w.Write(tarballs[v])
			return
		}
		prefix := "/" + strings.ReplaceAll(testPkg, "/", "%2F") + "/"
		v, ok := strings.CutPrefix(path, prefix)
		tb, found := tarballs[v]
		if !ok || !found {
			http.NotFound(w, r)
			return
		}
		integ := sri(tb)
		if integrityOverride != "" {
			integ = integrityOverride
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"name": testPkg, "version": v,
			"dist": map[string]string{"tarball": srv.URL + "/tgz/" + v, "integrity": integ}})
	}))
	t.Cleanup(srv.Close)
	return srv, &downloads
}

func newManager(t *testing.T, url string, inst Installer) *Manager {
	return &Manager{Dir: t.TempDir(), Registry: url, Installer: inst,
		LookPath: func(name string) (string, error) { return "", exec.ErrNotFound }}
}

func TestInstallUseRemove(t *testing.T) {
	srv, downloads := registry(t, map[string][]byte{"1.0.0": fakeTarball(t, "1.0.0"), "1.1.0": fakeTarball(t, "1.1.0")}, "")
	fi := &fakeInstaller{}
	m := newManager(t, srv.URL, fi)
	ctx := context.Background()

	r1, err := m.Install(ctx, "claude", Options{Version: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	if r1.Version != "1.0.0" || !r1.Current || r1.Pinned || r1.Already || r1.Previous != "" {
		t.Fatalf("first install: %+v", r1)
	}
	if want := filepath.Join(m.Dir, "claude", "1.0.0", "node_modules", "@agentclientprotocol", "claude-agent-acp", "dist", "index.js"); r1.Bin != want {
		t.Fatalf("bin %s, want %s", r1.Bin, want)
	}
	if fi, _ := os.Stat(filepath.Join(m.Dir, "claude")); fi.Mode().Perm() != 0o700 {
		t.Fatalf("harness dir mode %v", fi.Mode().Perm())
	}
	if got := r1.Command(); len(got) != 1 || got[0] != r1.Bin {
		t.Fatalf("command without node: %v", got)
	}
	out, err := exec.Command(r1.Command()[0]).Output()
	if err != nil || !strings.Contains(string(out), "fake acp 1.0.0") {
		t.Fatalf("run bin: %q %v", out, err)
	}

	again, err := m.Install(ctx, "claude", Options{Version: "1.0.0"})
	if err != nil || !again.Already || downloads.Load() != 1 {
		t.Fatalf("reinstall: %+v %v downloads=%d", again, err, downloads.Load())
	}

	r2, err := m.Install(ctx, "claude", Options{Version: "1.1.0"})
	if err != nil || r2.Previous != "1.0.0" || !r2.Current {
		t.Fatalf("update: %+v %v", r2, err)
	}
	cur, err := Current(m.Dir, "claude")
	if err != nil || cur.Version != "1.1.0" {
		t.Fatalf("current %+v %v", cur, err)
	}
	if in, ok := ForProgram(m.Dir, "/usr/bin/claude-agent-acp"); !ok || in.Version != "1.1.0" {
		t.Fatalf("ForProgram: %+v %v", in, ok)
	}
	if _, ok := ForProgram(m.Dir, "codex-acp"); ok {
		t.Fatal("codex not installed")
	}
	if h, v, ok := Owner(m.Dir, []string{"/usr/bin/node", cur.Bin}); !ok || h != "claude" || v != "1.1.0" {
		t.Fatalf("Owner: %s %s %v", h, v, ok)
	}
	if _, _, ok := Owner(m.Dir, []string{"/usr/bin/npx", "-y", "x"}); ok {
		t.Fatal("npx is not managed")
	}
	list, _ := List(m.Dir, "claude")
	if len(list) != 2 || !list[0].Current || list[0].Version != "1.1.0" {
		t.Fatalf("list %+v", list)
	}

	// Rollback, then remove.
	if _, err := Use(m.Dir, "claude", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if cur, _ := Current(m.Dir, "claude"); cur.Version != "1.0.0" {
		t.Fatalf("after use: %+v", cur)
	}
	if _, err := Remove(m.Dir, "claude", "1.0.0", false); err == nil {
		t.Fatal("removing current without force must fail")
	}
	if got, err := Remove(m.Dir, "claude", "1.1.0", false); err != nil || len(got) != 1 {
		t.Fatalf("remove 1.1.0: %v %v", got, err)
	}
	if got, err := Remove(m.Dir, "claude", "", true); err != nil || len(got) != 1 {
		t.Fatalf("remove all: %v %v", got, err)
	}
	if _, err := Current(m.Dir, "claude"); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("current after remove: %v", err)
	}
}

func TestInstallIntegrityMismatch(t *testing.T) {
	tb := fakeTarball(t, "1.0.0")
	bad := sri([]byte("something else"))
	srv, _ := registry(t, map[string][]byte{"1.0.0": tb}, bad)
	fi := &fakeInstaller{}
	m := newManager(t, srv.URL, fi)
	_, err := m.Install(context.Background(), "claude", Options{Version: "1.0.0"})
	if !errors.Is(err, ErrIntegrity) {
		t.Fatalf("err %v, want integrity", err)
	}
	if fi.calls.Load() != 0 {
		t.Fatal("installer ran on an unverified tarball")
	}
	if list, _ := List(m.Dir, "claude"); len(list) != 0 {
		t.Fatalf("left installs: %+v", list)
	}
	ents, _ := os.ReadDir(filepath.Join(m.Dir, "claude"))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), stagingPref) {
			t.Fatalf("staging dir left: %s", e.Name())
		}
	}
}

// The pinned version must match the pinned integrity even when the registry
// advertises another one.
func TestInstallPinnedIntegrity(t *testing.T) {
	saved := Adapters
	t.Cleanup(func() { Adapters = saved })
	tb := fakeTarball(t, "2.0.0")
	Adapters = []Adapter{{Harness: "claude", Package: testPkg, Bin: "claude-agent-acp", Version: "2.0.0", Integrity: sri([]byte("pinned"))}}
	srv, _ := registry(t, map[string][]byte{"2.0.0": tb}, "")
	m := newManager(t, srv.URL, &fakeInstaller{})
	if _, err := m.Install(context.Background(), "claude", Options{}); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("err %v, want integrity (pin mismatch)", err)
	}
	Adapters[0].Integrity = sri(tb)
	r, err := m.Install(context.Background(), "claude", Options{})
	if err != nil || !r.Pinned || r.Version != "2.0.0" {
		t.Fatalf("pinned install: %+v %v", r, err)
	}
}

func TestInstallNeedsNodeAndNPM(t *testing.T) {
	m := &Manager{Dir: t.TempDir(), Registry: "http://127.0.0.1:1", LookPath: func(string) (string, error) { return "", exec.ErrNotFound }}
	if _, err := m.Install(context.Background(), "claude", Options{Version: "1.0.0"}); !errors.Is(err, ErrNoNode) {
		t.Fatalf("err %v, want ErrNoNode", err)
	}
}

func TestInstallRejects(t *testing.T) {
	m := &Manager{Dir: t.TempDir(), Registry: "http://example.com", Installer: &fakeInstaller{}}
	if _, err := m.Install(context.Background(), "pando", Options{}); !errors.Is(err, ErrUnknownHarness) {
		t.Fatalf("unknown harness: %v", err)
	}
	if _, err := m.Install(context.Background(), "claude", Options{Version: "../x"}); err == nil {
		t.Fatal("bad version accepted")
	}
	if _, err := m.Install(context.Background(), "claude", Options{Version: "1.0.0"}); err == nil || !strings.Contains(err.Error(), "https only") {
		t.Fatalf("plain http registry: %v", err)
	}
}

func TestSHA512Of(t *testing.T) {
	if _, err := sha512Of("sha1-abc"); err == nil {
		t.Fatal("sha1 only accepted")
	}
	if d, err := sha512Of("sha1-x " + sri([]byte("a"))); err != nil || len(d) != 64 {
		t.Fatalf("%v %v", d, err)
	}
}

// The pins are well formed.
func TestPins(t *testing.T) {
	for _, a := range Adapters {
		if !ValidVersion(a.Version) {
			t.Errorf("%s: version %q", a.Harness, a.Version)
		}
		if _, err := sha512Of(a.Integrity); err != nil {
			t.Errorf("%s: integrity %v", a.Harness, err)
		}
	}
}
