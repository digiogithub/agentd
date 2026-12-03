package client

import (
	"encoding/json"

	"github.com/digiogithub/agentd/internal/proto"
)

// TeamGroups returns the daemon's fold of a team's groups and this daemon's
// user's part (teamName "" = the only linked team; humans only).
func (c *Client) TeamGroups(teamName string) (proto.TeamGroupsResult, error) {
	var r proto.TeamGroupsResult
	err := c.Call(proto.OpTeamGroups, proto.TeamGroupsArgs{Team: teamName}, &r)
	return r, err
}

// TeamGroupStatement sends an app-signed group statement (a
// team.SignedGroupStatement or proto.TeamGroupStatement); the daemon checks
// it against its own fold before forwarding it to the hub.
func (c *Client) TeamGroupStatement(teamName string, statement any) (proto.TeamGroupStatementResult, error) {
	raw, err := json.Marshal(statement)
	if err != nil {
		return proto.TeamGroupStatementResult{}, err
	}
	var r proto.TeamGroupStatementResult
	err = c.Call(proto.OpTeamGroupStatement, proto.TeamGroupStatementArgs{Team: teamName, Statement: raw}, &r)
	return r, err
}

// TeamGroupLedger returns the hub's raw ledger entries after afterLSeq (at
// most 1000; More = ask again from the last lseq).
func (c *Client) TeamGroupLedger(teamName string, afterLSeq uint64) (proto.TeamGroupLedgerResult, error) {
	var r proto.TeamGroupLedgerResult
	err := c.Call(proto.OpTeamGroupLedger, proto.TeamGroupLedgerArgs{Team: teamName, AfterLSeq: afterLSeq}, &r)
	return r, err
}
