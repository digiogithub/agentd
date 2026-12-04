package main

// Team shared resources on the CLI (design team-channels §12, §16, story
// AGED-US-0062): `agentd lease acquire|renew|release|respond|ls|exec`, run
// from inside a session joined to a team with cap resources (ls also works
// for humans).
//
// Leases are advisory: the hub orders access and hands out fencing tokens,
// but nothing stops a program that does not ask for a lease. `agentd lease
// exec` wraps a command: it acquires the lease (waiting up to --wait), runs
// the command with AGENTD_LEASE_ID, AGENTD_LEASE_TOKEN, AGENTD_LEASE_RESOURCE
// and AGENTD_LEASE_EXPIRES set, renews the lease while the command runs,
// releases it when the command exits and exits with the command's code.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
)

// exitCodeError makes main exit with code without printing anything.
type exitCodeError struct{ code int }

func (e exitCodeError) Error() string { return "exit status " + strconv.Itoa(e.code) }

// leaseAPI is what `agentd lease exec` needs from the daemon (replaced in
// tests).
type leaseAPI interface {
	Acquire(a proto.TeamLeaseAcquireArgs) (proto.TeamLease, error)
	Renew(a proto.TeamLeaseRefArgs) (proto.TeamLease, error)
	Release(a proto.TeamLeaseRefArgs) (proto.TeamLeaseStateResult, error)
}

// daemonLeaseAPI opens one connection per call, so a renew never waits
// behind another call.
type daemonLeaseAPI struct{}

func (daemonLeaseAPI) Acquire(a proto.TeamLeaseAcquireArgs) (r proto.TeamLease, err error) {
	err = withClient(func(c *client.Client) error { r, err = c.TeamLeaseAcquire(a); return err })
	return r, err
}

func (daemonLeaseAPI) Renew(a proto.TeamLeaseRefArgs) (r proto.TeamLease, err error) {
	err = withClient(func(c *client.Client) error { r, err = c.TeamLeaseRenew(a); return err })
	return r, err
}

func (daemonLeaseAPI) Release(a proto.TeamLeaseRefArgs) (r proto.TeamLeaseStateResult, err error) {
	err = withClient(func(c *client.Client) error { r, err = c.TeamLeaseRelease(a); return err })
	return r, err
}

var leaseAPIImpl leaseAPI = daemonLeaseAPI{}

func leaseCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "lease",
		Short: "Lease shared team resources (advisory locks with fencing tokens)",
		Long: `Lease the shared resources of your team (the roster's resources) from a session
joined with cap resources. Leases are advisory: they order access between agents
that ask for them and nothing stops a program that does not; a resource that
cares can check the fencing token (higher = newer holder).`,
	}
	cmd.AddCommand(leaseAcquireCmd(), leaseRenewCmd(), leaseReleaseCmd(), leaseRespondCmd(), leaseLsCmd(), leaseExecCmd())
	return cmd
}

func waitSeconds(d time.Duration) (int, error) {
	if d < 0 || d > proto.MaxLeaseWait*time.Second {
		return 0, fmt.Errorf("--wait must be 0..%s", time.Duration(proto.MaxLeaseWait)*time.Second)
	}
	return int((d + time.Second - 1) / time.Second), nil
}

func printLease(w io.Writer, l proto.TeamLease) {
	if l.Queued {
		fmt.Fprintf(w, "queued %s on %s (team %s), position %d", l.Lease, l.Resource, l.Team, l.Position)
		if l.Holder != "" {
			fmt.Fprintf(w, ", held by %s", l.Holder)
		}
		if l.ETA != "" {
			fmt.Fprintf(w, ", eta %s", l.ETA)
		}
		fmt.Fprintln(w)
		return
	}
	fmt.Fprintf(w, "held %s on %s (team %s), mode %s, token %d, expires %s\n", l.Lease, l.Resource, l.Team, l.Mode, l.Token, l.Expires)
}

