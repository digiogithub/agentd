package main

// agentd approval: the typed approval transport (contract
// docs/design/api/approvals.md). `request` and `wait` print the record as one
// JSON line on stdout and say the outcome through the exit code, so another
// program (the sentinel client) can drive them.

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
)

// Exit codes of approval request / wait.
const (
	approvalExitAnswered  = 0
	approvalExitOther     = 1
	approvalExitInvalid   = 2
	approvalExitExpired   = 3
	approvalExitCancelled = 4
	approvalExitPending   = 5
)

// approvalAPI is what the approval commands need from the daemon (replaced
// in tests).
type approvalAPI interface {
	ApprovalSubmit(a proto.ApprovalSubmitArgs) (proto.Approval, error)
	ApprovalWait(id string, waitMs int) (proto.Approval, error)
	ApprovalCancel(id string) (proto.Approval, error)
	Approvals(a proto.ApprovalsArgs) (proto.ApprovalsResult, error)
	ApprovalAnswer(id, response string) (proto.Approval, error)
}

func approvalCmd() *cobra.Command {
	return newApprovalCmd(func() (approvalAPI, func(), error) {
		c, err := connect()
		if err != nil {
			return nil, nil, err
		}
		return c, func() { _ = c.Close() }, nil
	}, time.Now)
}

// approvalExit maps a record's state onto the exit code.
func approvalExit(state string) int {
	switch state {
	case proto.ApprovalAnswered:
		return approvalExitAnswered
	case proto.ApprovalExpired:
		return approvalExitExpired
	case proto.ApprovalCancelled:
		return approvalExitCancelled
	}
	return approvalExitPending
}

// approvalErr reports a daemon error on stderr and turns it into the exit
// code: invalid = 2, anything else = 1.
func approvalErr(w io.Writer, err error) error {
	code := client.ErrorCode(err)
	if code != "" {
		fmt.Fprintf(w, "agentd: %v (code %s)\n", err, code)
	} else {
		fmt.Fprintf(w, "agentd: %v\n", err)
	}
	if code == proto.CodeInvalid {
		return exitCodeError{code: approvalExitInvalid}
	}
	return exitCodeError{code: approvalExitOther}
}

// readEnvelope reads stdin (at most limit bytes) and strips one trailing
// newline; every other byte is kept.
func readEnvelope(r io.Reader, limit int) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, int64(limit)+3))
	if err != nil {
		return "", err
	}
	s := string(data)
	if strings.HasSuffix(s, "\r\n") {
		s = s[:len(s)-2]
	} else if strings.HasSuffix(s, "\n") {
		s = s[:len(s)-1]
	}
	return s, nil
}

