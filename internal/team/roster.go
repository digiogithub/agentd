package team

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Member roles.
const (
	RoleAdmin    = "admin"
	RoleMember   = "member"
	RoleObserver = "observer"
	RoleGuest    = "guest"
)

// Policy values.
const (
	AskOutboundDirect     = "direct"
	AskOutboundOwnerFirst = "owner_first"
)

// Resource modes ("shared:<n>" is ModeSharedPrefix + a count).
const (
	ModeExclusive    = "exclusive"
	ModeRW           = "rw"
	ModeSharedPrefix = "shared:"
)

// Roster limits.
const (
	MaxRosterBytes   = 1 << 20
	MaxMembers       = 256
	MaxDevices       = 16 // per member
	MaxHosts         = 16 // per member
	MaxChannels      = 256
	MaxResources     = 256
	MaxAreas         = 64 // per member
	MaxSharedHolders = 1000
	MaxPolicyMsg     = 1 << 20
)

// Roster errors. Chain errors are distinct so callers can log forks apart
// from stale pushes.
var (
	ErrBadRoster    = errors.New("team: bad roster")
	ErrBodyMismatch = errors.New("team: roster body does not match the statement")
	ErrNotAdmin     = errors.New("team: roster not signed by an admin device")
	ErrGenesis      = errors.New("team: roster is not the expected genesis")
	ErrRosterOlder  = errors.New("team: roster version is older than the head")
	ErrRosterEqual  = errors.New("team: roster version is already the head")
	ErrRosterFork   = errors.New("team: roster forks the chain")
	ErrRosterGap    = errors.New("team: roster version skips the next one")
)

// Host is a member daemon: its X25519 relay host key (B64) and a label.
type Host struct {
	Key   string `json:"key"`
	Label string `json:"label,omitempty"`
}

// Device is an app's ES256 key.
type Device struct {
	KID  string `json:"kid"`
	Pub  string `json:"pub"` // B64 of the SPKI DER
	Name string `json:"name,omitempty"`
	HW   bool   `json:"hw"`
	// Level is informative: strongbox | tee | se | software (or empty).
	Level string `json:"level,omitempty"`
	Admin bool   `json:"admin"`
}

// Device key storage levels (informative, as reported by the app).
const (
	LevelStrongBox = "strongbox"
	LevelTEE       = "tee"
	LevelSE        = "se"
	LevelSoftware  = "software"
)

// Member is one person of the team.
type Member struct {
	User    string   `json:"user"`
	Display string   `json:"display,omitempty"`
	Role    string   `json:"role"`
	Expires string   `json:"expires,omitempty"` // RFC 3339 UTC or ""
	Hosts   []Host   `json:"hosts,omitempty"`
	Devices []Device `json:"devices,omitempty"`
	Areas   []string `json:"areas,omitempty"`
	// Since is the roster version that (re)added the member (0 = unset):
	// group ledger statements of this user with a lower roster version are
	// invalid, so statements made before a removal cannot be replayed after
	// a re-add (design §18.4). Apps set it to N+1 whenever they add a member.
	Since uint64 `json:"since,omitempty"`
}

// Channel is a team channel; member lists hold users or "*".
type Channel struct {
	Name      string   `json:"name"`
	Members   []string `json:"members,omitempty"`
	Post      []string `json:"post,omitempty"`
	Observers []string `json:"observers,omitempty"`
	Frozen    bool     `json:"frozen,omitempty"`
	// Group makes the channel a group channel (design §18.6): only effective
	// members of that group read or post, and the lists above apply among
	// them ("*" = every group member). Empty = a team-wide channel.
	Group string `json:"group,omitempty"`
}

// Group is a roster-declared group (design §18.2). Owners and Members are
// the admin-managed baseline: they cannot leave through the ledger. Owners
// are members too.
type Group struct {
	Name    string   `json:"name"`
	Display string   `json:"display,omitempty"`
	Owners  []string `json:"owners,omitempty"`
	Members []string `json:"members,omitempty"`
	Join    string   `json:"join,omitempty"` // open (default) | approval | closed
}

// EffectiveJoin is the group's join mode or the default (open).
func (g *Group) EffectiveJoin() string {
	if g.Join == "" {
		return JoinOpen
	}
	return g.Join
}

