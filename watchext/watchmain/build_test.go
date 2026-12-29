package watchmain

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseModule(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "go.mod"), []byte("module x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for s, ok := range map[string]bool{"example.com/a/b": true, "example.com/a@v1.2.3": true, "example.com/a=" + d: true, "": false, "-x": false,
		"example.com/a@-x": false, "example.com/a=": false, "example.com/a=/nonexistent": false, "a\"b": false} {
		if _, err := parseModule(s); (err == nil) != ok {
			t.Errorf("%q: %v", s, err)
		}
	}
}

// The new binary has the official extensions and the added one.
func TestBuildWithLocalExtension(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles a binary")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go in PATH")
	}
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	ext := t.TempDir()
	for n, s := range map[string]string{
		"go.mod": "module example.com/hello\n\ngo 1.27\n",
		"x.go": `package hello

import (
	"context"

	"github.com/digiogithub/agentd/watchext"
)

func init() {
	watchext.Register(watchext.Extension{Name: "hello", Summary: "hi", Access: func(map[string]string) []string { return nil },
		Poll: func(context.Context, watchext.Request) (watchext.Result, error) { return watchext.Result{}, nil }})
}
`} {
		if err := os.WriteFile(filepath.Join(ext, n), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out := filepath.Join(t.TempDir(), "w")
	var so, se bytes.Buffer
	if err := run([]string{"build", "--with", "example.com/hello=" + ext, "--agentd", repo, "-o", out}, &so, &se); err != nil {
		t.Fatalf("%v\n%s", err, se.String())
	}
	b, err := exec.Command(out, "exts").Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"hello\t", "google-chat\t", "gmail\t", "imap\t", "telegram\t"} {
		if !strings.Contains(string(b), n) {
			t.Errorf("%s missing in %s", n, b)
		}
	}
}
