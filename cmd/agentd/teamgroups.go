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

// groupSuffix renders ", group G" for a join summary ("" when none).
func groupSuffix(g string) string {
	if g == "" {
		return ""
	}
	return ", group " + g
}

func teamGroupsCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "groups [TEAM]",
		Short: "List the groups of a team, their members and pending join requests",
		Long: `Lists the effective groups of the team (declared in the roster or created by
members), marking the ones you belong to (*) or asked to join (?).

Creating, joining, leaving and approving are signed statements: only the apps
(agentd-desktop, agentd-app: Ajustes > Equipos > Grupos) sign them, never this
CLI. Once you are a member, put a session in a group with
'agentd team add SESSION --group G --channel C'.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				res, err := c.TeamGroups(firstArg(args))
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				return printTeamGroups(cmd.OutOrStdout(), res)
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func printTeamGroups(out io.Writer, res proto.TeamGroupsResult) error {
	mine, asked := map[string]bool{}, map[string]bool{}
	for _, g := range res.Self.Groups {
		mine[g] = true
	}
	for _, g := range res.Self.Pending {
		asked[g] = true
	}
	if len(res.Groups) == 0 {
		fmt.Fprintf(out, "Team %s has no groups.\n", res.Team)
	} else {
		fmt.Fprintf(out, "Team %s, roster v%d (you: %s)\n", res.Team, res.RosterVersion, orDash(res.Self.User))
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "  GROUP\tDISPLAY\tJOIN\tOWNERS\tMEMBERS\tPINNED\tPENDING")
		for _, g := range res.Groups {
			mark := " "
			switch {
			case mine[g.Name]:
				mark = "*"
			case asked[g.Name]:
				mark = "?"
			}
			var pend []string
			for _, p := range g.Pending {
				pend = append(pend, p.User)
			}
			fmt.Fprintf(w, "%s %s\t%s\t%s\t%s\t%s\t%s\t%s\n", mark, g.Name, orDash(g.Display), g.Join,
				orDash(strings.Join(g.Owners, ",")), orDash(strings.Join(g.Members, ",")),
				orDash(strings.Join(g.Pinned, ",")), orDash(strings.Join(pend, ",")))
		}
		if err := w.Flush(); err != nil {
			return err
		}
		fmt.Fprintln(out, "* member   ? join requested")
	}
	fmt.Fprintln(out, "Create, join, leave and approve in an app (Ajustes > Equipos > Grupos): the CLI never signs.")
	return nil
}