// Resource is a shared resource agents lease.
type Resource struct {
	ID               string   `json:"id"`
	Kind             string   `json:"kind,omitempty"`
	Mode             string   `json:"mode"`
	MaxLease         string   `json:"max_lease"`
	Stewards         []string `json:"stewards,omitempty"`
	RequiresApproval bool     `json:"requires_approval,omitempty"`
}

// Policy is the team policy. Empty fields take the defaults (Effective*).
type Policy struct {
	AskOutbound        string `json:"ask_outbound,omitempty"`
	AskTTL             string `json:"ask_ttl,omitempty"`
	ApprovalsRequireHW bool   `json:"approvals_require_hw,omitempty"`
	Retention          string `json:"retention,omitempty"`
	MaxMsgBytes        int    `json:"max_msg_bytes,omitempty"`
	// GroupsCreate says who may create groups through the ledger: members
	// (default: admins and members) or admins.
	GroupsCreate string `json:"groups_create,omitempty"`
}

// RosterBody is the parsed roster body (design §6).
type RosterBody struct {
	Team      string     `json:"team"`
	Version   uint64     `json:"version"`
	Name      string     `json:"name,omitempty"`
	Members   []Member   `json:"members"`
	Channels  []Channel  `json:"channels,omitempty"`
	Resources []Resource `json:"resources,omitempty"`
	Groups    []Group    `json:"groups,omitempty"`
	Policy    Policy     `json:"policy"`
}

// Roster is one verified roster version: the signed statement, the body bytes
// exactly as received (what the statement's body hash covers) and the parsed body.
type Roster struct {
	Statement SignedRoster
	Raw       []byte
	Body      RosterBody
}

// Hash is the hex SHA-256 of the roster statement (the next version's prev;
// for version 1 the team's genesis hash).
func (r *Roster) Hash() string {
	h, _ := StatementHash(r.Statement.RosterStatement)
	return h
}

// ParseRosterBody parses and validates roster body bytes. Unknown fields are
// ignored (forward compatibility); trailing data is refused.
func ParseRosterBody(raw []byte) (RosterBody, error) {
	var b RosterBody
	if len(raw) > MaxRosterBytes {
		return b, fmt.Errorf("%w: body larger than %d bytes", ErrBadRoster, MaxRosterBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("%w: %v", ErrBadRoster, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return b, fmt.Errorf("%w: trailing data after the body", ErrBadRoster)
	}
	if err := b.Validate(); err != nil {
		return b, err
	}
	return b, nil
}

func rosterErr(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrBadRoster}, args...)...)
}

