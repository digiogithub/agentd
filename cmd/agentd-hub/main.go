// Command agentd-hub is the self-hosted team hub of agentd team channels
// (docs/design/team-channels.md): it registers its own route on an
// agentd-relay, admits member daemons with one-time invites, and stores and
// distributes the admin-signed team roster.
//
//	agentd-hub init   --state DIR --team NAME --relay URL [--join-token-env VAR] [--ttl 1h]
//	agentd-hub serve  --state DIR [--relay URL] [--join-token-env VAR] [--log-level info]
//	agentd-hub status --state DIR [--team NAME] [--json]
//	agentd-hub ls     --state DIR [--json]
//
// One state dir may hold several teams (internal/hub/multi.go): init with
// another --team adds one, serve runs them all, each with its own key, route
// and database.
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
	"text/tabwriter"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/digiogithub/agentd/internal/hub"
	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/version"
)

const usage = `usage:
  agentd-hub init   --state DIR --team NAME --relay URL [--join-token-env VAR] [--ttl 1h]
  agentd-hub serve  --state DIR [--relay URL] [--join-token-env VAR] [--log-level info]
  agentd-hub ls     --state DIR [--json]
  agentd-hub status --state DIR [--team NAME] [--json]
  agentd-hub audit verify --state DIR [--team NAME]
  agentd-hub version

One hub serves several private teams: run init again with the same --state and
another --team (a running hub picks it up within seconds). Each team has its own
key, relay route, database and audit log, in DIR (the first) or DIR/teams/NAME.`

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
	case "ls":
		return cmdLs(args[1:], out)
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
	dir, err := hub.InitDir(*state, *teamName)
	if err != nil {
		return err
	}
	res, err := hub.Init(hub.InitOptions{Dir: dir, Team: *teamName, RelayURL: *relay, JoinTokenEnv: *tokenEnv, TTL: *ttl})
	if err != nil {
		return err
	}
	link := res.Invite.String()
	if q, qerr := qrcode.New(link, qrcode.Low); qerr == nil {
		fmt.Fprintln(out, q.ToSmallString(false))
	} else {
		fmt.Fprintf(errw, "(QR not rendered: %v)\n", qerr)
	}
	fmt.Fprintf(out, "Team:   %s\nState:  %s\nRoute:  %s\nRelay:  %s\n", *teamName, dir, res.Route, *relay)
	fmt.Fprintf(out, "Link:   %s\n", link)
	fmt.Fprintf(out, "Bootstrap invite (one use) valid until %s.\n", res.Expires.Local().Format(time.DateTime))
	fmt.Fprintln(out, "Start the hub with `agentd-hub serve --state DIR` (a hub already serving it picks the team up), then on the first admin's host run")
	fmt.Fprintln(out, "`agentd team join <link>` and sign the genesis roster from that admin's app.")
	return nil
}

func cmdServe(args []string, errw io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(errw)
	state := fs.String("state", "", "state directory (from agentd-hub init)")
	relay := fs.String("relay", "", "agentd-relay base URL of every team (default: the one recorded by each init)")
	tokenEnv := fs.String("join-token-env", "", "environment variable holding the relay join token (default: the one recorded by init; a team in DIR/teams uses its own recorded one first)")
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

	m, err := hub.OpenMulti(hub.MultiConfig{Root: *state, Team: hub.Config{RelayURL: *relay}, Log: log,
		JoinToken: func(dir string) string { return joinToken(log, *state, dir, *tokenEnv) }})
	if err != nil {
		return err
	}
	log.Info("agentd-hub serving", "teams", len(m.Servers()), "version", version.Version)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	log.Info("agentd-hub stopping")
	return m.Close()
}

