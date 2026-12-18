package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/acpinstall"
	"github.com/digiogithub/agentd/internal/config"
)

// acpCmd is `agentd acp`: managed ACP adapters (AGED-US-0086,
// internal/acpinstall) and the prototype Claude bridge (acpbridge.go).
func acpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "acp",
		Short: "ACP adapters (install, update, ls, rm, use) and the prototype Claude bridge",
		Long: "agentd starts claude and codex in ACP mode through their official adapter packages\n" +
			"(@agentclientprotocol/claude-agent-acp, @agentclientprotocol/codex-acp). `agentd acp install`\n" +
			"installs the version pinned by this agentd build, checked against its npm integrity, under\n" +
			"$XDG_DATA_HOME/agentd/acp (~/.local/share/agentd/acp); the daemon then prefers it to acp_cmd on\n" +
			"PATH and to npx. Needs node (>= 22) and npm.",
	}
	cmd.AddCommand(acpInstallCmd(false), acpInstallCmd(true), acpLsCmd(), acpRmCmd(), acpUseCmd(),
		acpBridgeCmd(), acpBridgeMCPCmd())
	return cmd
}

func acpDir() (string, error) { return config.ACPAdaptersDir() }

// acpLookPath finds node/npm like a run finds a harness: PATH, then the
// user bin directories (nvm, fnm, volta, Homebrew...).
func acpLookPath(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	if p, ok := config.FindBinary(name, os.Getenv("PATH"), home); ok {
		return p, nil
	}
	return "", exec.ErrNotFound
}

func acpManager(log io.Writer) (*acpinstall.Manager, error) {
	dir, err := acpDir()
	if err != nil {
		return nil, err
	}
	return &acpinstall.Manager{Dir: dir, Registry: os.Getenv("AGENTD_NPM_REGISTRY"), LookPath: acpLookPath, Log: log}, nil
}

func checkHarnesses(args []string) error {
	for _, h := range args {
		if _, err := acpinstall.Lookup(h); err != nil {
			return fmt.Errorf("%w (managed: %s)", err, strings.Join(acpinstall.Harnesses(), ", "))
		}
	}
	return nil
}

func acpInstallCmd(update bool) *cobra.Command {
	var version string
	var force bool
	use, short := "install [HARNESS...]", "Install the pinned ACP adapter of HARNESS (default: claude and codex)"
	if update {
		use, short = "update [HARNESS...]", "Install this build's pinned version of the installed adapters (or --version V) and make it current"
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkHarnesses(args); err != nil {
				return err
			}
			if version != "" && len(args) != 1 {
				return errors.New("--version needs exactly one HARNESS")
			}
			m, err := acpManager(cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			if len(args) == 0 {
				for _, h := range acpinstall.Harnesses() {
					if update {
						if _, err := acpinstall.Current(m.Dir, h); err != nil {
							continue
						}
					}
					args = append(args, h)
				}
				if len(args) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "no managed ACP adapter installed (agentd acp install)")
					return nil
				}
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			var failed []string
			for _, h := range args {
				if err := acpInstallOne(ctx, cmd.OutOrStdout(), m, h, acpinstall.Options{Version: version, Force: force}); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "agentd: acp %s: %v\n", h, err)
					failed = append(failed, h)
				}
			}
			if len(failed) > 0 {
				return fmt.Errorf("acp: %s failed", strings.Join(failed, ", "))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "install this version instead of the pinned one (still integrity checked)")
	cmd.Flags().BoolVar(&force, "force", false, "reinstall a version that is already installed")
	return cmd
}

