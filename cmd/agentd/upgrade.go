package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

// daemonUpgradeCmd is `agentd daemon upgrade`: the running daemon execs the
// installed binary in place and keeps every session (op upgrade).
func daemonUpgradeCmd() *cobra.Command {
	var binary string
	var wait time.Duration
	cmd := &cobra.Command{
		Use:   "upgrade [--binary PATH]",
		Short: "Replace the running daemon with the installed binary, keeping every session",
		Long: `Ask the running daemon to exec a new agentd binary in the same process and
hand it every session: agents keep running, config.toml is reloaded. Attached
terminals and event streams are disconnected (reattach afterwards). Use it
after installing a new agentd package instead of restarting the service.

The default binary is the path the daemon runs from. A daemon older than this
feature cannot hand over: it needs one restart (which stops its sessions).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if binary != "" {
				abs, err := filepath.Abs(binary)
				if err != nil {
					return err
				}
				binary = abs
			}
			c, err := client.Dial(config.SocketPath())
			if err != nil {
				return fmt.Errorf("no daemon running: %w", err)
			}
			res, err := c.Upgrade(binary)
			c.Close()
			if err != nil {
				if client.ErrorCode(err) == "" && isUnknownOp(err) {
					return errors.New("the running daemon is too old to upgrade in place: restart it once " +
						"(systemctl --user restart agentd, or agentd shutdown; this stops its sessions)")
				}
				return err
			}
			fmt.Printf("upgrading daemon %s (pid %d, %d sessions) to %s...\n", res.Version, res.Pid, res.Sessions, res.Binary)
			deadline := time.Now().Add(wait)
			for time.Now().Before(deadline) {
				time.Sleep(200 * time.Millisecond)
				c, err := client.Dial(config.SocketPath())
				if err != nil {
					continue
				}
				p, err := c.Ping()
				c.Close()
				if err != nil || p.Epoch == res.Epoch {
					continue
				}
				if p.Pid != res.Pid {
					return fmt.Errorf("a new daemon (pid %d) answers instead of pid %d: the handoff failed, see daemon.log", p.Pid, res.Pid)
				}
				fmt.Printf("daemon upgraded to %s (pid %d)\n", p.Version, p.Pid)
				return nil
			}
			return fmt.Errorf("the daemon did not come back within %s: see daemon.log", wait)
		},
	}
	cmd.Flags().StringVar(&binary, "binary", "", "agentd binary to exec (default: the path the daemon runs from)")
	cmd.Flags().DurationVar(&wait, "wait", 30*time.Second, "how long to wait for the upgraded daemon")
	return cmd
}

func isUnknownOp(err error) bool {
	var re *proto.RemoteError
	return errors.As(err, &re) && len(re.Msg) > 0 && strings.Contains(re.Msg, "unknown op")
}