// Validate checks names, uniqueness, keys, references and durations.
func (b *RosterBody) Validate() error {
	if !ValidName(b.Team) {
		return rosterErr("team %q", b.Team)
	}
	if b.Version < 1 {
		return rosterErr("version must be >= 1")
	}
	if len(b.Members) == 0 || len(b.Members) > MaxMembers {
		return rosterErr("%d members (1..%d)", len(b.Members), MaxMembers)
	}
	users := map[string]bool{}
	kids := map[string]bool{}
	hostKeys := map[string]bool{}
	admins := 0
	for i := range b.Members {
		m := &b.Members[i]
		if !ValidUser(m.User) {
			return rosterErr("user %q", m.User)
		}
		if users[m.User] {
			return rosterErr("duplicate user %q", m.User)
		}
		users[m.User] = true
		switch m.Role {
		case RoleAdmin, RoleMember, RoleObserver, RoleGuest:
		default:
			return rosterErr("user %s: role %q", m.User, m.Role)
		}
		if strings.ContainsAny(m.Display, "\x00\n\r") || len(m.Display) > 128 {
			return rosterErr("user %s: display name", m.User)
		}
		if m.Expires != "" {
			if _, err := ParseTime(m.Expires); err != nil {
				return rosterErr("user %s: expires: %v", m.User, err)
			}
		}
		if len(m.Hosts) > MaxHosts || len(m.Devices) > MaxDevices || len(m.Areas) > MaxAreas {
			return rosterErr("user %s: too many hosts, devices or areas", m.User)
		}
		for _, h := range m.Hosts {
			k, err := DecodeB64(h.Key)
			if err != nil || len(k) != 32 {
				return rosterErr("user %s: host key %q is not a B64 X25519 key", m.User, h.Key)
			}
			if hostKeys[h.Key] {
				return rosterErr("duplicate host key %q", h.Key)
			}
			hostKeys[h.Key] = true
		}
		for _, d := range m.Devices {
			spki, err := DecodeB64(d.Pub)
			if err != nil {
				return rosterErr("user %s: device %s: pub is not B64", m.User, d.KID)
			}
			if _, err := ParsePublicKey(spki); err != nil {
				return rosterErr("user %s: device %s: %v", m.User, d.KID, err)
			}
			if KeyID(spki) != d.KID {
				return rosterErr("user %s: device kid %q does not match its key", m.User, d.KID)
			}
			switch d.Level {
			case "", LevelStrongBox, LevelTEE, LevelSE, LevelSoftware:
			default:
				return rosterErr("user %s: device %s: level %q", m.User, d.KID, d.Level)
			}
			if kids[d.KID] {
				return rosterErr("duplicate device %q", d.KID)
			}
			kids[d.KID] = true
			if d.Admin {
				if m.Role != RoleAdmin {
					return rosterErr("user %s: admin device of a %s", m.User, m.Role)
				}
				admins++
			}
		}
		for _, a := range m.Areas {
			if !ValidAreaPattern(a) {
				return rosterErr("user %s: area %q", m.User, a)
			}
		}
		if m.Since > b.Version {
			return rosterErr("user %s: since %d is after version %d", m.User, m.Since, b.Version)
		}
	}
	if admins == 0 {
		return rosterErr("no admin device")
	}
	refs := func(what string, list []string) error {
		for _, u := range list {
			if u != "*" && !users[u] {
				return rosterErr("%s: unknown user %q", what, u)
			}
		}
		return nil
	}
	if len(b.Channels) > MaxChannels || len(b.Resources) > MaxResources {
		return rosterErr("too many channels or resources")
	}
	if len(b.Groups) > MaxGroups {
		return rosterErr("%d groups (at most %d)", len(b.Groups), MaxGroups)
	}
	groups := map[string]bool{}
	for _, g := range b.Groups {
		if !ValidName(g.Name) {
			return rosterErr("group %q", g.Name)
		}
		if groups[g.Name] {
			return rosterErr("duplicate group %q", g.Name)
		}
		groups[g.Name] = true
		if !ValidGroupDisplay(g.Display) {
			return rosterErr("group %s: display name", g.Name)
		}
		if g.Join != "" && !ValidJoinMode(g.Join) {
			return rosterErr("group %s: join %q", g.Name, g.Join)
		}
		for what, list := range map[string][]string{"owners": g.Owners, "members": g.Members} {
			seen := map[string]bool{}
			for _, u := range list {
				if !users[u] {
					return rosterErr("group %s %s: unknown user %q", g.Name, what, u)
				}
				if seen[u] {
					return rosterErr("group %s %s: duplicate user %q", g.Name, what, u)
				}
				seen[u] = true
			}
		}
	}
	chans := map[string]bool{}
	for _, c := range b.Channels {
		if !ValidName(c.Name) {
			return rosterErr("channel %q", c.Name)
		}
		if chans[c.Name] {
			return rosterErr("duplicate channel %q", c.Name)
		}
		chans[c.Name] = true
		if c.Group != "" && !ValidName(c.Group) {
			return rosterErr("channel %s: group %q", c.Name, c.Group)
		}
		if groups[c.Name] && c.Group != c.Name {
			return rosterErr("channel %s has a group's name but is not that group's channel", c.Name)
		}
		for _, l := range [][]string{c.Members, c.Post, c.Observers} {
			if err := refs("channel "+c.Name, l); err != nil {
				return err
			}
		}
	}
	res := map[string]bool{}
	for _, r := range b.Resources {
		if !ValidName(r.ID) {
			return rosterErr("resource %q", r.ID)
		}
		if res[r.ID] {
			return rosterErr("duplicate resource %q", r.ID)
		}
		res[r.ID] = true
		if strings.ContainsAny(r.Kind, "\x00\n\r") || len(r.Kind) > 64 {
			return rosterErr("resource %s: kind", r.ID)
		}
		if _, err := ParseMode(r.Mode); err != nil {
			return rosterErr("resource %s: %v", r.ID, err)
		}
		if d, err := ParseDuration(r.MaxLease); err != nil || d <= 0 {
			return rosterErr("resource %s: max_lease %q", r.ID, r.MaxLease)
		}
		for _, s := range r.Stewards {
			if !users[s] {
				return rosterErr("resource %s: unknown steward %q", r.ID, s)
			}
		}
	}
	p := b.Policy
	switch p.AskOutbound {
	case "", AskOutboundDirect, AskOutboundOwnerFirst:
	default:
		return rosterErr("policy ask_outbound %q", p.AskOutbound)
	}
	for k, v := range map[string]string{"ask_ttl": p.AskTTL, "retention": p.Retention} {
		if v == "" {
			continue
		}
		if d, err := ParseDuration(v); err != nil || d <= 0 {
			return rosterErr("policy %s %q", k, v)
		}
	}
	if p.MaxMsgBytes < 0 || p.MaxMsgBytes > MaxPolicyMsg {
		return rosterErr("policy max_msg_bytes %d", p.MaxMsgBytes)
	}
	switch p.GroupsCreate {
	case "", GroupsCreateMembers, GroupsCreateAdmins:
	default:
		return rosterErr("policy groups_create %q", p.GroupsCreate)
	}
	return nil
}

