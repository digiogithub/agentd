package client

import "github.com/digiogithub/agentd/internal/proto"

// TeamMessageAssign assigns the team message id of the caller's human mailbox
// to the running session name (joining it to the team and channels when
// needed). channels are used when the session is not joined yet.
func (c *Client) TeamMessageAssign(id int64, name string, channels []string) (proto.TeamMessageAssignResult, error) {
	var r proto.TeamMessageAssignResult
	err := c.Call(proto.OpTeamMessageAssign, proto.TeamMessageAssignArgs{ID: id, Name: name, Channels: channels}, &r)
	return r, err
}

// TeamMessageDismiss marks the team message id read without assigning it.
func (c *Client) TeamMessageDismiss(id int64) (proto.TeamMessageDismissResult, error) {
	var r proto.TeamMessageDismissResult
	err := c.Call(proto.OpTeamMessageDismiss, proto.TeamMessageDismissArgs{ID: id}, &r)
	return r, err
}
