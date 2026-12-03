package client

import "github.com/digiogithub/agentd/internal/proto"

// TeamBoard returns a team's board as the hub shows it to this daemon's
// member (humans only).
func (c *Client) TeamBoard(a proto.TeamBoardArgs) (proto.TeamBoardResult, error) {
	var r proto.TeamBoardResult
	err := c.Call(proto.OpTeamBoard, a, &r)
	return r, err
}
