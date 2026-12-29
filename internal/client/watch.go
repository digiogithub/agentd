package client

import (
	"bufio"
	"net"

	"github.com/digiogithub/agentd/internal/proto"
)

// Watch calls op watch (sources and subscriptions of agentd-watch).
func (c *Client) Watch(a proto.WatchArgs) (proto.WatchResult, error) {
	var r proto.WatchResult
	err := c.Call(proto.OpWatch, a, &r)
	return r, err
}

// WatchLink upgrades the connection to the agentd-watch link (used by that
// service only). The client must not be used afterwards; the caller owns the
// connection and reads through the returned reader.
func (c *Client) WatchLink() (net.Conn, *bufio.Reader, error) {
	if err := c.Call(proto.OpWatchLink, nil, nil); err != nil {
		return nil, nil, err
	}
	return c.conn, c.codec.Reader(), nil
}
