package team

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/digiogithub/agentd/internal/relaywire"
)

// InviteHost is the host part of team invite links: agentd://team?...
const InviteHost = "team"

var genesisRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Invite is the content of a team invite link. It reaches the hub like a relay
// invite (relay URL, hub route, pinned hub X25519 key, one-time code used as
// the Noise psk) and names the team. Genesis is the hex SHA-256 of the genesis
// roster statement; it is empty only in the bootstrap invite printed by
// `agentd-hub init`, before any roster exists.
type Invite struct {
	RelayURL string
	Route    string
	HubKey   []byte // hub X25519 public key (32 bytes)
	ID       string // invite id, 16 lowercase hex (not secret)
	Code     []byte // 32-byte one-time code (secret)
	Team     string
	Genesis  string
}

// Bootstrap reports whether the invite creates the team (no genesis yet).
func (inv Invite) Bootstrap() bool { return inv.Genesis == "" }

// String renders `agentd://team?v=1&u=…&r=…&k=…&i=…&c=…&t=…&g=…` (g omitted
// for the bootstrap invite).
func (inv Invite) String() string {
	vals := map[string]string{
		"v": "1",
		"u": inv.RelayURL,
		"r": inv.Route,
		"k": EncodeB64(inv.HubKey),
		"i": inv.ID,
		"c": EncodeB64(inv.Code),
		"t": inv.Team,
		"g": inv.Genesis,
	}
	var b strings.Builder
	b.WriteString(relaywire.InviteScheme + "://" + InviteHost + "?")
	first := true
	for _, key := range []string{"v", "u", "r", "k", "i", "c", "t", "g"} {
		v := vals[key]
		if v == "" {
			continue
		}
		if !first {
			b.WriteByte('&')
		}
		first = false
		b.WriteString(key + "=" + url.QueryEscape(v))
	}
	return b.String()
}

// ParseInvite parses and validates a team invite link.
func ParseInvite(s string) (Invite, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return Invite{}, fmt.Errorf("team invite: %w", err)
	}
	if u.Scheme != relaywire.InviteScheme || u.Host != InviteHost {
		return Invite{}, errors.New("team invite: not an agentd team link")
	}
	q := u.Query()
	if q.Get("v") != "1" {
		return Invite{}, errors.New("team invite: unsupported version")
	}
	inv := Invite{RelayURL: q.Get("u"), Route: q.Get("r"), ID: q.Get("i"), Team: q.Get("t"), Genesis: q.Get("g")}
	if err := relaywire.CheckRelayURL(inv.RelayURL); err != nil {
		return Invite{}, err
	}
	if !relaywire.ValidRoute(inv.Route) {
		return Invite{}, errors.New("team invite: bad route")
	}
	if inv.HubKey, err = DecodeB64(q.Get("k")); err != nil || len(inv.HubKey) != 32 {
		return Invite{}, errors.New("team invite: bad hub key")
	}
	if inv.Code, err = DecodeB64(q.Get("c")); err != nil || len(inv.Code) != 32 {
		return Invite{}, errors.New("team invite: bad code")
	}
	if !relaywire.ValidInviteID(inv.ID) {
		return Invite{}, errors.New("team invite: bad invite id")
	}
	if !ValidName(inv.Team) {
		return Invite{}, errors.New("team invite: bad team name")
	}
	if inv.Genesis != "" && !genesisRE.MatchString(inv.Genesis) {
		return Invite{}, errors.New("team invite: bad genesis hash")
	}
	return inv, nil
}

// Pairing messages exchanged after the Noise IKpsk2 handshake of a team invite
// (relaywire.Hello mode "pair", Invite = the invite id, Name = the requested
// user, Platform = "agentd-daemon"). The daemon sends one PairJoin; the hub
// answers one PairReply and closes. A pending member then connects with mode
// "connect" (restricted ops until an admin-signed roster lists it).
type PairJoin struct {
	T         string `json:"t"` // "join"
	User      string `json:"user"`
	Display   string `json:"display,omitempty"`
	HostLabel string `json:"host_label,omitempty"`
}

// PairReply answers a PairJoin: T is "pending" (recorded, waiting for an admin
// roster update) or "denied" (Error says why).
type PairReply struct {
	T     string `json:"t"`
	Team  string `json:"team,omitempty"`
	Role  string `json:"role,omitempty"`
	Error string `json:"error,omitempty"`
}
