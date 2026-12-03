package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/proto"
)

// restoreCmd is `agentd restore`: relaunch the sessions the last daemon stop
// (systemctl restart/stop, agentd shutdown) ended (op restore).
func restoreCmd() *cobra.Command {
	var dry, asJSON bool
	cmd := &cobra.Command{
		Use:   "restore [NAME...]",
		Short: "Relaunch the sessions the last daemon stop ended",
		Long: `A normal daemon stop (systemctl --user restart/stop, agentd shutdown, SIGTERM)
ends every session; the daemon saves them first in $STATE/last-sessions.json.
This command starts them again with the same command and directory; Claude Code
and Codex sessions resume their conversation. Names already running are
skipped. Started sessions leave the list; failures stay for another try.

'systemctl --user reload agentd' (agentd daemon upgrade) keeps sessions and
needs no restore.`,
		RunE: func(cmd *cobra.Command, names []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			defer c.Close()
			res, err := c.Restore(proto.RestoreArgs{Names: names, DryRun: dry, EnvBase: os.Environ()})
			if err != nil {
				if isUnknownOp(err) {
					return fmt.Errorf("the running daemon is too old for restore: it needs one restart")
				}
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(res)
			}
			printRestore(cmd.OutOrStdout(), res, dry)
			for _, e := range res.Sessions {
				if e.Error != "" && e.Code != proto.CodeExists {
					return exitCodeError{code: 1}
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dry, "dry-run", false, "show what would start, start nothing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the result as JSON")
	return cmd
}

func printRestore(out io.Writer, res proto.RestoreResult, dry bool) {
	if len(res.Sessions) == 0 {
		fmt.Fprintln(out, "no sessions to restore")
		return
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tRESULT\tRESUMED\tCWD\tCOMMAND")
	for _, e := range res.Sessions {
		result := "started"
		switch {
		case e.Error != "":
			result = "error: " + e.Error
		case dry:
			result = "would start"
		case e.Warning != "":
			result = "started (" + e.Warning + ")"
		}
		resumed := "no"
		if e.Resumed {
			resumed = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", e.Name, result, resumed, e.Cwd, strings.Join(e.Cmd, " "))
	}
	_ = w.Flush()
}
