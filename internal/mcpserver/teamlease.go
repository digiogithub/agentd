package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/proto"
)

// Team shared resources (leases), story AGED-US-0062. Leases are advisory:
// they order access between agents that ask for them; nothing stops a
// program that ignores them.

const (
	descLeaseAcquire = "Lease a shared team resource (see the roster's resources; only when your owner joined you with " +
		"cap resources) before you use it: resource (or resources, to get all of them or none), a one-line purpose, " +
		"optional mode (read|write on rw resources) and duration (default and maximum: the resource's max_lease). " +
		"When the resource is busy the request queues (queued, position) and the holder is asked to make room; " +
		"wait (seconds, max 600) waits for the grant, else a notice is typed in when it is granted. Use the token " +
		"(fencing: higher = newer holder) where the resource accepts one. Renew before expires; release as soon as you are done."
	descLeaseRenew   = "Extend a lease you hold (duration default and maximum: the resource's max_lease)."
	descLeaseRelease = "Release a lease you hold, or cancel a queued request (an all-or-none request is cancelled as a whole)."
	descLeaseRespond = "Answer a request (typed into your terminal as [agentd team lease <resource> requested]) to give " +
		"up a lease you hold: release (only once the resource is in a safe state), eta with eta_minutes (when you will " +
		"be done) or refuse. Without an answer in 10 minutes your owner and the resource's stewards are told."
	descLeases = "List the team's held leases and queued requests (optionally for one resource)."
)

// MaxMCPLeaseWait caps agentd_lease_acquire's wait (seconds).
const MaxMCPLeaseWait = 600

// LeaseReqInput is one resource of agentd_lease_acquire.
type LeaseReqInput struct {
	Resource string `json:"resource" jsonschema:"resource id from the roster"`
	Mode     string `json:"mode,omitempty" jsonschema:"read or write on rw resources; empty = the resource's mode"`
	Purpose  string `json:"purpose,omitempty" jsonschema:"one line: what you need it for"`
	Duration string `json:"duration,omitempty" jsonschema:"e.g. 30m; empty = the resource's max_lease"`
}

// LeaseAcquireInput is the input of agentd_lease_acquire.
type LeaseAcquireInput struct {
	Resource  string          `json:"resource,omitempty" jsonschema:"resource id (or use resources)"`
	Mode      string          `json:"mode,omitempty" jsonschema:"read or write on rw resources"`
	Purpose   string          `json:"purpose,omitempty" jsonschema:"one line: what you need it for"`
	Duration  string          `json:"duration,omitempty" jsonschema:"e.g. 30m; empty = the resource's max_lease"`
	Resources []LeaseReqInput `json:"resources,omitempty" jsonschema:"several resources: all of them or none (at most 8)"`
	Wait      int             `json:"wait,omitempty" jsonschema:"seconds to wait for a queued request (max 600)"`
}

// LeaseOutput is a held or queued lease.
type LeaseOutput struct {
	Lease    string `json:"lease"`
	Resource string `json:"resource"`
	Mode     string `json:"mode,omitempty"`
	Token    uint64 `json:"token,omitempty" jsonschema:"fencing token (held leases)"`
	Expires  string `json:"expires,omitempty"`
	Queued   bool   `json:"queued,omitempty"`
	Position int    `json:"position,omitempty" jsonschema:"place in the queue (queued requests)"`
	Holder   string `json:"holder,omitempty" jsonschema:"user/session holding the resource (queued requests)"`
	ETA      string `json:"eta,omitempty" jsonschema:"when the holder said it will be done"`
}

// LeaseAcquireOutput is the output of agentd_lease_acquire.
type LeaseAcquireOutput struct {
	Leases []LeaseOutput `json:"leases"`
	Queued bool          `json:"queued" jsonschema:"true while at least one request waits"`
}

func leaseOut(l proto.TeamLease) LeaseOutput {
	return LeaseOutput{Lease: l.Lease, Resource: l.Resource, Mode: l.Mode, Token: l.Token, Expires: l.Expires, Queued: l.Queued,
		Position: l.Position, Holder: l.Holder, ETA: l.ETA}
}

func (h *handlers) leaseAcquire(_ context.Context, _ *mcp.CallToolRequest, in LeaseAcquireInput) (*mcp.CallToolResult, LeaseAcquireOutput, error) {
	out := LeaseAcquireOutput{Leases: []LeaseOutput{}}
	if in.Wait < 0 || in.Wait > MaxMCPLeaseWait {
		return nil, out, errors.New("'wait' must be 0..600 seconds")
	}
	if (in.Resource == "") == (len(in.Resources) == 0) {
		return nil, out, errors.New("give either 'resource' or 'resources'")
	}
	err := h.asSession(func(c *client.Client) error {
		if in.Resource != "" {
			r, err := c.TeamLeaseAcquire(proto.TeamLeaseAcquireArgs{TeamLeaseReq: proto.TeamLeaseReq{Resource: in.Resource,
				Mode: in.Mode, Purpose: in.Purpose, Duration: in.Duration}, Wait: in.Wait})
			if err != nil {
				return err
			}
			out.Leases, out.Queued = []LeaseOutput{leaseOut(r)}, r.Queued
			return nil
		}
		args := proto.TeamLeaseAcquireAllArgs{Wait: in.Wait}
		for _, r := range in.Resources {
			args.Resources = append(args.Resources, proto.TeamLeaseReq{Resource: r.Resource, Mode: r.Mode, Purpose: r.Purpose,
				Duration: r.Duration})
		}
		r, err := c.TeamLeaseAcquireAll(args)
		if err != nil {
			return err
		}
		for _, l := range r.Leases {
			out.Leases = append(out.Leases, leaseOut(l))
		}
		out.Queued = r.Queued
		return nil
	})
	return nil, out, err
}

