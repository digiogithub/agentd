package main

import (
	"bytes"
	"path/filepath"

	"fmt"
	"github.com/digiogithub/agentd/internal/auditlog"
	"github.com/digiogithub/agentd/internal/config"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/skip2/go-qrcode"
	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

func teamCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "team",
		Short: "Link this host to a team hub (agentd-hub) and manage the link",
		Long: `A team links the agentd hosts of several people through an agentd-hub reached
over an agentd-relay. This daemon keeps one outbound tunnel per team it joined:
it may be in several teams, on one hub or on different hubs and relays (the team
names must differ); then most commands need the TEAM. A session is in one team.

  agentd team join LINK        redeem an invite (agentd://team?...); the member
                               stays pending until an admin's app signs a roster
                               that lists it
  agentd team status           link state, user, role and roster version
  agentd team members [TEAM]   the accepted roster
  agentd team invite           a member invite link + QR (admins)
  agentd team pending [TEAM]   members and devices waiting for a roster (admins)
  agentd team pause|resume     drop or restore the link (kept across restarts)
  agentd team unlink TEAM      leave a team for good on this host (a new invite is
                               needed to come back)
  agentd team add SESSION --channel C [--group G] [--cap post,direct] [--delivery D] [--outbound review]
                               join an agent session to channels
  agentd team rm SESSION [--channel C]
  agentd team leave SESSION --group
                               take a session out of its group (the group's channels go)
  agentd team groups [TEAM]    groups of the team, who is in them, requests waiting
  agentd team outbox           outgoing messages held for review
  agentd team approve|drop ID  release or drop a held message
  agentd team board [TEAM] [--group G | --all]
                               what every agent of the team is doing
  agentd team agents [TEAM] [--json]
                               agents (joined sessions) of the team members you may
                               see, with their address for a direct message
  agentd team projects [--json]
                               project directories remembered for rejoin (forget DIR,
                               remember DIR on|off)
  agentd team asks [TEAM]      cross asks you review, confirm or your agents opened

Joined agents message the team with agentd send team:<team>/#<channel> TEXT
(or the MCP tool agentd_team_send); messages from the team are untrusted.

Rosters and approvals are signed only by apps (agentd-desktop / agentd-app),
never by this CLI or the daemon. That includes group membership (create, join,
leave, approve): use the desktop or mobile app (Ajustes > Equipos > Grupos).`,
	}
	cmd.AddCommand(teamJoinCmd(), teamStatusCmd(), teamMembersCmd(), teamInviteCmd(), teamPendingCmd(),
		teamPauseCmd(true), teamPauseCmd(false), teamUnlinkCmd(), teamAddCmd(), teamRmCmd(), teamLeaveCmd(), teamGroupsCmd(), teamOutboxCmd(),
		teamReviewCmd(proto.TeamReviewApprove), teamReviewCmd(proto.TeamReviewDrop), teamBoardCmd(), teamProjectsCmd(), teamAgentsCmd(), teamMessagesCmd(), teamAssignCmd(), teamDismissCmd(), teamAsksCmd(), teamAuditCmd())
	return cmd
}

func teamJoinCmd() *cobra.Command {
	var a proto.TeamJoinLinkArgs
	cmd := &cobra.Command{
		Use:   "join LINK",
		Short: "Redeem a team invite link (the member stays pending until an admin approves it)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a.Link = args[0]
			return withClient(func(c *client.Client) error {
				res, err := c.TeamJoinLink(a)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Joined team %s as %s: %s.\n"+
					"An admin must approve this member in an app; register your app's device key from the app.\n",
					res.Team, res.User, res.State)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&a.User, "user", "", "team user name [a-z0-9._-]{1,32} (default: your login name)")
	cmd.Flags().StringVar(&a.Display, "display", "", "display name shown to the team")
	return cmd
}

func withClient(f func(c *client.Client) error) error {
	c, err := connect()
	if err != nil {
		return err
	}
	defer c.Close()
	return f(c)
}

func teamStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status [TEAM]",
		Short: "Show the hub link of every linked team",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				res, err := c.TeamStatus(firstArg(args))
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				return printTeamStatus(cmd.OutOrStdout(), res.Teams)
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func printTeamStatus(out io.Writer, teams []proto.TeamStatus) error {
	if len(teams) == 0 {
		fmt.Fprintln(out, "Not linked to any team (agentd team join LINK).")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "TEAM\tUSER\tROLE\tSTATE\tROSTER\tMEMBERS\tSINCE\tRELAY\tERROR")
	for _, t := range teams {
		since := "-"
		if ts, err := time.Parse(time.RFC3339, t.Since); err == nil {
			since = ago(ts)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\tv%d\t%d\t%s\t%s\t%s\n", t.Team, t.User, orDash(t.Role), t.State, t.RosterVersion,
			t.Members, since, orDash(relayHost(t.RelayURL)), orDash(t.LastError))
	}
	return w.Flush()
}

// relayHost is the host[:port] of a relay URL, which tells apart teams on
// different hubs at a glance.
func relayHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}

func firstArg(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

func teamMembersCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "members [TEAM]",
		Short: "Show the accepted roster (members, roles, hosts, devices)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				res, err := c.TeamMembers(firstArg(args))
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				raw, err := team.DecodeB64(res.Body)
				if err != nil {
					return fmt.Errorf("roster body: %w", err)
				}
				body, err := team.ParseRosterBody(raw)
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "Team %s (%s), roster v%d issued %s\n", res.Team, orDash(body.Name), res.Version, res.Statement.IssuedAt)
				w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "USER\tDISPLAY\tROLE\tHOSTS\tDEVICES\tAREAS")
				for _, m := range body.Members {
					fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%d\t%s\n", m.User, orDash(m.Display), m.Role, len(m.Hosts), len(m.Devices),
						orDash(strings.Join(m.Areas, ",")))
				}
				return w.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON (statement + base64url body)")
	return cmd
}

