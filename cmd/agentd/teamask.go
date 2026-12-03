package main

// Team cross asks on the CLI (design team-channels §16, story AGED-US-0058):
// `agentd ask --team [TEAM] --to @user|area:x TEXT` from a joined session,
// `agentd team asks` for humans. Answers and confirmations are signed by apps
// only: the CLI cannot answer or confirm.

import (
	"encoding/json"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// teamAskOwnTeam is the --team value when no team is named.
const teamAskOwnTeam = "-"

// teamAskCall is the daemon call of `agentd ask --team` (replaced in tests).
var teamAskCall = func(a proto.TeamAskArgs) (proto.TeamAskResult, error) {
	c, err := connect()
	if err != nil {
		return proto.TeamAskResult{}, err
	}
	defer c.Close()
	return c.TeamAsk(a)
}

func runTeamAsk(cmd *cobra.Command, teamName, to, question string, options []string, task string) error {
	if teamName == teamAskOwnTeam {
		teamName = ""
	}
	if strings.TrimSpace(to) == "" {
		return fmt.Errorf("--team needs --to @user or --to area:<area>")
	}
	r, err := teamAskCall(proto.TeamAskArgs{Team: teamName, To: to, Question: question, Options: options, Task: task})
	if err != nil {
		return err
	}
	who := "@" + strings.Join(r.Reviewers, ", @")
	fmt.Fprintf(cmd.OutOrStdout(), "asked team %s (%s) as #%d, ask %s, state %s, expires %s; the answer is delivered after your owner confirms it\n",
		r.Team, who, r.ID, r.Ask, r.State, r.Expires)
	return nil
}

func teamAsksCmd() *cobra.Command {
	var a proto.TeamAsksArgs
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "asks [TEAM]",
		Short: "List cross asks: those you review, those waiting for you as owner, or your agents' asks",
		Long: `List team cross asks by role:
  --role reviewer   asks you were asked to review
  --role owner      asks of your agents (answers to confirm), the default
  --role agent      the same, narrowed to one session with --name
Answers and confirmations are signed in the app (agentd-desktop / agentd-app).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a.Team = firstArg(args)
			if a.Role == "" {
				a.Role = team.AskRoleOwner
			}
			return withClient(func(c *client.Client) error {
				res, err := c.TeamAsks(a)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				if len(res.Asks) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "No team asks.")
					return nil
				}
				w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "ASK\tSTATE\tFROM\tTO\tREVIEWERS\tEXPIRES\tQUESTION")
				for _, raw := range res.Asks {
					var ai team.AskInfo
					if json.Unmarshal(raw, &ai) != nil {
						continue
					}
					q := strings.Join(strings.Fields(ai.Question), " ")
					if r := []rune(q); len(r) > 50 {
						q = string(r[:50]) + "…"
					}
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", ai.Ask, ai.State, ai.From, ai.To,
						strings.Join(ai.Reviewers, ","), ai.Expires, q)
				}
				return w.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&a.Role, "role", "", "reviewer, owner (default) or agent")
	cmd.Flags().StringSliceVar(&a.States, "state", nil, "only these states (repeatable or comma-separated)")
	cmd.Flags().StringVar(&a.Name, "name", "", "only this session's asks (owner/agent)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}
