package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Relay scopes, weakest first (design docs/design/relay-transport.md §5).
const (
	RelayScopeView    = "view"
	RelayScopeOperate = "operate"
	RelayScopeAdmin   = "admin"
)

// RelayScopeRank orders scopes (0 = unknown).
func RelayScopeRank(s string) int {
	switch s {
	case RelayScopeView:
		return 1
	case RelayScopeOperate:
		return 2
	case RelayScopeAdmin:
		return 3
	}
	return 0
}

// RelayConfig is the [relay] table: the daemon's outbound link to an
// agentd-relay, through which paired devices (agentd-desktop, agentd-app)
// reach it without SSH.
type RelayConfig struct {
	// Enabled (default false) starts the link when URL is set.
	Enabled bool `toml:"enabled"`
	// URL is the relay base URL (https://… or wss://…; http/ws only on loopback).
	URL string `toml:"url"`
	// Label is the host name offered to clients (default: hostname).
	Label string `toml:"label"`
	// JoinToken admits the host on the relay. JoinTokenEnv names an
	// environment variable holding it instead (wins when set).
	JoinToken    string `toml:"join_token"`
	JoinTokenEnv string `toml:"join_token_env"`
	// JoinTokenFile is a file holding the token ("~/" expanded; absolute),
	// read when the link starts, so a token put there takes effect with
	// `agentd daemon upgrade` (no restart, sessions keep running). It must be
	// a regular file owned by the user with no group/other bits. Precedence:
	// join_token_env (when set in the environment) > join_token_file >
	// join_token.
	JoinTokenFile string `toml:"join_token_file"`
	// MaxScope caps what any invite may grant (default "operate").
	MaxScope string `toml:"max_scope"`
	// MaxDevices caps paired devices (default 16).
	MaxDevices int `toml:"max_devices"`
}

// Relay defaults.
const (
	DefaultRelayMaxDevices = 16
)

// ScopeCap returns MaxScope or the default.
func (r RelayConfig) ScopeCap() string {
	if r.MaxScope == "" {
		return RelayScopeOperate
	}
	return r.MaxScope
}

// Devices returns MaxDevices or the default.
func (r RelayConfig) Devices() int {
	if r.MaxDevices <= 0 {
		return DefaultRelayMaxDevices
	}
	return r.MaxDevices
}

// HostLabel returns Label or the hostname.
func (r RelayConfig) HostLabel() string {
	if l := strings.TrimSpace(r.Label); l != "" {
		return l
	}
	h, _ := os.Hostname()
	if h == "" {
		return "host"
	}
	return h
}

// Token resolves the join token (see ResolveToken), ignoring a token file
// that cannot be used.
func (r RelayConfig) Token(getenv func(string) string) string {
	tok, _ := r.ResolveToken(getenv)
	return tok
}

// maxTokenFile bounds a join token file.
const maxTokenFile = 4096

// ResolveToken resolves the join token: JoinTokenEnv when that variable is
// set, else the content of JoinTokenFile (trimmed), else JoinToken. A token
// file that cannot be used (missing, not a regular file, not owned by the
// user, readable by group/other, empty) is an error; the token is then
// JoinToken (possibly empty) so the caller can log the error and go on.
func (r RelayConfig) ResolveToken(getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if r.JoinTokenEnv != "" {
		if v := getenv(r.JoinTokenEnv); v != "" {
			return v, nil
		}
	}
	if r.JoinTokenFile != "" {
		v, err := readTokenFile(r.JoinTokenFile)
		if err != nil {
			return r.JoinToken, fmt.Errorf("relay.join_token_file: %w", err)
		}
		return v, nil
	}
	return r.JoinToken, nil
}

func expandHomePath(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, strings.TrimPrefix(p, "~")), nil
	}
	return p, nil
}

func readTokenFile(path string) (string, error) {
	p, err := expandHomePath(path)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q must be absolute (or start with ~/)", path)
	}
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat() // the opened file: no race between check and read
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", p)
	}
	if uid, ok := ownerUID(fi); ok && uid != os.Getuid() {
		return "", fmt.Errorf("%s is not owned by the current user", p)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s is accessible by group or others (mode %04o); chmod 600 it", p, fi.Mode().Perm())
	}
	if fi.Size() > maxTokenFile {
		return "", fmt.Errorf("%s is larger than %d bytes", p, maxTokenFile)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxTokenFile))
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	if v == "" {
		return "", fmt.Errorf("%s is empty", p)
	}
	return v, nil
}

func (r RelayConfig) validate() error {
	if r.MaxScope != "" && RelayScopeRank(r.MaxScope) == 0 {
		return fmt.Errorf("relay.max_scope: %q is not view, operate or admin", r.MaxScope)
	}
	if f := r.JoinTokenFile; f != "" && !filepath.IsAbs(f) && f != "~" && !strings.HasPrefix(f, "~/") {
		return fmt.Errorf("relay.join_token_file: %q must be absolute (or start with ~/)", f)
	}
	if len(r.Label) > 64 {
		return errors.New("relay.label: at most 64 characters")
	}
	if r.URL == "" {
		if r.Enabled {
			return errors.New("relay.enabled needs relay.url")
		}
		return nil
	}
	u, err := url.Parse(r.URL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("relay.url: invalid %q", r.URL)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("relay.url: must not carry credentials, query or fragment")
	}
	switch u.Scheme {
	case "https", "wss":
	case "http", "ws":
		h := u.Hostname()
		ip := net.ParseIP(h)
		if h != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return errors.New("relay.url: plain http/ws is only allowed on loopback")
		}
	default:
		return fmt.Errorf("relay.url: scheme must be https or wss")
	}
	return nil
}