// EffectiveAskOutbound is the policy's ask_outbound or the default.
func (p Policy) EffectiveAskOutbound() string {
	if p.AskOutbound == "" {
		return AskOutboundDirect
	}
	return p.AskOutbound
}

// EffectiveGroupsCreate is the policy's groups_create or the default (members).
func (p Policy) EffectiveGroupsCreate() string {
	if p.GroupsCreate == "" {
		return GroupsCreateMembers
	}
	return p.GroupsCreate
}

// GroupByName returns the roster-declared group with that name.
func (b *RosterBody) GroupByName(name string) (*Group, bool) {
	for i := range b.Groups {
		if b.Groups[i].Name == name {
			return &b.Groups[i], true
		}
	}
	return nil, false
}

// EffectiveAskTTL is the policy's ask_ttl or DefaultAskTTL.
func (p Policy) EffectiveAskTTL() time.Duration {
	if d, err := ParseDuration(p.AskTTL); err == nil && d > 0 {
		return d
	}
	return DefaultAskTTL
}

// EffectiveRetention is the policy's retention or DefaultRetention.
func (p Policy) EffectiveRetention() time.Duration {
	if d, err := ParseDuration(p.Retention); err == nil && d > 0 {
		return d
	}
	return DefaultRetention
}

// EffectiveMaxMsgBytes is the policy's max_msg_bytes or MaxMsgBytes.
func (p Policy) EffectiveMaxMsgBytes() int {
	if p.MaxMsgBytes > 0 {
		return p.MaxMsgBytes
	}
	return MaxMsgBytes
}

var durDaysRE = regexp.MustCompile(`^([0-9]+)d(.*)$`)

// ParseDuration parses a Go duration with an optional leading whole-days part
// ("90m", "2h", "30d", "1d12h").
func ParseDuration(s string) (time.Duration, error) {
	if s == "" {
		return 0, errors.New("team: empty duration")
	}
	var days time.Duration
	if m := durDaysRE.FindStringSubmatch(s); m != nil {
		n, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil || n > 3650 {
			return 0, fmt.Errorf("team: duration %q", s)
		}
		days = time.Duration(n) * 24 * time.Hour
		if s = m[2]; s == "" {
			return days, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("team: duration %q", s)
	}
	return days + d, nil
}

// LeaseMode is a parsed resource mode.
type LeaseMode struct {
	Kind   string // ModeExclusive, "shared" or ModeRW
	Shared int    // holders for "shared"
}

// ParseMode parses a resource mode: exclusive, shared:<n> or rw.
func ParseMode(s string) (LeaseMode, error) {
	switch s {
	case ModeExclusive, ModeRW:
		return LeaseMode{Kind: s}, nil
	}
	if n, ok := strings.CutPrefix(s, ModeSharedPrefix); ok {
		v, err := strconv.Atoi(n)
		if err == nil && v >= 1 && v <= MaxSharedHolders && strconv.Itoa(v) == n {
			return LeaseMode{Kind: "shared", Shared: v}, nil
		}
	}
	return LeaseMode{}, fmt.Errorf("mode %q", s)
}

var areaSegRE = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)

