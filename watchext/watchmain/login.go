package watchmain

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/watch"
	"github.com/digiogithub/agentd/watchext/internal/msgraph"
)

// stateDir is the state directory of the service.
func stateDir(flag string) (string, error) {
	if flag != "" {
		return filepath.Abs(flag)
	}
	d, err := config.StateDir()
	return filepath.Join(d, "watch"), err
}

// login signs in to a service that extensions read. The session stays on this
// computer, in the state directory of agentd-watch.
func login(args []string, out, errw io.Writer) error {
	if len(args) == 0 || args[0] != "microsoft" {
		return errors.New("usage: agentd-watch login microsoft [--teams] [--device] [--client ID] [--tenant T] [--port N]")
	}
	l := msgraph.Login{Out: out}
	fs := flag.NewFlagSet("login microsoft", flag.ContinueOnError)
	fs.SetOutput(errw)
	state := fs.String("state", "", "state directory of the service (default: $XDG_STATE_HOME/agentd/watch)")
	fs.BoolVar(&l.Teams, "teams", false, "also read Teams chats (work or school accounts)")
	fs.BoolVar(&l.Device, "device", false, "sign in with a code on another device (many organizations block it)")
	fs.StringVar(&l.Client, "client", "", "application (client) id of your own app registration")
	fs.StringVar(&l.Tenant, "tenant", "", "directory id or domain (default: any account)")
	fs.IntVar(&l.Port, "port", 0, "local port that receives the answer, to forward it over SSH (default: any)")
	noBrowser := fs.Bool("no-browser", false, "only print the address")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	dir, err := stateDir(*state)
	if err != nil {
		return err
	}
	if !*noBrowser {
		l.Open = openBrowser
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	account, err := msgraph.SignIn(ctx, filepath.Join(dir, watch.CredentialsDir), l)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Signed in as %s.\nAdd a source: agentd watch source add mail --ext outlook --set account=%s\n", account, account)
	return nil
}

func logout(args []string, out, errw io.Writer) error {
	if len(args) == 0 || args[0] != "microsoft" {
		return errors.New("usage: agentd-watch logout microsoft ACCOUNT")
	}
	fs := flag.NewFlagSet("logout microsoft", flag.ContinueOnError)
	fs.SetOutput(errw)
	state := fs.String("state", "", "state directory of the service")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	dir, err := stateDir(*state)
	if err != nil {
		return err
	}
	if err := msgraph.Remove(filepath.Join(dir, watch.CredentialsDir), fs.Arg(0)); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: signed out of this computer. To revoke the permission too: https://myapps.microsoft.com or, for a personal account, https://account.live.com/consent/Manage\n", fs.Arg(0))
	return nil
}

func openBrowser(addr string) error {
	prog := "xdg-open"
	if runtime.GOOS == "darwin" {
		prog = "open"
	}
	c := exec.Command(prog, addr)
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}
