package client

import (
	"encoding/json"

	"github.com/digiogithub/agentd/internal/proto"
)

// TeamAsk opens a cross ask from the calling joined session.
func (c *Client) TeamAsk(a proto.TeamAskArgs) (proto.TeamAskResult, error) {
	var r proto.TeamAskResult
	err := c.Call(proto.OpTeamAsk, a, &r)
	return r, err
}

// TeamAsks lists team asks by role (the hub's AskInfo objects, raw).
func (c *Client) TeamAsks(a proto.TeamAsksArgs) (proto.TeamAsksResult, error) {
	var r proto.TeamAsksResult
	err := c.Call(proto.OpTeamAsks, a, &r)
	return r, err
}

// TeamAskAnswer sends a reviewer's app-signed review (a team.SignedReview).
func (c *Client) TeamAskAnswer(teamName, ask string, review any, text string) (proto.TeamAskStateResult, error) {
	raw, err := json.Marshal(review)
	if err != nil {
		return proto.TeamAskStateResult{}, err
	}
	var r proto.TeamAskStateResult
	err = c.Call(proto.OpTeamAskAnswer, proto.TeamAskAnswerArgs{Team: teamName, Ask: ask, Review: raw, Text: text}, &r)
	return r, err
}

// TeamAskConfirm sends the owner's app-signed confirmation or pre-approval
// (a team.SignedConfirm).
func (c *Client) TeamAskConfirm(teamName, ask string, confirm any, text string) (proto.TeamAskStateResult, error) {
	raw, err := json.Marshal(confirm)
	if err != nil {
		return proto.TeamAskStateResult{}, err
	}
	var r proto.TeamAskStateResult
	err = c.Call(proto.OpTeamAskConfirm, proto.TeamAskConfirmArgs{Team: teamName, Ask: ask, Confirm: raw, Text: text}, &r)
	return r, err
}

// TeamAskForward re-opens an ask to another reviewer.
func (c *Client) TeamAskForward(a proto.TeamAskForwardArgs) (proto.TeamAskResult, error) {
	var r proto.TeamAskResult
	err := c.Call(proto.OpTeamAskForward, a, &r)
	return r, err
}
