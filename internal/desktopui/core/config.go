package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// ConfigGet reads the editable tables of the host daemon's config.toml (op
// config_get) on a fresh connection.
func (b *Backend) ConfigGet(ctx context.Context, hostID string) (proto.ConfigView, error) {
	var out proto.ConfigView
	err := b.withClient(ctx, hostID, func(c *client.Client) error {
		v, err := c.ConfigGet()
		out = v
		return err
	})
	return out, b.configErr(hostID, err)
}

// ConfigSet rewrites the given tables of the host daemon's config.toml (op
// config_set). The running daemon keeps its old settings until ApplyConfig.
func (b *Backend) ConfigSet(ctx context.Context, hostID string, args proto.ConfigSetArgs) (proto.ConfigSetResult, error) {
	var out proto.ConfigSetResult
	err := b.withClient(ctx, hostID, func(c *client.Client) error {
		r, err := c.ConfigSet(args)
		out = r
		return err
	})
	return out, b.configErr(hostID, err)
}

// ApplyConfig reloads the host's daemon in place (op upgrade with its own
// binary): sessions keep running, the new config.toml is read. Relay devices
// are never allowed op upgrade: ErrNeedsSSH.
func (b *Backend) ApplyConfig(ctx context.Context, hostID string) error {
	if _, relay := b.relayHost(hostID); relay {
		return backend.ErrNeedsSSH
	}
	return b.withClient(ctx, hostID, func(c *client.Client) error {
		_, err := c.Upgrade("")
		return err
	})
}

// configErr maps the answer of a daemon without the config ops onto
// backend.ErrConfigUnsupported: "unknown op" on the socket, forbidden over
// the relay (the gate denies ops it does not know; CapConfig already hid
// the page from devices without the scope).
func (b *Backend) configErr(hostID string, err error) error {
	if err == nil {
		return nil
	}
	code := client.ErrorCode(err)
	if code == proto.CodeInvalid && strings.Contains(err.Error(), "unknown op") {
		return fmt.Errorf("%w (%v)", backend.ErrConfigUnsupported, err)
	}
	if _, relay := b.relayHost(hostID); relay && code == proto.CodeForbidden && strings.Contains(err.Error(), "not allowed over the relay") {
		return fmt.Errorf("%w (%v)", backend.ErrConfigUnsupported, err)
	}
	return err
}
