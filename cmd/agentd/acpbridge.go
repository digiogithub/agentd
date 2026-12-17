package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/acpbridge"
	"github.com/digiogithub/agentd/internal/version"
)

// The ACP Claude bridge (prototype, AGED-US-0087) lives in its own file and
// does not touch newRootCmd: init() serves `agentd acp bridge ...` and
// `agentd acp bridge-mcp ...` before the main command tree runs, so any
// other `agentd acp` subcommand still reaches it. When the `acp` parent
// command exists in newRootCmd, add acpBridgeCmd() and acpBridgeMCPCmd() to
// it and drop this hook.
func init() {
	if len(os.Args) < 3 || os.Args[1] != "acp" {
		return
	}
	var cmd *cobra.Command
	switch os.Args[2] {
	case "bridge":
		cmd = acpBridgeCmd()
	case "bridge-mcp":
		cmd = acpBridgeMCPCmd()
	default:
		return
	}
	parent := &cobra.Command{Use: "agentd acp", SilenceUsage: true, SilenceErrors: true}
	parent.AddCommand(cmd)
	parent.SetArgs(os.Args[2:])
	if err := parent.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "agentd:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

func acpBridgeCmd() *cobra.Command {
	var claudeBin string
	var extra []string
	var noAuthCheck bool
	var logLevel string
	cmd := &cobra.Command{
		Use:   "bridge claude [-- CLAUDE_ARGS...]",
		Short: "Prototype ACP agent on stdio that drives your claude CLI (documented print mode only)",
		Long: "Runs an ACP agent (JSON-RPC on stdin/stdout) that starts `claude -p --input-format stream-json " +
			"--output-format stream-json` per session, answers permissions through an MCP permission prompt tool " +
			"and interrupts with SIGINT. Opt in from a profile: acp_cmd = [\"agentd\", \"acp\", \"bridge\", \"claude\"]. " +
			"Arguments after -- are passed to claude (e.g. --model, --permission-mode).",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if args[0] != "claude" {
				return fmt.Errorf("unsupported harness %q (only claude)", args[0])
			}
			if dash := cmd.ArgsLenAtDash(); dash >= 0 {
				extra = append(extra, args[dash:]...)
			} else if len(args) > 1 {
				return fmt.Errorf("unexpected arguments %v (claude arguments go after --)", args[1:])
			}
			var lv slog.Level
			if err := lv.UnmarshalText([]byte(logLevel)); err != nil {
				return fmt.Errorf("invalid --log-level %q", logLevel)
			}
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
			defer stop()
			// A terminal Ctrl-C does not stop the bridge (claude runs in its
			// own process group). Caught, not ignored: an ignored signal would
			// stay ignored in claude and break cancel.
			sigint := make(chan os.Signal, 1)
			signal.Notify(sigint, syscall.SIGINT)
			defer signal.Stop(sigint)
			return acpbridge.Run(ctx, os.Stdin, os.Stdout, acpbridge.Options{
				Claude:        []string{claudeBin},
				ExtraArgs:     extra,
				SkipAuthCheck: noAuthCheck,
				Version:       version.Version,
				Logger:        slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: lv})),
			})
		},
	}
	cmd.Flags().StringVar(&claudeBin, "claude-bin", "claude", "claude executable")
	cmd.Flags().BoolVar(&noAuthCheck, "no-auth-check", false, "skip `claude auth status` before a session starts")
	cmd.Flags().StringVar(&logLevel, "log-level", "warn", "stderr log level")
	return cmd
}

func acpBridgeMCPCmd() *cobra.Command {
	var sock, session string
	cmd := &cobra.Command{
		Use:    "bridge-mcp --sock PATH --session ID",
		Short:  "Permission prompt MCP server of the ACP Claude bridge (started by claude, not by hand)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if sock == "" || session == "" {
				return fmt.Errorf("--sock and --session are required")
			}
			return acpbridge.RunMCP(cmd.Context(), sock, session, version.Version)
		},
	}
	cmd.Flags().StringVar(&sock, "sock", "", "unix socket of the bridge")
	cmd.Flags().StringVar(&session, "session", "", "bridge session id")
	return cmd
}
