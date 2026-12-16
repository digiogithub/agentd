package client

import "github.com/digiogithub/agentd/internal/proto"

// TeamBoard returns a team's board as the hub shows it to this daemon's
// member (humans only).
func (c *Client) TeamBoard(a proto.TeamBoardArgs) (proto.TeamBoardResult, error) {
	var r proto.TeamBoardResult
	err := c.Call(proto.OpTeamBoard, a, &r)
	return r, err
}

// TeamAgents lists the agents (joined sessions) of a team the caller may see
// (a session caller gets its own team; team may be empty).
func (c *Client) TeamAgents(teamName string) (proto.TeamAgentsResult, error) {
	var r proto.TeamAgentsResult
	err := c.Call(proto.OpTeamAgents, proto.TeamAgentsArgs{Team: teamName}, &r)
	return r, err
}
