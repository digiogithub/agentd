// Command agentd-hub is the self-hosted team hub of agentd team channels
// (docs/design/team-channels.md): it registers its own route on an
// agentd-relay, admits member daemons with one-time invites, and stores and
// distributes the admin-signed team roster.
//
//	agentd-hub init   --state DIR --team NAME --relay URL [--join-token-env VAR] [--ttl 1h]
//	agentd-hub serve  --state DIR [--relay URL] [--join-token-env VAR] [--log-level info]
//	agentd-hub status --state DIR [--json]
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/digiogithub/agentd/internal/hub"
	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/version"
)

const usage = `usage:
  agentd-hub init   --state DIR --team NAME --relay URL [--join-token-env VAR] [--ttl 1h]
  agentd-hub serve  --state DIR [--relay URL] [--join-token-env VAR] [--log-level info]
  agentd-hub status --state DIR [--json]
  agentd-hub audit verify --state DIR
  agentd-hub version`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "agentd-hub:", err)
		os.Exit(1)
	}
}

func run(args []string, out, errw io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "init":
		return cmdInit(args[1:], out, errw)
	case "serve":
		return cmdServe(args[1:], errw)
	case "status":
		return cmdStatus(args[1:], out)
	case "audit":
		return cmdAudit(args[1:], out)
	case "version", "--version", "-version":
		fmt.Fprintln(out, "agentd-hub", version.Version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprintln(out, usage)
		return nil
	}
	return fmt.Errorf("unknown command %q\n%s", args[0], usage)
}

func cmdInit(args []string, out, errw io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(errw)
	state := fs.String("state", "", "state directory (created 0700)")
	teamName := fs.String("team", "", "team name ([a-z0-9._-]{1,64})")
	relay := fs.String("relay", "", "agentd-relay base URL (https://, wss://; http only on loopback)")
	tokenEnv := fs.String("join-token-env", "", "environment variable holding the relay join token (recorded for serve)")
	ttl := fs.Duration("ttl", hub.DefaultBootstrapTTL, "bootstrap invite lifetime (max 24h)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *state == "" || *teamName == "" || *relay == "" {
		return errors.New("init needs --state, --team and --relay")
	}
	res, err := hub.Init(hub.InitOptions{Dir: *state, Team: *teamName, RelayURL: *relay, JoinTokenEnv: *tokenEnv, TTL: *ttl})
	if err != nil {
		return err
	}
	link := res.Invite.String()
	if q, qerr := qrcode.New(link, qrcode.Low); qerr == nil {
		fmt.Fprintln(out, q.ToSmallString(false))
	} else {
		fmt.Fprintf(errw, "(QR not rendered: %v)\n", qerr)
	}
	fmt.Fprintf(out, "Team:   %s\nRoute:  %s\nRelay:  %s\n", *teamName, res.Route, *relay)
	fmt.Fprintf(out, "Link:   %s\n", link)
	fmt.Fprintf(out, "Bootstrap invite (one use) valid until %s.\n", res.Expires.Local().Format(time.DateTime))
	fmt.Fprintln(out, "Start the hub with `agentd-hub serve --state DIR`, then on the first admin's host run")
	fmt.Fprintln(out, "`agentd team join <link>` and sign the genesis roster from that admin's app.")
	return nil
}

func cmdServe(args []string, errw io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(errw)
	state := fs.String("state", "", "state directory (from agentd-hub init)")
	relay := fs.String("relay", "", "agentd-relay base URL (default: the one recorded by init)")
	tokenEnv := fs.String("join-token-env", "", "environment variable holding the relay join token (default: the one recorded by init)")
	logLevel := fs.String("log-level", "info", "debug|info|warn|error")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *state == "" {
		return errors.New("serve needs --state")
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(*logLevel)); err != nil {
		return fmt.Errorf("bad --log-level: %w", err)
	}
	log := slog.New(slog.NewTextHandler(errw, &slog.HandlerOptions{Level: lvl}))

	envName := *tokenEnv
	if envName == "" {
		envName = recordedTokenEnv(*state)
	}
	token := ""
	if envName != "" {
		if token = os.Getenv(envName); token == "" {
			log.Warn("the join token variable is not set: the relay refuses the hub if it requires a token", "var", envName)
		}
	}
	srv, err := hub.Open(hub.Config{Dir: *state, RelayURL: *relay, JoinToken: token, Log: log})
	if err != nil {
		return err
	}
	if err := srv.Start(); err != nil {
		_ = srv.Close()
		return err
	}
	log.Info("agentd-hub serving", "team", srv.Team(), "route", srv.Route(), "relay", srv.RelayURL(),
		"roster_version", srv.RosterVersion(), "version", version.Version)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	log.Info("agentd-hub stopping")
	return srv.Close()
}

// recordedTokenEnv reads the join token variable name init recorded.
func recordedTokenEnv(dir string) string {
	st, err := hubstore.Open(dir + "/" + hub.DBFileName)
	if err != nil {
		return ""
	}
	defer st.Close()
	v, _ := st.Meta(context.Background(), hubstore.MetaJoinTokenEnv)
	return v
}

func cmdStatus(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	state := fs.String("state", "", "state directory")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *state == "" {
		return errors.New("status needs --state")
	}
	st, err := hub.Status(*state)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}
	genesis := st.Genesis
	if genesis == "" {
		genesis = "- (waiting for the genesis roster)"
	}
	audit := "ok"
	if !st.AuditOK {
		audit = "BROKEN CHAIN"
	}
	fmt.Fprintf(out, "Team:            %s\nRoute:           %s\nRelay:           %s\nGenesis:         %s\n",
		st.Team, st.Route, st.RelayURL, genesis)
	fmt.Fprintf(out, "Roster version:  %d\nMembers:         %d\nPending members: %d\nPending devices: %d\nLive invites:    %d\n",
		st.RosterVersion, st.Members, st.PendingMembers, st.PendingDevices, st.LiveInvites)
	fmt.Fprintf(out, "Audit:           %d entries, %s\n", st.AuditEntries, audit)
	return nil
}

// cmdAudit: `agentd-hub audit verify --state DIR` checks the audit hash chain.
func cmdAudit(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "verify" {
		return errors.New("usage: agentd-hub audit verify --state DIR")
	}
	fs := flag.NewFlagSet("audit verify", flag.ContinueOnError)
	state := fs.String("state", "", "state directory")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *state == "" {
		return errors.New("audit verify needs --state")
	}
	n, err := hub.VerifyAudit(filepath.Join(*state, hub.AuditFileName))
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "audit chain ok: %d entries\n", n)
	return nil
}
