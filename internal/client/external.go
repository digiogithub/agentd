package client

import "github.com/digiogithub/agentd/internal/proto"

// ExternalRegister registers a process of the caller's (a.Pid: the caller or
// one of its ancestors) as an external session (FeatureExternal).
func (c *Client) ExternalRegister(a proto.ExternalRegisterArgs) (proto.ExternalRegisterResult, error) {
	var r proto.ExternalRegisterResult
	err := c.Call(proto.OpExternalRegister, a, &r)
	return r, err
}

// ExternalUnregister ends an external session (name "" = the caller).
func (c *Client) ExternalUnregister(name string) (proto.ExternalUnregisterResult, error) {
	var r proto.ExternalUnregisterResult
	err := c.Call(proto.OpExternalUnregister, proto.ExternalUnregisterArgs{Name: name}, &r)
	return r, err
}

// ExternalStatus reports the calling external session's status.
func (c *Client) ExternalStatus(status, reason string) (proto.ExternalStatusResult, error) {
	var r proto.ExternalStatusResult
	err := c.Call(proto.OpExternalStatus, proto.ExternalStatusArgs{Status: status, Reason: reason}, &r)
	return r, err
}

// SessionDelivery sets a session's delivery mode (name "" = the caller).
func (c *Client) SessionDelivery(name, delivery string) (proto.SessionDeliveryResult, error) {
	var r proto.SessionDeliveryResult
	err := c.Call(proto.OpSessionDelivery, proto.SessionDeliveryArgs{Name: name, Delivery: delivery}, &r)
	return r, err
}
