package client

import (
	"encoding/json"

	"github.com/digiogithub/agentd/internal/proto"
)

// TeamLeaseAcquire acquires a team resource for the calling joined session
// (Wait > 0 waits that many seconds for a queued request).
func (c *Client) TeamLeaseAcquire(a proto.TeamLeaseAcquireArgs) (proto.TeamLease, error) {
	var r proto.TeamLease
	err := c.Call(proto.OpTeamLeaseAcquire, a, &r)
	return r, err
}

// TeamLeaseAcquireAll acquires every resource or none.
func (c *Client) TeamLeaseAcquireAll(a proto.TeamLeaseAcquireAllArgs) (proto.TeamLeaseAllResult, error) {
	var r proto.TeamLeaseAllResult
	err := c.Call(proto.OpTeamLeaseAcquireAll, a, &r)
	return r, err
}

// TeamLeaseRenew extends a held lease of the calling session.
func (c *Client) TeamLeaseRenew(a proto.TeamLeaseRefArgs) (proto.TeamLease, error) {
	var r proto.TeamLease
	err := c.Call(proto.OpTeamLeaseRenew, a, &r)
	return r, err
}

// TeamLeaseRelease releases a held lease (or cancels a queued request).
func (c *Client) TeamLeaseRelease(a proto.TeamLeaseRefArgs) (proto.TeamLeaseStateResult, error) {
	var r proto.TeamLeaseStateResult
	err := c.Call(proto.OpTeamLeaseRelease, a, &r)
	return r, err
}

// TeamLeaseRespond answers a request to give a held lease up.
func (c *Client) TeamLeaseRespond(a proto.TeamLeaseRespondArgs) (proto.TeamLeaseStateResult, error) {
	var r proto.TeamLeaseStateResult
	err := c.Call(proto.OpTeamLeaseRespond, a, &r)
	return r, err
}

// TeamLeases lists held leases and queues (the hub's objects, raw).
func (c *Client) TeamLeases(a proto.TeamLeasesArgs) (proto.TeamLeasesResult, error) {
	var r proto.TeamLeasesResult
	err := c.Call(proto.OpTeamLeases, a, &r)
	return r, err
}

// TeamLeaseForce force-releases a lease with an app-signed force_release
// statement (a team.SignedForceRelease).
func (c *Client) TeamLeaseForce(teamName string, release any) (proto.TeamLeaseStateResult, error) {
	raw, err := json.Marshal(release)
	if err != nil {
		return proto.TeamLeaseStateResult{}, err
	}
	var r proto.TeamLeaseStateResult
	err = c.Call(proto.OpTeamLeaseForce, proto.TeamLeaseForceArgs{Team: teamName, Statement: raw}, &r)
	return r, err
}
