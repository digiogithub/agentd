package main

import (
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
)

func teamBoardCmd() *cobra.Command {
	var asJSON, all bool
	var group string
	cmd := &cobra.Command{
		Use:   "board [TEAM] [--group G | --all]",
		Short: "Show what the team's agents are doing (sessions, tasks, open asks, leases)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ba, err := boardArgs(firstArg(args), group, all)
			if err != nil {
				return err
			}
			return withClient(func(c *client.Client) error {
				res, err := c.TeamBoard(ba)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				return printTeamBoard(cmd.OutOrStdout(), res)
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().StringVar(&group, "group", "", "only this group (one you belong to)")
	cmd.Flags().BoolVar(&all, "all", false, "the whole team, not only your groups (team admins; others get the daemon's refusal)")
	return cmd
}

// boardArgs builds the team_board request of the --group / --all flags.
func boardArgs(teamName, group string, all bool) (proto.TeamBoardArgs, error) {
	if all && group != "" {
		return proto.TeamBoardArgs{}, fmt.Errorf("--group and --all are exclusive")
	}
	a := proto.TeamBoardArgs{Team: teamName, Group: group}
	if all {
		a.Scope = proto.TeamBoardScopeTeam
	}
	return a, nil
}

// boardCurrent is the title of the first in_progress task, else the first
// blocked one, else "-".
func boardCurrent(ts []proto.Task) string {
	for _, want := range []string{proto.TaskInProgress, proto.TaskBlocked} {
		for _, t := range ts {
			if t.Status == want {
				return t.Title
			}
		}
	}
	return "-"
}

func printTeamBoard(out io.Writer, res proto.TeamBoardResult) error {
	if len(res.Members) == 0 {
		fmt.Fprintln(out, "No agent of the team publishes on the board.")
	}
	for _, m := range res.Members {
		name := m.User
		if m.Display != "" {
			name = m.Display + " (" + m.User + ")"
		}
		fmt.Fprintf(out, "%s\n", name)
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "  SESSION\tSTATUS\tCURRENT TASK\tPEND\tWORK\tBLOCK\tDONE")
		for _, s := range m.Sessions {
			st := orDash(s.Status)
			if s.Attention {
				st += "!"
			}
			fmt.Fprintf(w, "  %s\t%s\t%s\t%d\t%d\t%d\t%d\n", s.Name, st, boardCurrent(s.Tasks),
				s.Counts.Pending, s.Counts.InProgress, s.Counts.Blocked, s.Counts.Done)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	if len(res.Asks) > 0 {
		fmt.Fprintln(out, "\nOpen asks")
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "  ASK\tFROM\tTO\tSTATE\tAGE")
		for _, a := range res.Asks {
			fmt.Fprintf(w, "  %s\t%s\t%s\t%s\t%ds\n", a.Ask, a.From, a.To, a.State, a.Age)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	}
	if len(res.Leases) > 0 {
		fmt.Fprintln(out, "\nLeases")
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "  RESOURCE\tHOLDER\tQUEUE\tEXPIRES")
		for _, l := range res.Leases {
			holder := "-"
			if l.Holder != nil {
				holder = l.Holder.User + "/" + l.Holder.Session
			}
			fmt.Fprintf(w, "  %s\t%s\t%d\t%s\n", l.Resource, holder, len(l.Queue), orDash(l.Expires))
		}
		return w.Flush()
	}
	return nil
}