func leaseAcquireCmd() *cobra.Command {
	var (
		teamName, mode, purpose, duration string
		wait                              time.Duration
		asJSON                            bool
	)
	cmd := &cobra.Command{
		Use:   "acquire RESOURCE [RESOURCE...]",
		Short: "Acquire one resource, or several (all of them or none)",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ws, err := waitSeconds(wait)
			if err != nil {
				return err
			}
			return withClient(func(c *client.Client) error {
				if len(args) == 1 {
					r, err := c.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{Team: teamName, Wait: ws,
						TeamLeaseReq: proto.TeamLeaseReq{Resource: args[0], Mode: mode, Purpose: purpose, Duration: duration}})
					if err != nil {
						return err
					}
					if asJSON {
						return printJSON(cmd.OutOrStdout(), r)
					}
					printLease(cmd.OutOrStdout(), r)
					return nil
				}
				a := proto.TeamLeaseAcquireAllArgs{Team: teamName, Wait: ws}
				for _, res := range args {
					a.Resources = append(a.Resources, proto.TeamLeaseReq{Resource: res, Mode: mode, Purpose: purpose, Duration: duration})
				}
				r, err := c.TeamLeaseAcquireAll(a)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), r)
				}
				for _, l := range r.Leases {
					printLease(cmd.OutOrStdout(), l)
				}
				return nil
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&teamName, "team", "", "team (default: the session's team)")
	f.StringVar(&mode, "mode", "", "read or write on rw resources (default: the resource's mode)")
	f.StringVar(&purpose, "purpose", "", "one line: what the resource is needed for")
	f.StringVar(&duration, "duration", "", "lease duration (default and maximum: the resource's max_lease)")
	f.DurationVar(&wait, "wait", 0, "wait this long for a queued request to be granted")
	f.BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func leaseRenewCmd() *cobra.Command {
	var teamName, duration string
	cmd := &cobra.Command{
		Use:   "renew LEASE",
		Short: "Extend a lease you hold",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				r, err := c.TeamLeaseRenew(proto.TeamLeaseRefArgs{Team: teamName, Lease: args[0], Duration: duration})
				if err != nil {
					return err
				}
				printLease(cmd.OutOrStdout(), r)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&teamName, "team", "", "team (default: the session's team)")
	cmd.Flags().StringVar(&duration, "duration", "", "new duration from now (default and maximum: the resource's max_lease)")
	return cmd
}

