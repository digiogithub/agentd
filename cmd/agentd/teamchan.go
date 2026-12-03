package main

import (
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
)

// splitList splits repeatable, comma-separated flag values.
func splitList(vals []string) []string {
	var out []string
	for _, v := range vals {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// teamJoinFlags registers --team --channel --cap --delivery --outbound.
func teamJoinFlags(cmd *cobra.Command, spec *proto.TeamJoinSpec, channels, caps *[]string, withTeam bool) {
	f := cmd.Flags()
	if withTeam {
		f.StringVar(&spec.Team, "team", "", "team name (default: the only linked team)")
	}
	f.StringArrayVar(channels, "channel", nil, "channel to join (repeatable or comma-separated)")
	f.StringArrayVar(caps, "cap", nil, "caps: post, direct, ask, resources, board (default post,board)")
	f.StringVar(&spec.Delivery, "delivery", "", "mentions (default), digest or all")
	f.StringVar(&spec.Outbound, "outbound", "", "auto (default) or review (the owner approves every outgoing message)")
	f.StringVar(&spec.Group, "group", "", "team group the session joins (you must be a member; see 'agentd team groups')")
}

func printJoin(cmd *cobra.Command, r proto.TeamJoinResult) {
	if len(r.Channels) == 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "%s left team %s.\n", r.Name, r.Team)
		return
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s in team %s: channels #%s, caps %s, delivery %s, outbound %s%s.\n", r.Name, r.Team,
		strings.Join(r.Channels, ", #"), strings.Join(r.Caps, ","), r.Delivery, r.Outbound, groupSuffix(r.Group))
}

func teamAddCmd() *cobra.Command {
	var spec proto.TeamJoinSpec
	var channels, caps []string
	cmd := &cobra.Command{
		Use:   "add SESSION --channel C [--group G] [--cap post,direct] [--delivery mentions|digest|all] [--outbound review]",
		Short: "Join a session to team channels (it gets a briefing notice)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			spec.Channels, spec.Caps = splitList(channels), splitList(caps)
			return withClient(func(c *client.Client) error {
				r, err := c.TeamJoin(proto.TeamJoinArgs{Name: args[0], TeamJoinSpec: spec})
				if err != nil {
					return err
				}
				printJoin(cmd, r)
				return nil
			})
		},
	}
	teamJoinFlags(cmd, &spec, &channels, &caps, true)
	return cmd
}

func teamRmCmd() *cobra.Command {
	var a proto.TeamLeaveArgs
	var channels []string
	cmd := &cobra.Command{
		Use:   "rm SESSION [--channel C]",
		Short: "Remove a session from some (default: all) team channels",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a.Name, a.Channels = args[0], splitList(channels)
			return withClient(func(c *client.Client) error {
				r, err := c.TeamLeave(a)
				if err != nil {
					return err
				}
				printJoin(cmd, r)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&a.Team, "team", "", "team name")
	cmd.Flags().StringArrayVar(&channels, "channel", nil, "channel to leave (repeatable; default all)")
	return cmd
}

// teamLeaveCmd removes a session from its current group only: the group's
// channels go, team-wide channels stay (the daemon decides; design §18.7).
func teamLeaveCmd() *cobra.Command {
	var a proto.TeamLeaveArgs
	var group bool
	cmd := &cobra.Command{
		Use:   "leave SESSION --group",
		Short: "Take a session out of its current team group (team-wide channels stay)",
		Long: `Removes SESSION from the group it joined: the group's channels go, team-wide
channels stay. Use 'agentd team rm SESSION' to leave the team entirely.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !group {
				return fmt.Errorf("--group is required (agentd team rm SESSION removes the session from channels or the team)")
			}
			a.Name = args[0]
			return withClient(func(c *client.Client) error {
				cur, err := sessionGroup(c, a.Name)
				if err != nil {
					return err
				}
				a.Group = cur
				r, err := c.TeamLeave(a)
				if err != nil {
					return err
				}
				printJoin(cmd, r)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&a.Team, "team", "", "team name")
	cmd.Flags().BoolVar(&group, "group", false, "leave the session's current group only")
	return cmd
}

// sessionGroup returns the group of session name, or an error when it has none.
func sessionGroup(c *client.Client, name string) (string, error) {
	list, err := c.Ls()
	if err != nil {
		return "", err
	}
	for _, s := range list {
		if s.Name == name {
			if s.Team == nil || s.Team.Group == "" {
				return "", fmt.Errorf("session %s is not in a team group", name)
			}
			return s.Team.Group, nil
		}
	}
	return "", fmt.Errorf("no session %q", name)
}

func teamOutboxCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "outbox [TEAM]",
		Short: "List outgoing team messages waiting for your review (approve or drop them)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				res, err := c.TeamOutbox(firstArg(args))
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				if len(res.Items) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "No team messages waiting for review.")
					return nil
				}
				w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "ID\tFROM\tTO\tAGE\tTEXT")
				for _, it := range res.Items {
					text := it.Subject
					if text == "" {
						text = strings.Join(strings.Fields(it.Body), " ")
					}
					if r := []rune(text); len(r) > 60 {
						text = string(r[:60]) + "…"
					}
					fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", it.ID, it.Name, it.To, ago(it.CreatedAt), text)
				}
				return w.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func teamReviewCmd(action string) *cobra.Command {
	short := "Approve a held team message (it is sent)"
	if action == proto.TeamReviewDrop {
		short = "Drop a held team message (never sent)"
	}
	return &cobra.Command{
		Use:   action + " ID",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid id %q", args[0])
			}
			return withClient(func(c *client.Client) error {
				r, err := c.TeamOutboxReview(id, action)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "#%d: %s\n", r.ID, r.TeamState)
				return nil
			})
		},
	}
}