// ValidArea reports whether s is an area path: segments of [a-z0-9._-]
// separated by "/", at most 255 bytes.
func ValidArea(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for _, seg := range strings.Split(s, "/") {
		if !areaSegRE.MatchString(seg) {
			return false
		}
	}
	return true
}

// ValidAreaPattern reports whether s is an area glob: non-empty "/"-separated
// segments, each a valid path.Match pattern with no spaces or controls.
func ValidAreaPattern(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || strings.ContainsFunc(seg, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
			return false
		}
		if _, err := path.Match(seg, ""); err != nil {
			return false
		}
	}
	return true
}

// AreaMatch reports whether an area pattern covers an area: each pattern
// segment must path.Match the area's segment at the same position and the area
// may be deeper than the pattern ("db" covers "db" and "db/x"; "infra/*"
// covers "infra/x" and "infra/x/y", not "infra").
func AreaMatch(pattern, area string) bool {
	ps := strings.Split(pattern, "/")
	as := strings.Split(area, "/")
	if len(as) < len(ps) {
		return false
	}
	for i, p := range ps {
		ok, err := path.Match(p, as[i])
		if err != nil || !ok {
			return false
		}
	}
	return true
}

// MemberByUser returns the member with that user name.
func (b *RosterBody) MemberByUser(user string) (*Member, bool) {
	for i := range b.Members {
		if b.Members[i].User == user {
			return &b.Members[i], true
		}
	}
	return nil, false
}

// MemberByHostKey returns the member owning a daemon host key (B64 X25519).
func (b *RosterBody) MemberByHostKey(key string) (*Member, bool) {
	for i := range b.Members {
		for _, h := range b.Members[i].Hosts {
			if h.Key == key {
				return &b.Members[i], true
			}
		}
	}
	return nil, false
}

// DeviceByKID returns the device with that key id and its member.
func (b *RosterBody) DeviceByKID(kid string) (*Member, *Device, bool) {
	for i := range b.Members {
		m := &b.Members[i]
		for j := range m.Devices {
			if m.Devices[j].KID == kid {
				return m, &m.Devices[j], true
			}
		}
	}
	return nil, nil, false
}

// Resolver resolves key ids to the SPKI DER of this roster's devices.
func (b *RosterBody) Resolver() PubResolver {
	return func(kid string) ([]byte, error) {
		_, d, ok := b.DeviceByKID(kid)
		if !ok {
			return nil, fmt.Errorf("%w %q", ErrUnknownKID, kid)
		}
		return DecodeB64(d.Pub)
	}
}

// AdminResolver resolves only admin devices (roster signers).
func (b *RosterBody) AdminResolver() PubResolver {
	return func(kid string) ([]byte, error) {
		m, d, ok := b.DeviceByKID(kid)
		if !ok || !d.Admin || m.Role != RoleAdmin {
			return nil, fmt.Errorf("%w: %s", ErrNotAdmin, kid)
		}
		return DecodeB64(d.Pub)
	}
}

// ReviewersForArea returns the users who may review an ask about area: members
// with role admin, member or guest, at least one device, and an area pattern
// covering it; excludeUser (the asking agent's owner) is left out.
func (b *RosterBody) ReviewersForArea(area, excludeUser string) []string {
	var out []string
	for i := range b.Members {
		m := &b.Members[i]
		if m.User == excludeUser || m.Role == RoleObserver || len(m.Devices) == 0 {
			continue
		}
		for _, p := range m.Areas {
			if AreaMatch(p, area) {
				out = append(out, m.User)
				break
			}
		}
	}
	return out
}

// IsAdmin reports whether the member has role admin.
func (m *Member) IsAdmin() bool { return m.Role == RoleAdmin }