func newApprovalCmd(open func() (approvalAPI, func(), error), now func() time.Time) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "approval",
		Short: "Carry typed approval requests to the owner's app and their answers back",
		Long: `An agent session submits an opaque approval request (a JSON object built by an
external broker); the owner's app shows it and answers with an opaque JSON
response, which the requester gets back unchanged. agentd never interprets
either and never types anything into a terminal. Records live in daemon memory
only (lost on stop and upgrade).

request and wait print the record as one JSON line and exit with:
  0 answered (field "response"), 3 expired, 4 cancelled (or unknown id),
  5 still pending, 2 invalid, 1 any other error.`,
	}
	with := func(fn func(api approvalAPI) error) error {
		api, closeFn, err := open()
		if err != nil {
			return err
		}
		defer closeFn()
		return fn(api)
	}
	printRec := func(w io.Writer, a proto.Approval) error {
		b, err := json.Marshal(a)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, string(b))
		return err
	}
	// waitLoop long-polls until the record closes or the deadline passes,
	// then prints it and returns the exit code.
	waitLoop := func(cmd *cobra.Command, api approvalAPI, id string, deadline time.Time, first *proto.Approval) error {
		cur := first
		for cur == nil || (cur.State == proto.ApprovalPending && now().Before(deadline)) {
			ms := int(time.Until(deadline) / time.Millisecond)
			ms = max(0, min(ms, proto.MaxApprovalWaitMs))
			a, err := api.ApprovalWait(id, ms)
			if err != nil {
				if client.ErrorCode(err) == proto.CodeNotFound {
					fmt.Fprintf(cmd.ErrOrStderr(), "agentd: %v (treated as cancelled)\n", err)
					return exitCodeError{code: approvalExitCancelled}
				}
				return approvalErr(cmd.ErrOrStderr(), err)
			}
			cur = &a
		}
		if err := printRec(cmd.OutOrStdout(), *cur); err != nil {
			return err
		}
		if c := approvalExit(cur.State); c != 0 {
			return exitCodeError{code: c}
		}
		return nil
	}

	var id, expires string
	var ttl, wait time.Duration
	request := &cobra.Command{
		Use:   "request --id ID (--expires RFC3339 | --ttl D) [--wait D] < envelope.json",
		Short: "Submit an approval request read from stdin (agent sessions only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if id == "" || (expires == "") == (ttl == 0) {
				fmt.Fprintln(cmd.ErrOrStderr(), "agentd: approval request needs --id and exactly one of --expires or --ttl")
				return exitCodeError{code: approvalExitInvalid}
			}
			if ttl < 0 || wait < 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "agentd: --ttl and --wait must not be negative")
				return exitCodeError{code: approvalExitInvalid}
			}
			if expires == "" {
				expires = now().Add(ttl).UTC().Format(time.RFC3339)
			}
			env, err := readEnvelope(cmd.InOrStdin(), proto.MaxApprovalEnvelope)
			if err != nil {
				return err
			}
			return with(func(api approvalAPI) error {
				deadline := now().Add(wait)
				ms := int(min(wait, proto.MaxApprovalWaitMs*time.Millisecond) / time.Millisecond)
				a, err := api.ApprovalSubmit(proto.ApprovalSubmitArgs{ID: id, Envelope: env, ExpiresAt: expires, WaitMs: ms})
				if err != nil {
					return approvalErr(cmd.ErrOrStderr(), err)
				}
				return waitLoop(cmd, api, id, deadline, &a)
			})
		},
	}
	request.Flags().StringVar(&id, "id", "", "request id ([A-Za-z0-9._-]{1,64}, chosen by the caller)")
	request.Flags().StringVar(&expires, "expires", "", "last moment an answer is accepted (RFC 3339, at most 24 h ahead)")
	request.Flags().DurationVar(&ttl, "ttl", 0, "expire this long from now (instead of --expires)")
	request.Flags().DurationVar(&wait, "wait", 0, "wait this long for the answer (0 = return at once)")

	var wwait time.Duration
	waitCmd := &cobra.Command{
		Use:   "wait ID [--wait D]",
		Short: "Wait for an approval to close and print it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if wwait < 0 {
				fmt.Fprintln(cmd.ErrOrStderr(), "agentd: --wait must not be negative")
				return exitCodeError{code: approvalExitInvalid}
			}
			return with(func(api approvalAPI) error {
				return waitLoop(cmd, api, args[0], now().Add(wwait), nil)
			})
		},
	}
	waitCmd.Flags().DurationVar(&wwait, "wait", 5*time.Minute, "how long to wait")

	cancel := &cobra.Command{
		Use:   "cancel ID",
		Short: "Withdraw a pending approval request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return with(func(api approvalAPI) error {
				a, err := api.ApprovalCancel(args[0])
				if err != nil {
					return approvalErr(cmd.ErrOrStderr(), err)
				}
				return printRec(cmd.OutOrStdout(), a)
			})
		},
	}

	var all, asJSON bool
	ls := &cobra.Command{
		Use:   "ls [--all] [--json]",
		Short: "List approval requests (pending; --all: also the closed ones still kept)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return with(func(api approvalAPI) error {
				a := proto.ApprovalsArgs{}
				if all {
					a.States = []string{proto.ApprovalPending, proto.ApprovalAnswered, proto.ApprovalExpired, proto.ApprovalCancelled}
				}
				r, err := api.Approvals(a)
				if err != nil {
					return err
				}
				if asJSON {
					enc := json.NewEncoder(cmd.OutOrStdout())
					enc.SetIndent("", "  ")
					return enc.Encode(r)
				}
				if len(r.Approvals) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), "no approval requests")
					return nil
				}
				tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintln(tw, "ID\tSESSION\tSTATE\tEXPIRES\tBYTES")
				for _, x := range r.Approvals {
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\n", x.ID, x.Session, x.State, x.ExpiresAt, len(x.Envelope))
				}
				return tw.Flush()
			})
		},
	}
	ls.Flags().BoolVar(&all, "all", false, "include answered, expired and cancelled records")
	ls.Flags().BoolVar(&asJSON, "json", false, "print JSON (with the envelopes)")

	answer := &cobra.Command{
		Use:   "answer ID < response.json",
		Short: "Deliver a response read from stdin (humans; the owner's app normally does this)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			resp, err := readEnvelope(cmd.InOrStdin(), proto.MaxApprovalResponse)
			if err != nil {
				return err
			}
			return with(func(api approvalAPI) error {
				a, err := api.ApprovalAnswer(args[0], resp)
				if err != nil {
					return approvalErr(cmd.ErrOrStderr(), err)
				}
				return printRec(cmd.OutOrStdout(), a)
			})
		},
	}
	cmd.AddCommand(request, waitCmd, cancel, ls, answer)
	for _, c := range cmd.Commands() {
		c.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
			fmt.Fprintf(c.ErrOrStderr(), "agentd: %v\n", err)
			return exitCodeError{code: approvalExitInvalid}
		})
	}
	return cmd
}
