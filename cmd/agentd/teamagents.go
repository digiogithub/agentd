package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
)

func teamAgentsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "agents [TEAM] [--json]",
		Short: "List the agents (joined sessions) of the team members you may see",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				res, err := c.TeamAgents(firstArg(args))
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				return printTeamAgents(cmd.OutOrStdout(), res)
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func printTeamAgents(out io.Writer, res proto.TeamAgentsResult) error {
	if len(res.Agents) == 0 {
		fmt.Fprintln(out, "No agent of the team is visible to you.")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "USER\tSESSION\tADDRESS\tCHANNELS\tGROUP\tSTATUS\tDIRECT")
	for _, a := range res.Agents {
		chans := make([]string, len(a.Channels))
		for i, c := range a.Channels {
			chans[i] = "#" + c
		}
		st := orDash(a.Status)
		if a.Attention {
			st += "!"
		}
		direct := "-"
		if a.Self {
			direct = "self"
		} else if a.CanDirect {
			direct = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", a.User, a.Session, a.Address, orDash(strings.Join(chans, ",")),
			orDash(a.Group), st, direct)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if res.Partial {
		fmt.Fprintln(out, "\nPartial list: the hub is old, only agents that publish on the board are shown.")
	}
	return nil
}