func teamInviteCmd() *cobra.Command {
	var a proto.TeamInviteArgs
	var ttl time.Duration
	cmd := &cobra.Command{
		Use:   "invite",
		Short: "Print a one-time member invite (QR + link); admins only",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if ttl > 0 {
				a.TTL = ttl.String()
			}
			return withClient(func(c *client.Client) error {
				res, err := c.TeamInvite(a)
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				if q, qerr := qrcode.New(res.Link, qrcode.Low); qerr == nil {
					fmt.Fprintln(out, q.ToSmallString(false))
				} else {
					fmt.Fprintf(cmd.ErrOrStderr(), "(QR not rendered: %v)\n", qerr)
				}
				fmt.Fprintf(out, "Link:    %s\n", res.Link)
				exp := res.Expires
				if ts, err := time.Parse(time.RFC3339, res.Expires); err == nil {
					exp = ts.Local().Format("15:04:05")
				}
				role := a.Role
				if role == "" {
					role = team.RoleMember
				}
				fmt.Fprintf(out, "Role:    %s; valid until %s. The new member runs: agentd team join '<link>'\n", role, exp)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&a.Team, "team", "", "team (default: the only linked team)")
	cmd.Flags().StringVar(&a.Role, "role", "member", "member, observer, guest or admin")
	cmd.Flags().DurationVar(&ttl, "ttl", 10*time.Minute, "how long the invite stays valid")
	return cmd
}

func teamPendingCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "pending [TEAM]",
		Short: "List members and devices waiting for an admin-signed roster (admins)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				res, err := c.TeamPending(firstArg(args))
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				out := cmd.OutOrStdout()
				if len(res.Members) == 0 && len(res.Devices) == 0 {
					fmt.Fprintln(out, "Nothing pending.")
					return nil
				}
				w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "KIND\tUSER\tNAME\tKEY\tREQUESTED")
				for _, m := range res.Members {
					fmt.Fprintf(w, "member\t%s\t%s\t%s\t%s\n", m.User, orDash(m.HostLabel), m.HostKey, orDash(m.RequestedAt))
				}
				for _, d := range res.Devices {
					fmt.Fprintf(w, "device\t%s\t%s\t%s\t%s\n", d.User, orDash(d.Name), d.KID, orDash(d.RequestedAt))
				}
				if err := w.Flush(); err != nil {
					return err
				}
				fmt.Fprintln(out, "Approve them in an admin's app (it signs the next roster).")
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func teamPauseCmd(pause bool) *cobra.Command {
	use, short := "resume [TEAM]", "Restore a paused team's hub link"
	if pause {
		use, short = "pause [TEAM]", "Drop a team's hub link (kept paused across restarts)"
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				var st proto.TeamStatus
				var err error
				if pause {
					st, err = c.TeamPause(firstArg(args))
				} else {
					st, err = c.TeamResume(firstArg(args))
				}
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Team %s: %s.\n", st.Team, st.State)
				return nil
			})
		},
	}
}

func teamUnlinkCmd() *cobra.Command {
	a := proto.TeamUnlinkArgs{}
	cmd := &cobra.Command{
		Use:   "unlink TEAM",
		Short: "Leave a team on this host: link, joins and unsent messages are removed",
		Long: `Removes this daemon's link to TEAM. Its sessions leave the channels, unsent
messages are dropped and open questions to the team are cancelled; received
messages stay in the mailbox. Coming back needs a new invite. The signed roster
keeps listing the member until an admin removes it in an app.

Refused when this host is the only one of an admin (nobody could invite or
approve any more) unless --force is given. To stop the link for a while use
agentd team pause.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a.Team = args[0]
			return withClient(func(c *client.Client) error {
				res, err := c.TeamUnlink(a)
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "Unlinked from team %s: %d session(s) left, %d unsent message(s) dropped, %d open question(s) cancelled.\n",
					res.Team, len(res.Sessions), res.DroppedMessages, res.CancelledAsks)
				if res.InRoster {
					fmt.Fprintln(out, "The team's roster still lists this host: ask an admin to remove it in an app.")
				}
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&a.Force, "force", false, "unlink even when this is the only admin host of the team")
	return cmd
}

// teamAuditCmd verifies the hash chain of the daemon's team audit log
// ($STATE/team/audit.log and its rotation); a local file check, no daemon.
func teamAuditCmd() *cobra.Command {
	verify := &cobra.Command{
		Use:   "verify [TEAM]",
		Short: "Verify the hash chain of the team audit log",
		Long: `Walks team/audit.log (and audit.log.1) checking that every entry's prev is the
SHA-256 of the previous line. Reports the entry count or the first broken entry.
The log is shared by all teams of this daemon; TEAM only narrows the count shown.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			root, err := config.TeamRootDir()
			if err != nil {
				return err
			}
			want, ofTeam := firstArg(args), 0
			needle := []byte(`"team":"` + want + `"`)
			n, err := auditlog.VerifyEach(filepath.Join(root, "audit.log"), func(line []byte) {
				if want != "" && bytes.Contains(line, needle) {
					ofTeam++
				}
			})
			if err != nil {
				return err
			}
			if want != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "Audit chain ok: %d entries (%d of team %s).\n", n, ofTeam, want)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Audit chain ok: %d entries.\n", n)
			}
			return nil
		},
	}
	cmd := &cobra.Command{Use: "audit", Short: "Team audit log"}
	cmd.AddCommand(verify)
	return cmd
}
