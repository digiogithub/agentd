// Package watchmain is the agentd-watch program. cmd/agentd-watch and the
// binaries of `agentd-watch build` are this plus the extensions they import.
package watchmain

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/version"
	"github.com/digiogithub/agentd/internal/watch"
	"github.com/digiogithub/agentd/watchext"
)

const usage = `usage:
  agentd-watch serve [--socket PATH] [--state DIR] [--log-level info]
  agentd-watch exts                       list the extensions this binary has
  agentd-watch login microsoft [--teams] [--device] [--client ID] [--tenant T] [--port N] [--no-browser]
                                          sign in for the extensions outlook and teams
  agentd-watch logout microsoft ACCOUNT
  agentd-watch build --with MODULE[@VERSION][=DIR] [-o FILE] [--agentd DIR]
                                          make an agentd-watch with more extensions
                                          (needs Go; repeat --with for each one)
  agentd-watch version

Manage sources and subscriptions with: agentd watch --help`

// Main runs the program with the process's arguments and exits on error.
func Main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "agentd-watch:", err)
		os.Exit(1)
	}
}

func run(args []string, out, errw io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "serve":
		return serve(args[1:], errw)
	case "exts":
		for _, x := range watchext.All() {
			fmt.Fprintf(out, "%s\t%s\n", x.Name, x.Summary)
		}
		return nil
	case "login":
		return login(args[1:], out, errw)
	case "logout":
		return logout(args[1:], out, errw)
	case "build":
		return build(args[1:], out, errw)
	case "version", "--version", "-version":
		fmt.Fprintln(out, "agentd-watch", version.Version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprintln(out, usage)
		return nil
	}
	return fmt.Errorf("unknown command %q\n%s", args[0], usage)
}

func serve(args []string, errw io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(errw)
	socket := fs.String("socket", "", "agentd socket (default: the user's daemon)")
	state := fs.String("state", "", "state directory (default: $XDG_STATE_HOME/agentd/watch)")
	level := fs.String("log-level", "info", "debug, info, warn or error")
	if err := fs.Parse(args); err != nil {
		return err
	}
	var lv slog.Level
	if err := lv.UnmarshalText([]byte(*level)); err != nil {
		return err
	}
	if *socket == "" {
		*socket = config.SocketPath()
	}
	dir, err := stateDir(*state)
	if err != nil {
		return err
	}
	*state = dir
	if err := os.MkdirAll(*state, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(*state, "watch.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("already running (%s is locked)", lock.Name())
	}
	// Whoever started the service, it is not that session.
	for _, k := range []string{"AGENTD_ID", "AGENTD_TOKEN"} {
		_ = os.Unsetenv(k)
	}
	log := slog.New(slog.NewTextHandler(errw, &slog.HandlerOptions{Level: lv}))
	o := watch.Options{Dir: *state, Version: version.Version, Log: log}
	// A bad config or a busy port must not silence the other sources.
	if cfg, err := config.LoadDefault(); err != nil {
		log.Error("config not read: webhooks are off", "err", err)
	} else if cfg.Watch.Webhook != "" {
		if o.Hooks, err = net.Listen("tcp", cfg.Watch.Webhook); err != nil {
			o.Hooks = nil
			log.Error("webhooks are off", "err", err)
		} else {
			log.Info("receiving webhooks", "addr", o.Hooks.Addr().String())
		}
	}
	e, err := watch.New(o)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("agentd-watch started", "version", version.Version, "socket", *socket, "state", *state)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); e.Link(ctx, *socket) }()
	err = e.Run(ctx)
	wg.Wait()
	return err
}