func leaseReleaseCmd() *cobra.Command {
	var teamName string
	cmd := &cobra.Command{
		Use:   "release LEASE",
		Short: "Release a lease you hold, or cancel a queued request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(func(c *client.Client) error {
				r, err := c.TeamLeaseRelease(proto.TeamLeaseRefArgs{Team: teamName, Lease: args[0]})
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s on %s: %s\n", r.Lease, r.Resource, r.State)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&teamName, "team", "", "team (default: the session's team)")
	return cmd
}

func leaseRespondCmd() *cobra.Command {
	var teamName, sessionName string
	cmd := &cobra.Command{
		Use:   "respond LEASE release|eta MINUTES|refuse",
		Short: "Answer a request to give up a lease you hold (a human: --session names the holder)",
		Args:  cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			a := proto.TeamLeaseRespondArgs{Team: teamName, Name: sessionName, Lease: args[0], Answer: args[1]}
			switch {
			case a.Answer == "eta" && len(args) == 3:
				n, err := strconv.Atoi(args[2])
				if err != nil || n <= 0 {
					return fmt.Errorf("eta needs a number of minutes")
				}
				a.ETAMinutes = n
			case a.Answer == "eta":
				return fmt.Errorf("eta needs a number of minutes")
			case len(args) == 3:
				return fmt.Errorf("only eta takes minutes")
			}
			return withClient(func(c *client.Client) error {
				r, err := c.TeamLeaseRespond(a)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s on %s: %s\n", r.Lease, r.Resource, r.State)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&sessionName, "session", "", "answer as the owner for this local session that holds the lease")
	cmd.Flags().StringVar(&teamName, "team", "", "team (default: the session's team)")
	return cmd
}

// leaseRow is the part of the hub's lease and queue objects ls prints.
type leaseRow struct {
	Lease    string `json:"lease"`
	Resource string `json:"resource"`
	Mode     string `json:"mode"`
	Holder   struct {
		User    string `json:"user"`
		Session string `json:"session"`
	} `json:"holder"`
	Token       uint64 `json:"token"`
	Expires     string `json:"expires"`
	Position    int    `json:"position"`
	Since       string `json:"since"`
	RequestedBy *struct {
		User    string `json:"user"`
		Session string `json:"session"`
	} `json:"requested_by"`
	Answer string `json:"answer"`
}

func leaseLsCmd() *cobra.Command {
	var a proto.TeamLeasesArgs
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "ls [RESOURCE]",
		Short: "List held leases and queued requests",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a.Resource = firstArg(args)
			return withClient(func(c *client.Client) error {
				res, err := c.TeamLeases(a)
				if err != nil {
					return err
				}
				if asJSON {
					return printJSON(cmd.OutOrStdout(), res)
				}
				if len(res.Leases) == 0 && len(res.Queues) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "No leases.")
					return nil
				}
				w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(w, "RESOURCE\tSTATE\tHOLDER\tMODE\tTOKEN\tUNTIL/SINCE\tLEASE")
				for _, raw := range res.Leases {
					var r leaseRow
					if json.Unmarshal(raw, &r) != nil {
						continue
					}
					state := "held"
					if r.RequestedBy != nil {
						state = "requested by " + r.RequestedBy.User + "/" + r.RequestedBy.Session
						if r.Answer != "" {
							state += " (" + r.Answer + ")"
						}
					}
					fmt.Fprintf(w, "%s\t%s\t%s/%s\t%s\t%d\t%s\t%s\n", r.Resource, state, r.Holder.User, r.Holder.Session, r.Mode,
						r.Token, r.Expires, r.Lease)
				}
				for _, raw := range res.Queues {
					var r leaseRow
					if json.Unmarshal(raw, &r) != nil {
						continue
					}
					fmt.Fprintf(w, "%s\tqueued #%d\t%s/%s\t%s\t-\t%s\t%s\n", r.Resource, r.Position, r.Holder.User, r.Holder.Session,
						r.Mode, r.Since, r.Lease)
				}
				return w.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&a.Team, "team", "", "team (default: the only linked team, or the session's)")
	cmd.Flags().StringVar(&a.Name, "name", "", "only the leases of this local session (humans)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func leaseExecCmd() *cobra.Command {
	var o leaseExecOpts
	cmd := &cobra.Command{
		Use:   "exec RESOURCE [flags] -- COMMAND [ARGS...]",
		Short: "Run a command while holding a lease (acquire, renew while it runs, release on exit)",
		Long: `Acquire RESOURCE (waiting up to --wait while it is busy), run COMMAND with
AGENTD_LEASE_ID, AGENTD_LEASE_TOKEN (fencing token), AGENTD_LEASE_RESOURCE and
AGENTD_LEASE_EXPIRES in its environment, renew the lease while it runs, release
it when it exits and exit with its exit code. SIGINT, SIGTERM and SIGHUP are
passed to the command. The lease is advisory: if it is lost (expired, forced)
a warning is printed and the command keeps running.`,
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.ArgsLenAtDash() != 1 {
				return fmt.Errorf("usage: agentd lease exec RESOURCE [flags] -- COMMAND [ARGS...]")
			}
			o.resource, o.argv = args[0], args[1:]
			return runLeaseExec(leaseAPIImpl, o, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.team, "team", "", "team (default: the session's team)")
	f.StringVar(&o.mode, "mode", "", "read or write on rw resources (default: the resource's mode)")
	f.StringVar(&o.purpose, "purpose", "", "one line: what the resource is needed for (default: the command)")
	f.StringVar(&o.duration, "duration", "", "lease duration, renewed while the command runs (default: the resource's max_lease)")
	f.DurationVar(&o.wait, "wait", 5*time.Minute, "how long to wait for a busy resource (0 = fail at once)")
	return cmd
}

type leaseExecOpts struct {
	team, resource, mode, purpose, duration string
	wait                                    time.Duration
	argv                                    []string
}

// leaseRenewEvery is how often exec renews: a third of the remaining time,
// at least a second.
func leaseRenewEvery(expires string, now time.Time) time.Duration {
	t, err := time.Parse(time.RFC3339, expires)
	if err != nil {
		return 30 * time.Second
	}
	return max((t.Sub(now))/3, time.Second)
}

func runLeaseExec(api leaseAPI, o leaseExecOpts, stdin io.Reader, stdout, stderr io.Writer) error {
	ws, err := waitSeconds(o.wait)
	if err != nil {
		return err
	}
	purpose := o.purpose
	if purpose == "" {
		purpose = strings.Join(o.argv, " ")
		if r := []rune(purpose); len(r) > 200 {
			purpose = string(r[:200])
		}
	}
	l, err := api.Acquire(proto.TeamLeaseAcquireArgs{Team: o.team, Wait: ws,
		TeamLeaseReq: proto.TeamLeaseReq{Resource: o.resource, Mode: o.mode, Purpose: purpose, Duration: o.duration}})
	if err != nil {
		return err
	}
	ref := proto.TeamLeaseRefArgs{Team: o.team, Lease: l.Lease}
	if l.Queued {
		_, _ = api.Release(ref) // cancel the queued request
		holder := ""
		if l.Holder != "" {
			holder = " (held by " + l.Holder + ")"
		}
		return fmt.Errorf("lease exec: %s not granted within %s%s", o.resource, o.wait, holder)
	}
	c := exec.Command(o.argv[0], o.argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, stderr
	c.Env = append(os.Environ(), "AGENTD_LEASE_ID="+l.Lease, "AGENTD_LEASE_TOKEN="+strconv.FormatUint(l.Token, 10),
		"AGENTD_LEASE_RESOURCE="+l.Resource, "AGENTD_LEASE_EXPIRES="+l.Expires)
	if err := c.Start(); err != nil {
		_, _ = api.Release(ref)
		return fmt.Errorf("lease exec: %w", err)
	}
	sigs := make(chan os.Signal, 4)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigs)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { // renew while the command runs
		defer wg.Done()
		expires := l.Expires
		lost := false
		for {
			select {
			case <-done:
				return
			case sig := <-sigs:
				_ = c.Process.Signal(sig)
				continue
			case <-time.After(leaseRenewEvery(expires, time.Now())):
			}
			if lost {
				continue
			}
			r, err := api.Renew(proto.TeamLeaseRefArgs{Team: o.team, Lease: l.Lease, Duration: o.duration})
			if err != nil {
				code := client.ErrorCode(err)
				if code == proto.CodeNotFound || code == proto.CodeConflict || code == proto.CodeForbidden {
					lost = true
					fmt.Fprintf(stderr, "agentd lease exec: lease %s on %s lost: %v (the command keeps running)\n", l.Lease, l.Resource, err)
				} else {
					fmt.Fprintf(stderr, "agentd lease exec: renew of %s failed: %v (retrying)\n", l.Lease, err)
					expires = time.Now().Add(3 * time.Second).UTC().Format(time.RFC3339) // retry in about a second
				}
				continue
			}
			expires = r.Expires
		}
	}()
	waitErr := c.Wait()
	close(done)
	wg.Wait()
	if _, err := api.Release(ref); err != nil {
		fmt.Fprintf(stderr, "agentd lease exec: release of %s failed: %v\n", l.Lease, err)
	}
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			code := ee.ExitCode()
			if code < 0 { // killed by a signal
				code = 128
				if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					code += int(ws.Signal())
				}
			}
			return exitCodeError{code: code}
		}
		return fmt.Errorf("lease exec: %w", waitErr)
	}
	return nil
}
