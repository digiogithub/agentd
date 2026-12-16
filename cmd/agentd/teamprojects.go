package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
)

// absDir makes a CLI directory argument absolute.
func absDir(d string) (string, error) {
	if d == "" {
		return "", fmt.Errorf("name a project directory")
	}
	return filepath.Abs(d)
}

// teamProjectsCmd: project team memory (AGED-US-0079).
func teamProjectsCmd() *cobra.Command {
	var asJSON bool
	var teamName string
	cmd := &cobra.Command{
		Use:   "projects [--team T] [--json]",
		Short: "List the project directories whose agents joined a team (rejoin memory)",
		Long: `When an agent joined to a team ran in a project directory, agentd remembers it.
A new agent started there (agentd run, not restore) then asks you whether to join
the same team and group (answers: Sí, Sí y recordar, No). With "remember" on, it
joins by itself. Use 'projects remember DIR on|off' to change that and
'projects forget DIR' to drop the memory.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				res, err := c.TeamProjects(teamName)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				if len(res.Projects) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "No remembered projects.")
					return nil
				}
				w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "DIR\tTEAM\tGROUP\tCHANNELS\tREMEMBER\tLAST SESSION")
				for _, p := range res.Projects {
					rem := "ask"
					if p.Remember {
						rem = "auto"
					}
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", p.Dir, p.Team, orDash(p.Group),
						orDash(strings.Join(p.Channels, ",")), rem, p.LastSession)
				}
				return w.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().StringVar(&teamName, "team", "", "only this team")
	forget := &cobra.Command{
		Use:   "forget DIR",
		Short: "Drop the team memory of a project directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := absDir(args[0])
			if err != nil {
				return err
			}
			return withClient(func(c *client.Client) error {
				res, err := c.TeamProjectForget(dir)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Forgot %s.\n", res.Dir)
				return nil
			})
		},
	}
	remember := &cobra.Command{
		Use:   "remember DIR on|off",
		Short: "Join new agents of a project automatically (on) or ask each time (off)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var on bool
			switch strings.ToLower(args[1]) {
			case "on", "yes", "true":
				on = true
			case "off", "no", "false":
			default:
				return fmt.Errorf("want on or off, got %q", args[1])
			}
			dir, err := absDir(args[0])
			if err != nil {
				return err
			}
			return withClient(func(c *client.Client) error {
				p, err := c.TeamProjectSet(dir, on)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s: remember %v (team %s).\n", p.Dir, p.Remember, p.Team)
				return nil
			})
		},
	}
	cmd.AddCommand(forget, remember)
	return cmd
}
