package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
)

func teamMessagesCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "messages [--json]",
		Short: "List the team messages written to you (team:<t>/@you) waiting to be assigned",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				b, err := c.Board("")
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), b.TeamMessages)
				}
				out := cmd.OutOrStdout()
				if len(b.TeamMessages) == 0 {
					fmt.Fprintln(out, "No team message waits for you.")
					return nil
				}
				for _, m := range b.TeamMessages {
					fmt.Fprintf(out, "#%d  %s  team %s  %s\n", m.ID, m.From, m.Team, m.CreatedAt.Local().Format("2006-01-02 15:04"))
					if m.Subject != "" {
						fmt.Fprintf(out, "    %s\n", m.Subject)
					}
					fmt.Fprintf(out, "    %s\n", strings.ReplaceAll(strings.TrimSpace(m.Body), "\n", "\n    "))
				}
				fmt.Fprintln(out, "\nAssign one with: agentd team assign ID SESSION [--channel C]...")
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func teamAssignCmd() *cobra.Command {
	var channels []string
	cmd := &cobra.Command{
		Use:   "assign ID SESSION [--channel C]...",
		Short: "Assign a team message written to you to one of your agents (joins it to the team if needed)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(strings.TrimPrefix(args[0], "#"), 10, 64)
			if err != nil {
				return fmt.Errorf("bad message id %q", args[0])
			}
			for i, c := range channels {
				channels[i] = strings.TrimPrefix(c, "#")
			}
			return withClient(func(c *client.Client) error {
				r, err := c.TeamMessageAssign(id, args[1], channels)
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "message #%d assigned to %s", r.ID, r.Session)
				if r.Joined {
					fmt.Fprintf(out, " (joined: #%s)", strings.Join(r.Channels, ", #"))
				}
				fmt.Fprintln(out)
				if r.Warning != "" {
					fmt.Fprintln(out, "warning:", r.Warning)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringSliceVar(&channels, "channel", nil, "channel to join when the session is not in the team (repeatable; default: the project's remembered channels)")
	return cmd
}

func teamDismissCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "dismiss ID",
		Short: "Mark a team message written to you as read without assigning it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(strings.TrimPrefix(args[0], "#"), 10, 64)
			if err != nil {
				return fmt.Errorf("bad message id %q", args[0])
			}
			return withClient(func(c *client.Client) error {
				if _, err := c.TeamMessageDismiss(id); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "message #%d dismissed\n", id)
				return nil
			})
		},
	}
}
