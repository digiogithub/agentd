package config

import (
	"fmt"
	"net"
	"strconv"
)

// WatchConfig is the [watch] table, read by the agentd-watch service.
type WatchConfig struct {
	// Webhook is the loopback address that receives webhooks, e.g.
	// "127.0.0.1:7479"; empty (default) = off. It speaks plain HTTP, so a
	// sender on another machine goes through a TLS reverse proxy or a tunnel.
	Webhook string `toml:"webhook"`
}

func (w WatchConfig) validate() error {
	if w.Webhook == "" {
		return nil
	}
	h, p, err := net.SplitHostPort(w.Webhook)
	if err == nil {
		_, err = strconv.ParseUint(p, 10, 16)
	}
	if err != nil {
		return fmt.Errorf("config: [watch] webhook: %q is not HOST:PORT", w.Webhook)
	}
	if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return fmt.Errorf("config: [watch] webhook: %q must be a loopback address (it is plain HTTP; put a TLS proxy in front)", w.Webhook)
	}
	return nil
}