// joinToken reads a team's relay join token from the environment. The flag wins
// for the first team; another team may live on another relay, so the variable
// recorded by its own init goes first there.
func joinToken(log *slog.Logger, root, dir, flagEnv string) string {
	envName := flagEnv
	if envName == "" || dir != root {
		if rec := recordedTokenEnv(dir); rec != "" {
			envName = rec
		}
	}
	if envName == "" {
		return ""
	}
	token := os.Getenv(envName)
	if token == "" {
		log.Warn("the join token variable is not set: the relay refuses the hub if it requires a token", "var", envName, "dir", dir)
	}
	return token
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

// teamDirs resolves --state and --team to state dirs: the named team, or all.
func teamDirs(state, name string) ([]string, error) {
	if name != "" {
		d, err := hub.FindTeam(state, name)
		if err != nil {
			return nil, err
		}
		if d == "" {
			return nil, fmt.Errorf("no team %q in %s", name, state)
		}
		return []string{d}, nil
	}
	dirs, err := hub.TeamDirs(state)
	if err != nil {
		return nil, err
	}
	if len(dirs) == 0 {
		return nil, fmt.Errorf("%s is not initialised (run agentd-hub init)", state)
	}
	return dirs, nil
}

func cmdStatus(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	state := fs.String("state", "", "state directory")
	teamName := fs.String("team", "", "only this team (default: every team)")
	asJSON := fs.Bool("json", false, "print JSON (one team; see ls --json for all)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *state == "" {
		return errors.New("status needs --state")
	}
	dirs, err := teamDirs(*state, *teamName)
	if err != nil {
		return err
	}
	if *asJSON {
		if len(dirs) > 1 {
			return errors.New("several teams: name one with --team, or use `agentd-hub ls --json`")
		}
		st, err := hub.Status(dirs[0])
		if err != nil {
			return err
		}
		return printJSON(out, st)
	}
	var errs []error
	for i, d := range dirs {
		if i > 0 {
			fmt.Fprintln(out)
		}
		st, err := hub.Status(d)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		printStatus(out, st)
	}
	return errors.Join(errs...)
}

func printJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printStatus(out io.Writer, st hub.StatusInfo) {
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
}

// lsEntry is one team of `agentd-hub ls --json`: its status plus its dir, or
// the error that kept it from being read.
type lsEntry struct {
	Dir string `json:"dir"`
	hub.StatusInfo
	Error string `json:"error,omitempty"`
}

// cmdLs lists the teams of a state dir.
func cmdLs(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ls", flag.ContinueOnError)
	state := fs.String("state", "", "state directory")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *state == "" {
		return errors.New("ls needs --state")
	}
	dirs, err := hub.TeamDirs(*state)
	if err != nil {
		return err
	}
	list := []lsEntry{}
	for _, d := range dirs {
		e := lsEntry{Dir: d}
		if e.StatusInfo, err = hub.Status(d); err != nil {
			e.Error = err.Error()
		}
		list = append(list, e)
	}
	if *asJSON {
		return printJSON(out, list)
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "TEAM\tROSTER\tMEMBERS\tPENDING\tROUTE\tRELAY\tDIR\tERROR")
	for _, e := range list {
		errText := e.Error
		if errText == "" {
			errText = "-"
		}
		fmt.Fprintf(w, "%s\tv%d\t%d\t%d\t%s\t%s\t%s\t%s\n", e.Team, e.RosterVersion, e.Members, e.PendingMembers+e.PendingDevices,
			e.Route, e.RelayURL, e.Dir, errText)
	}
	return w.Flush()
}

// cmdAudit: `agentd-hub audit verify --state DIR [--team NAME]` checks the
// audit hash chain of one team or of all.
func cmdAudit(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "verify" {
		return errors.New("usage: agentd-hub audit verify --state DIR [--team NAME]")
	}
	fs := flag.NewFlagSet("audit verify", flag.ContinueOnError)
	state := fs.String("state", "", "state directory")
	teamName := fs.String("team", "", "only this team (default: every team)")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *state == "" {
		return errors.New("audit verify needs --state")
	}
	dirs, err := teamDirs(*state, *teamName)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range dirs {
		prefix := ""
		if len(dirs) > 1 {
			name, _ := hub.TeamName(d)
			prefix = name + ": "
		}
		n, err := hub.VerifyAudit(filepath.Join(d, hub.AuditFileName))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s%w", prefix, err))
			continue
		}
		fmt.Fprintf(out, "%saudit chain ok: %d entries\n", prefix, n)
	}
	return errors.Join(errs...)
}