// CanAct reports whether the member's role may post, ask and hold leases
// (admin, member, guest; observers only read).
func (m *Member) CanAct() bool { return m.Role != RoleObserver }

// Expired reports whether the member's expiry is set and not after now.
func (m *Member) Expired(now time.Time) bool {
	if m.Expires == "" {
		return false
	}
	t, err := ParseTime(m.Expires)
	return err != nil || !now.Before(t)
}

// checkRoster verifies that body matches the statement (hash, team, version)
// and parses it.
func checkRoster(st SignedRoster, body []byte) (*Roster, error) {
	if _, err := st.Bytes(); err != nil {
		return nil, err
	}
	if HashHex(body) != st.Body {
		return nil, ErrBodyMismatch
	}
	b, err := ParseRosterBody(body)
	if err != nil {
		return nil, err
	}
	if b.Team != st.Team || b.Version != st.Version {
		return nil, fmt.Errorf("%w: body team/version differ from the statement", ErrBodyMismatch)
	}
	return &Roster{Statement: st, Raw: append([]byte(nil), body...), Body: b}, nil
}

// Chain is an accepted roster chain: the team's genesis hash and the head.
type Chain struct {
	genesis string
	head    *Roster
}

// VerifyGenesis verifies roster version 1: prev "-", body matches, signed by an
// admin device listed in the body itself, and its statement hash equals
// genesisHash (the g= of the invite link).
func VerifyGenesis(st SignedRoster, body []byte, genesisHash string) (*Chain, error) {
	if st.Version != 1 || st.Prev != GenesisPrev {
		return nil, fmt.Errorf("%w: version %d prev %q", ErrGenesis, st.Version, st.Prev)
	}
	r, err := checkRoster(st, body)
	if err != nil {
		return nil, err
	}
	if h := r.Hash(); h != genesisHash {
		return nil, fmt.Errorf("%w: hash %s", ErrGenesis, h)
	}
	if err := st.Verify(r.Body.AdminResolver()); err != nil {
		return nil, err
	}
	return &Chain{genesis: genesisHash, head: r}, nil
}

// RestoreChain rebuilds a chain from a head the caller persisted itself (0600
// state). The body must match the statement; the signature is checked only
// for version 1 (later signers are in a version that is no longer kept).
func RestoreChain(genesisHash string, head SignedRoster, body []byte) (*Chain, error) {
	if head.Version == 1 {
		return VerifyGenesis(head, body, genesisHash)
	}
	if !validHash(genesisHash) {
		return nil, ErrGenesis
	}
	r, err := checkRoster(head, body)
	if err != nil {
		return nil, err
	}
	return &Chain{genesis: genesisHash, head: r}, nil
}

// Genesis is the team's genesis hash.
func (c *Chain) Genesis() string { return c.genesis }

// Head is the accepted head roster.
func (c *Chain) Head() *Roster { return c.head }

// Accept verifies next against the head and makes it the head: version =
// head+1, prev = hash of the head statement, body hash matches, signed by an
// admin device of the CURRENT head.
func (c *Chain) Accept(next SignedRoster, body []byte) error {
	headV := c.head.Statement.Version
	headHash := c.head.Hash()
	switch {
	case next.Version < headV:
		return fmt.Errorf("%w: %d < %d", ErrRosterOlder, next.Version, headV)
	case next.Version == headV:
		if h, err := StatementHash(next.RosterStatement); err == nil && h == headHash {
			return ErrRosterEqual
		}
		return fmt.Errorf("%w: another version %d", ErrRosterFork, headV)
	case next.Version > headV+1:
		return fmt.Errorf("%w: %d after %d", ErrRosterGap, next.Version, headV)
	}
	if next.Team != c.head.Statement.Team {
		return fmt.Errorf("%w: team %q", ErrRosterFork, next.Team)
	}
	if next.Prev != headHash {
		return fmt.Errorf("%w: prev does not match the head", ErrRosterFork)
	}
	r, err := checkRoster(next, body)
	if err != nil {
		return err
	}
	if err := next.Verify(c.head.Body.AdminResolver()); err != nil {
		return err
	}
	c.head = r
	return nil
}