func acpInstallOne(ctx context.Context, out io.Writer, m *acpinstall.Manager, h string, opt acpinstall.Options) error {
	r, err := m.Install(ctx, h, opt)
	if err != nil {
		return err
	}
	switch {
	case r.Already && r.Previous == r.Version:
		fmt.Fprintf(out, "%s: %s %s already installed and current\n", h, r.Package, r.Version)
	case r.Already:
		fmt.Fprintf(out, "%s: %s %s already installed; now current (was %s)\n", h, r.Package, r.Version, orNone(r.Previous))
	case r.Previous != "" && r.Previous != r.Version:
		fmt.Fprintf(out, "%s: installed %s %s; now current (previous %s kept: agentd acp use %s %s)\n", h, r.Package, r.Version, r.Previous, h, r.Previous)
	default:
		fmt.Fprintf(out, "%s: installed %s %s\n", h, r.Package, r.Version)
	}
	if !r.Pinned {
		ad, _ := acpinstall.Lookup(h)
		fmt.Fprintf(out, "%s: note: this agentd build pins %s\n", h, ad.Version)
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}

// acpLsEntry is one harness of `agentd acp ls --json`.
type acpLsEntry struct {
	Harness   string                 `json:"harness"`
	Package   string                 `json:"package"`
	Pinned    string                 `json:"pinned"`
	Current   string                 `json:"current,omitempty"`
	Installed []acpinstall.Installed `json:"installed"`
}

type acpLsResult struct {
	Dir      string       `json:"dir"`
	Node     string       `json:"node,omitempty"`
	NPM      string       `json:"npm,omitempty"`
	Adapters []acpLsEntry `json:"adapters"`
}

func acpLsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls [HARNESS...]",
		Short: "List managed ACP adapters: installed versions, current, pinned; node/npm found",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkHarnesses(args); err != nil {
				return err
			}
			if len(args) == 0 {
				args = acpinstall.Harnesses()
			}
			m, err := acpManager(nil)
			if err != nil {
				return err
			}
			res := acpLsResult{Dir: m.Dir, Adapters: []acpLsEntry{}}
			res.Node, res.NPM = m.Tools()
			for _, h := range args {
				ad, _ := acpinstall.Lookup(h)
				list, err := acpinstall.List(m.Dir, h)
				if err != nil {
					return err
				}
				e := acpLsEntry{Harness: h, Package: ad.Package, Pinned: ad.Version, Installed: list}
				if e.Installed == nil {
					e.Installed = []acpinstall.Installed{}
				}
				if cur, err := acpinstall.Current(m.Dir, h); err == nil {
					e.Current = cur.Version
				}
				res.Adapters = append(res.Adapters, e)
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), res)
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "dir:  %s\nnode: %s\nnpm:  %s\n\n", res.Dir, notFound(res.Node), notFound(res.NPM))
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "HARNESS\tPACKAGE\tPINNED\tCURRENT\tINSTALLED")
			for _, e := range res.Adapters {
				var vs []string
				for _, in := range e.Installed {
					vs = append(vs, in.Version)
				}
				inst := strings.Join(vs, ", ")
				if inst == "" {
					inst = "-"
				}
				cur := e.Current
				if cur == "" {
					cur = "-"
				} else if cur != e.Pinned {
					cur += " (update: agentd acp update " + e.Harness + ")"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", e.Harness, e.Package, e.Pinned, cur, inst)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return cmd
}

func notFound(p string) string {
	if p == "" {
		return "not found (needed to install adapters)"
	}
	return p
}

func acpRmCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "rm HARNESS [VERSION]",
		Short: "Remove one installed adapter version, or every version of HARNESS (the current one needs --force)",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkHarnesses(args[:1]); err != nil {
				return err
			}
			dir, err := acpDir()
			if err != nil {
				return err
			}
			v := ""
			if len(args) == 2 {
				v = args[1]
			}
			removed, err := acpinstall.Remove(dir, args[0], v, force)
			for _, r := range removed {
				fmt.Fprintf(cmd.OutOrStdout(), "%s: removed %s\n", args[0], r)
			}
			if err == nil && len(removed) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "%s: nothing installed\n", args[0])
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "also remove the current version (running ACP sessions may use it)")
	return cmd
}

func acpUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "use HARNESS VERSION",
		Short: "Make an installed adapter version current (rollback)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkHarnesses(args[:1]); err != nil {
				return err
			}
			dir, err := acpDir()
			if err != nil {
				return err
			}
			in, err := acpinstall.Use(dir, args[0], args[1])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: %s %s is current\n", args[0], in.Package, in.Version)
			return nil
		},
	}
}
