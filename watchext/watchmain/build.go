package watchmain

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/digiogithub/agentd/internal/version"
	"github.com/digiogithub/agentd/watchext/internal/msgraph"
)

const agentdModule = "github.com/digiogithub/agentd"

var (
	modRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~/-]*$`)
	verRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_/-]*$`)
	releaseRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
)

// module is a --with value: MODULE[@VERSION][=DIR].
type module struct{ path, version, dir string }

func parseModule(s string) (module, error) {
	m := module{path: s}
	var hasDir bool
	m.path, m.dir, hasDir = strings.Cut(m.path, "=")
	m.path, m.version, _ = strings.Cut(m.path, "@")
	if !modRe.MatchString(m.path) || m.version != "" && !verRe.MatchString(m.version) || hasDir && m.dir == "" {
		return m, fmt.Errorf("--with %q is not MODULE[@VERSION][=DIR]", s)
	}
	if hasDir {
		d, err := filepath.Abs(m.dir)
		if err != nil {
			return m, err
		}
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err != nil {
			return m, fmt.Errorf("--with %s: %w", m.path, err)
		}
		m.dir = d
	}
	return m, nil
}

// build compiles this same agentd-watch plus the given extension packages,
// in a temporary module, with the user's Go.
func build(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(errw)
	var with []module
	fs.Func("with", "extension: MODULE[@VERSION], or MODULE=DIR for a local copy (repeatable)", func(s string) error {
		m, err := parseModule(s)
		with = append(with, m)
		return err
	})
	output := fs.String("o", "agentd-watch", "output file")
	local := fs.String("agentd", "", "agentd source directory (default: this version, downloaded)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(with) == 0 || fs.NArg() > 0 {
		return errors.New("usage: agentd-watch build --with MODULE[@VERSION][=DIR] [-o FILE] [--agentd DIR]")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return errors.New("building needs Go: https://go.dev/dl/")
	}
	target, err := filepath.Abs(*output)
	if err != nil {
		return err
	}
	base := module{path: agentdModule, version: "v" + version.Version}
	if *local != "" {
		if base, err = parseModule(agentdModule + "=" + *local); err != nil {
			return err
		}
	} else if !releaseRe.MatchString(version.Version) {
		return fmt.Errorf("this is a development build (%s): give the agentd sources with --agentd DIR", version.Version)
	}

	dir, err := os.MkdirTemp("", "agentd-watch-build-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	var src strings.Builder
	fmt.Fprintf(&src, "package main\n\nimport (\n\t_ %q\n\t%q\n", agentdModule+"/watchext/all", agentdModule+"/watchext/watchmain")
	for _, m := range with {
		fmt.Fprintf(&src, "\t_ %q\n", m.path)
	}
	src.WriteString(")\n\nfunc main() { watchmain.Main() }\n")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src.String()), 0o600); err != nil {
		return err
	}
	run := func(args ...string) error {
		fmt.Fprintln(errw, "go", strings.Join(args, " "))
		c := exec.Command(goBin, args...)
		c.Dir, c.Stdout, c.Stderr = dir, errw, errw
		c.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "CGO_ENABLED=0")
		if err := c.Run(); err != nil {
			return fmt.Errorf("go %s: %w", args[0], err)
		}
		return nil
	}
	if err := run("mod", "init", "agentd-watch-custom"); err != nil {
		return err
	}
	for _, m := range append([]module{base}, with...) {
		if m.dir != "" {
			err = run("mod", "edit", "-require="+m.path+"@v0.0.0", "-replace="+m.path+"="+m.dir)
		} else if m.version != "" {
			err = run("get", m.path+"@"+m.version)
		} else {
			err = run("get", m.path)
		}
		if err != nil {
			return err
		}
	}
	bin := filepath.Join(dir, "out")
	if err := run("build", "-trimpath", "-ldflags", "-s -w -X "+agentdModule+"/internal/version.Version="+version.Version+
		" -X "+agentdModule+"/watchext/internal/msgraph.DefaultClientID="+msgraph.DefaultClientID, "-o", bin, "."); err != nil {
		return err
	}
	// It starts, and says what it has (two extensions with one name do not).
	c := exec.Command(bin, "exts")
	c.Stderr = errw
	list, err := c.Output()
	if err != nil {
		return fmt.Errorf("the new binary does not start: %w", err)
	}
	if err := install(bin, target); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s\nextensions:\n%s", target, list)
	return nil
}

// install puts bin at target in one step: the service may be running it.
func install(bin, target string) error {
	in, err := os.Open(bin)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(target), ".agentd-watch-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = io.Copy(tmp, in)
	if err == nil {
		err = tmp.Chmod(0o755)
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}
