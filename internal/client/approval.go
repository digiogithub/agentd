package client

import "github.com/digiogithub/agentd/internal/proto"

// ApprovalSubmit creates a typed approval request (sessions only) and waits
// up to a.WaitMs for it to close.
func (c *Client) ApprovalSubmit(a proto.ApprovalSubmitArgs) (proto.Approval, error) {
	var r proto.Approval
	err := c.Call(proto.OpApprovalSubmit, a, &r)
	return r, err
}

// ApprovalWait long-polls an approval (waitMs 0 = get).
func (c *Client) ApprovalWait(id string, waitMs int) (proto.Approval, error) {
	var r proto.Approval
	err := c.Call(proto.OpApprovalWait, proto.ApprovalWaitArgs{ID: id, WaitMs: waitMs}, &r)
	return r, err
}

// ApprovalCancel withdraws a pending approval.
func (c *Client) ApprovalCancel(id string) (proto.Approval, error) {
	var r proto.Approval
	err := c.Call(proto.OpApprovalCancel, proto.ApprovalIDArgs{ID: id}, &r)
	return r, err
}

// Approvals lists approvals with their envelopes (humans and owner devices).
func (c *Client) Approvals(a proto.ApprovalsArgs) (proto.ApprovalsResult, error) {
	var r proto.ApprovalsResult
	err := c.Call(proto.OpApprovals, a, &r)
	return r, err
}

// ApprovalAnswer delivers a response to a pending approval.
func (c *Client) ApprovalAnswer(id, response string) (proto.Approval, error) {
	var r proto.Approval
	err := c.Call(proto.OpApprovalAnswer, proto.ApprovalAnswerArgs{ID: id, Response: response}, &r)
	return r, err
}
