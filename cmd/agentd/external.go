package main

// agentd external / agentd delivery: external sessions (a process agentd did
// not start registers as a peer session) and the delivery mode of a session.
// Programs such as Pando call the ops themselves; these commands are for
// scripts and debugging.

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/proto"
)

func externalCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "external",
		Short: "Register a process agentd did not start as a peer session",
		Long: `An external session is a process of yours that agentd did not start (for
example a Pando opened by hand). Once registered it has a session name and a
token, other agents can message it, and every process it starts resolves as
that session. agentd never types into it: it reads its own inbox. It leaves
when its process ends or with 'agentd external unregister'.`,
	}
	cmd.AddCommand(externalRegisterCmd(), externalUnregisterCmd(), externalStatusCmd())
	return cmd
}

func externalRegisterCmd() *cobra.Command {
	var a proto.ExternalRegisterArgs
	cmd := &cobra.Command{
		Use:   "register [--pid PID] [--name NAME] [--exact] [--harness H] [--cwd DIR]",
		Short: "Register a process (default: the parent shell) as an external session",
		Long: `Register PID (default: this command's parent, usually your shell) as an
external session and print the registration as JSON, token included. The pid
must be this command's parent or one of its ancestors. Commands run from that
shell then act as the session; keep the token secret.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.Pid == 0 {
				a.Pid = os.Getppid()
			}
			if a.Cwd == "" {
				a.Cwd, _ = os.Getwd()
			}
			c, err := connect()
			if err != nil {
				return err
			}
			defer c.Close()
			res, err := c.ExternalRegister(a)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(res)
		},
	}
	f := cmd.Flags()
	f.IntVar(&a.Pid, "pid", 0, "process to register (default: the parent of this command)")
	f.StringVar(&a.Name, "name", "", "wanted session name (numbered when taken, unless --exact)")
	f.BoolVar(&a.Exact, "exact", false, "fail instead of numbering a taken name")
	f.StringVar(&a.Harness, "harness", "", "program name shown for the session (e.g. pando)")
	f.StringVar(&a.Cwd, "cwd", "", "working directory shown for the session (default: current)")
	return cmd
}

func externalUnregisterCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "unregister [NAME]",
		Short: "End an external session (default: the calling one)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			c, err := connect()
			if err != nil {
				return err
			}
			defer c.Close()
			res, err := c.ExternalUnregister(name)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "unregistered %s\n", res.Name)
			return nil
		},
	}
}

func externalStatusCmd() *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "status idle|working|waiting [--reason TEXT]",
		Short: "Report the calling external session's status",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			defer c.Close()
			res, err := c.ExternalStatus(args[0], reason)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s (revision %d)\n", res.Status, res.Revision)
			return nil
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "short reason shown with the status")
	return cmd
}

func deliveryCmd() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "delivery daemon|self [--session NAME]",
		Short: "Set how a session gets its mail: typed in by agentd, or read by itself",
		Long: `daemon (default): agentd types queued messages into the session when it is
idle (ACP sessions get them as prompts). self: agentd leaves them queued; the
session reads them with inbox (watch mail.queued events). Without --session it
sets the calling session's mode.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := connect()
			if err != nil {
				return err
			}
			defer c.Close()
			res, err := c.SessionDelivery(name, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s: delivery %s\n", res.Name, res.Delivery)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "session", "", "session to change (humans; default: the calling session)")
	return cmd
}