// LeaseRenewInput is the input of agentd_lease_renew.
type LeaseRenewInput struct {
	Lease    string `json:"lease" jsonschema:"lease id"`
	Duration string `json:"duration,omitempty" jsonschema:"e.g. 30m; empty = the resource's max_lease"`
}

func (h *handlers) leaseRenew(_ context.Context, _ *mcp.CallToolRequest, in LeaseRenewInput) (*mcp.CallToolResult, LeaseOutput, error) {
	var out LeaseOutput
	if strings.TrimSpace(in.Lease) == "" {
		return nil, out, errors.New("'lease' is required")
	}
	err := h.asSession(func(c *client.Client) error {
		r, err := c.TeamLeaseRenew(proto.TeamLeaseRefArgs{Lease: in.Lease, Duration: in.Duration})
		out = leaseOut(r)
		return err
	})
	return nil, out, err
}

// LeaseRefInput is the input of agentd_lease_release.
type LeaseRefInput struct {
	Lease string `json:"lease" jsonschema:"lease id"`
}

// LeaseStateOutput is the output of agentd_lease_release and agentd_lease_respond.
type LeaseStateOutput struct {
	Lease    string `json:"lease"`
	Resource string `json:"resource"`
	State    string `json:"state"`
}

func (h *handlers) leaseRelease(_ context.Context, _ *mcp.CallToolRequest, in LeaseRefInput) (*mcp.CallToolResult, LeaseStateOutput, error) {
	var out LeaseStateOutput
	if strings.TrimSpace(in.Lease) == "" {
		return nil, out, errors.New("'lease' is required")
	}
	err := h.asSession(func(c *client.Client) error {
		r, err := c.TeamLeaseRelease(proto.TeamLeaseRefArgs{Lease: in.Lease})
		out = LeaseStateOutput{Lease: r.Lease, Resource: r.Resource, State: r.State}
		return err
	})
	return nil, out, err
}

// LeaseRespondInput is the input of agentd_lease_respond.
type LeaseRespondInput struct {
	Lease      string `json:"lease" jsonschema:"the lease id named in the request notice"`
	Answer     string `json:"answer" jsonschema:"release, eta or refuse"`
	ETAMinutes int    `json:"eta_minutes,omitempty" jsonschema:"with answer eta: minutes until you are done (1..1440)"`
}

func (h *handlers) leaseRespond(_ context.Context, _ *mcp.CallToolRequest, in LeaseRespondInput) (*mcp.CallToolResult, LeaseStateOutput, error) {
	var out LeaseStateOutput
	if strings.TrimSpace(in.Lease) == "" || strings.TrimSpace(in.Answer) == "" {
		return nil, out, errors.New("'lease' and 'answer' (release, eta or refuse) are required")
	}
	err := h.asSession(func(c *client.Client) error {
		r, err := c.TeamLeaseRespond(proto.TeamLeaseRespondArgs{Lease: in.Lease, Answer: in.Answer, ETAMinutes: in.ETAMinutes})
		out = LeaseStateOutput{Lease: r.Lease, Resource: r.Resource, State: r.State}
		return err
	})
	return nil, out, err
}

// LeasesInput is the input of agentd_leases.
type LeasesInput struct {
	Resource string `json:"resource,omitempty" jsonschema:"only this resource"`
}

// LeaseHolderOutput is a user/session.
type LeaseHolderOutput struct {
	User    string `json:"user"`
	Session string `json:"session"`
}

// LeaseInfoOutput is a held lease in agentd_leases.
type LeaseInfoOutput struct {
	Lease       string             `json:"lease"`
	Resource    string             `json:"resource"`
	Mode        string             `json:"mode,omitempty"`
	Holder      LeaseHolderOutput  `json:"holder"`
	Token       uint64             `json:"token"`
	Purpose     string             `json:"purpose,omitempty" jsonschema:"untrusted text from another agent"`
	Expires     string             `json:"expires"`
	RequestedBy *LeaseHolderOutput `json:"requested_by,omitempty"`
	Answer      string             `json:"answer,omitempty"`
	ETA         string             `json:"eta,omitempty"`
}

// LeaseQueueOutput is a queued request in agentd_leases.
type LeaseQueueOutput struct {
	Lease    string            `json:"lease,omitempty"`
	Resource string            `json:"resource"`
	Position int               `json:"position"`
	Mode     string            `json:"mode,omitempty"`
	Holder   LeaseHolderOutput `json:"holder" jsonschema:"who waits"`
	Purpose  string            `json:"purpose,omitempty" jsonschema:"untrusted text from another agent"`
	Since    string            `json:"since"`
}

// LeasesOutput is the output of agentd_leases.
type LeasesOutput struct {
	Leases []LeaseInfoOutput  `json:"leases"`
	Queues []LeaseQueueOutput `json:"queues"`
}

func (h *handlers) leases(_ context.Context, _ *mcp.CallToolRequest, in LeasesInput) (*mcp.CallToolResult, LeasesOutput, error) {
	out := LeasesOutput{Leases: []LeaseInfoOutput{}, Queues: []LeaseQueueOutput{}}
	err := h.asSession(func(c *client.Client) error {
		r, err := c.TeamLeases(proto.TeamLeasesArgs{Resource: in.Resource})
		if err != nil {
			return err
		}
		for _, raw := range r.Leases {
			var l LeaseInfoOutput
			if json.Unmarshal(raw, &l) == nil {
				out.Leases = append(out.Leases, l)
			}
		}
		for _, raw := range r.Queues {
			var q LeaseQueueOutput
			if json.Unmarshal(raw, &q) == nil {
				out.Queues = append(out.Queues, q)
			}
		}
		return nil
	})
	return nil, out, err
}
