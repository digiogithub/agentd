package fake

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// TeamSeed describes one team of a fake host's daemon.
type TeamSeed struct {
	Host string // host id
	Team string
	// User and Role of this daemon's member. Role "" = pending (no roster
	// lists it yet).
	User string
	Role string
	// HostKey/HostLabel are this daemon's X25519 key as a roster host entry.
	HostKey, HostLabel string
	// Admin signs the genesis roster (version 1). Nil = no roster yet
	// (bootstrap: the daemon waits for a genesis).
	Admin *ecdsa.PrivateKey
	// AdminName is the display name of the admin device; Members are
	// extra roster members of version 1 (the daemon's user is member 0 and
	// its role is Role, admin when a roster exists and Role is "").
	Members []team.Member
	// PendingMembers / PendingDevices wait for an admin-signed roster.
	PendingMembers []proto.TeamPendingMember
	PendingDevices []proto.TeamPendingDevice
	State          string // default online (pending without a roster)
}

// TeamPropose is one recorded TeamRosterPropose.
type TeamPropose struct {
	HostID, Team string
	Statement    proto.TeamRosterStatement
	Body         string
	Accepted     bool
}

// TeamCall is a recorded simple team op ("pause", "resume", "invite",
// "join", "device_add").
type TeamCall struct {
	HostID, Team, Op string
	Args             []string
}

type fakeTeam struct {
	host               string
	hostKey, hostLabel string
	st                 proto.TeamStatus
	chain              *team.Chain
	genesis            string
	pendingM           []proto.TeamPendingMember
	pendingD           []proto.TeamPendingDevice
	// admin is the seed's admin key: it re-signs the head when the fake's
	// channels change (SeedTeamBoard), so team_members shows them as the
	// daemon would.
	admin *ecdsa.PrivateKey
}

type teamState struct {
	teams    []*fakeTeam
	proposed []TeamPropose
	calls    []TeamCall
	inviteN  int
}

// FakeTeamAdminKey is the fake's own admin device key (it signs the seeded
// "acme" roster; the desktop's key is not an admin of it).
func (f *Fake) FakeTeamAdminKey() *ecdsa.PrivateKey {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.teamAdminLocked()
}

func (f *Fake) teamAdminLocked() *ecdsa.PrivateKey {
	if f.teamAdmin == nil {
		f.teamAdmin, _ = team.GenerateDeviceKey()
	}
	return f.teamAdmin
}

// hostKeyFor is a deterministic fake X25519 key (32 bytes, B64).
func hostKeyFor(seed byte) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = seed + byte(i)
	}
	return team.EncodeB64(b)
}

// FakeHostKey returns a valid roster host key derived from seed.
func FakeHostKey(seed byte) string { return hostKeyFor(seed) }

// SeedTeam adds (or replaces, same host + team) a team on a host. A seed with
// an Admin key gets a signed version-1 roster listing the daemon's user (role
// Role, default admin, with the admin device) and Members.
func (f *Fake) SeedTeam(s TeamSeed) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.seedTeamLocked(s)
}

func (f *Fake) seedTeamLocked(s TeamSeed) error {
	t := &fakeTeam{host: s.Host, hostKey: s.HostKey, hostLabel: s.HostLabel, pendingM: s.PendingMembers, pendingD: s.PendingDevices, admin: s.Admin}
	t.st = proto.TeamStatus{Team: s.Team, User: s.User, State: s.State, HubRoute: "hub" + s.Team,
		RelayURL: "https://relay.example.com"}
	if s.Admin != nil {
		spki, err := team.MarshalPublicKey(&s.Admin.PublicKey)
		if err != nil {
			return err
		}
		role := s.Role
		if role == "" {
			role = team.RoleAdmin
		}
		me := team.Member{User: s.User, Display: s.User, Role: role,
			Hosts: []team.Host{{Key: s.HostKey, Label: s.HostLabel}}}
		if role == team.RoleAdmin {
			me.Devices = []team.Device{{KID: team.KeyID(spki), Pub: team.EncodeB64(spki), Name: "fake admin", Level: team.LevelSoftware, Admin: true}}
		}
		body := team.RosterBody{Team: s.Team, Version: 1, Name: s.Team, Members: append([]team.Member{me}, s.Members...)}
		raw, err := jsonMarshal(body)
		if err != nil {
			return err
		}
		st := team.RosterStatement{Team: s.Team, Version: 1, Prev: team.GenesisPrev, Body: team.HashHex(raw),
			IssuedAt: team.FormatTime(time.Now())}
		sig, err := team.SignStatement(s.Admin, st)
		if err != nil {
			return err
		}
		signed := team.SignedRoster{RosterStatement: st, Signature: sig}
		h, _ := team.StatementHash(st)
		chain, err := team.VerifyGenesis(signed, raw, h)
		if err != nil {
			return err
		}
		t.chain, t.genesis = chain, h
		t.st.Role = role
		t.st.RosterVersion = 1
		t.st.Members = len(body.Members)
		if t.st.State == "" {
			t.st.State = proto.TeamOnline
		}
	} else if t.st.State == "" {
		t.st.State = proto.TeamPending
	}
	t.st.Since = time.Now().UTC().Format(time.RFC3339)
	f.teams.teams = slices.DeleteFunc(f.teams.teams, func(x *fakeTeam) bool { return x.host == s.Host && x.st.Team == s.Team })
	f.teams.teams = append(f.teams.teams, t)
	return nil
}

// seedTeams is the default mockup data: acme on estudio (this daemon is an
// admin, but the desktop device is not) with a pending member and device, and
// labs on vps-hetzner waiting for a genesis.
func (f *Fake) seedTeams() {
	_ = f.seedTeamLocked(TeamSeed{Host: "estudio", Team: "acme", User: "jose", HostKey: hostKeyFor(1), HostLabel: "estudio",
		Admin: f.teamAdminLocked(),
		Members: []team.Member{{User: "ana", Display: "Ana", Role: team.RoleMember, Areas: []string{"db", "infra/*"},
			Hosts: []team.Host{{Key: hostKeyFor(40), Label: "ana-laptop"}}}},
		PendingMembers: []proto.TeamPendingMember{{User: "beto", Display: "Beto", Role: team.RoleMember,
			HostKey: hostKeyFor(80), HostLabel: "beto-pc", RequestedAt: "2026-12-02T09:00:00Z"}},
	})
	_ = f.seedTeamLocked(TeamSeed{Host: "vps-hetzner", Team: "labs", User: "dev"}) // an older daemon: no host key reported
}

func (f *Fake) teamLocked(hostID, name string) (*fakeTeam, error) {
	if f.hostLocked(hostID) == nil {
		return nil, proto.Errorf(proto.CodeNotFound, "no such host %q", hostID)
	}
	var found []*fakeTeam
	for _, t := range f.teams.teams {
		if t.host == hostID && (name == "" || t.st.Team == name) {
			found = append(found, t)
		}
	}
	switch {
	case len(found) == 1:
		return found[0], nil
	case len(found) == 0:
		return nil, proto.Errorf(proto.CodeNotFound, "no team %q linked", name)
	}
	return nil, proto.Errorf(proto.CodeInvalid, "several teams linked: name one")
}

// allowTeam mirrors relayGate: a relay device needs CapTeam.
func (f *Fake) allowTeamLocked(hostID string) error {
	h := f.hostLocked(hostID)
	if h == nil {
		return proto.Errorf(proto.CodeNotFound, "no such host %q", hostID)
	}
	if !h.st.Host.Allows(backend.CapTeam) {
		return proto.Errorf(proto.CodeForbidden, "team ops are not allowed for this device")
	}
	return nil
}

func requireAdmin(t *fakeTeam, op string) error {
	if t.st.Role != team.RoleAdmin {
		return proto.Errorf(proto.CodeForbidden, "%s: this daemon's member is not an admin of team %s", op, t.st.Team)
	}
	return nil
}

// TeamStatus implements backend.Backend.
func (f *Fake) TeamStatus(ctx context.Context, hostID string) ([]backend.TeamStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	out := []backend.TeamStatus{}
	for _, t := range f.teams.teams {
		if t.host == hostID {
			out = append(out, backend.TeamStatus{TeamStatus: t.st, HostKey: t.hostKey, HostLabel: t.hostLabel})
		}
	}
	return out, nil
}

// TeamMembers implements backend.Backend.
func (f *Fake) TeamMembers(ctx context.Context, hostID, name string) (*proto.TeamMembersResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return nil, err
	}
	if t.chain == nil {
		return nil, proto.Errorf(proto.CodeNotReady, "team %s: no roster yet", t.st.Team)
	}
	h := t.chain.Head()
	return &proto.TeamMembersResult{Team: t.st.Team, Version: h.Statement.Version, Statement: stmtToProto(h.Statement),
		Body: team.EncodeB64(h.Raw)}, nil
}

func stmtToProto(s team.SignedRoster) proto.TeamRosterStatement {
	return proto.TeamRosterStatement{Team: s.Team, Version: s.Version, Prev: s.Prev, Body: s.Body, IssuedAt: s.IssuedAt,
		KID: s.KID, Sig: s.Sig}
}

// TeamPending implements backend.Backend.
func (f *Fake) TeamPending(ctx context.Context, hostID, name string) (*proto.TeamPendingResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return nil, err
	}
	if t.chain == nil || t.st.Role != team.RoleAdmin {
		if err := requireAdmin(t, proto.OpTeamPending); err != nil {
			return nil, err
		}
	}
	return &proto.TeamPendingResult{Members: slices.Clone(t.pendingM), Devices: slices.Clone(t.pendingD)}, nil
}

// TeamInvite implements backend.Backend.
func (f *Fake) TeamInvite(ctx context.Context, hostID, name, role, ttl string) (*proto.TeamInviteResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return nil, err
	}
	f.teams.calls = append(f.teams.calls, TeamCall{HostID: hostID, Team: t.st.Team, Op: "invite", Args: []string{role, ttl}})
	if err := requireAdmin(t, proto.OpTeamInvite); err != nil {
		return nil, err
	}
	f.teams.inviteN++
	inv := team.Invite{RelayURL: "wss://relay.example", Route: strings.Repeat("a", 26), HubKey: make([]byte, 32), ID: "00112233445566" + string(rune('0'+f.teams.inviteN%10)) + "a",
		Code: make([]byte, 32), Team: t.st.Team, Genesis: t.genesis}
	return &proto.TeamInviteResult{Link: inv.String(), Expires: time.Now().Add(10 * time.Minute).UTC().Format(time.RFC3339)}, nil
}

// TeamRosterPropose implements backend.Backend: the proposal is verified
// like the hub does (genesis when there is no roster, else Chain.Accept) and
// recorded; accepted rosters update the status and clear matching pending
// members and devices.
func (f *Fake) TeamRosterPropose(ctx context.Context, hostID, name string, st proto.TeamRosterStatement, body string) (uint64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return 0, err
	}
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return 0, err
	}
	rec := TeamPropose{HostID: hostID, Team: t.st.Team, Statement: st, Body: body}
	defer func() { f.teams.proposed = append(f.teams.proposed, rec) }()
	if t.chain != nil {
		if err := requireAdmin(t, proto.OpTeamRosterPropose); err != nil {
			return 0, err
		}
	}
	raw, err := team.DecodeB64(body)
	if err != nil {
		return 0, proto.Errorf(proto.CodeInvalid, "team_roster_propose: body is not base64url (no padding)")
	}
	signed := team.SignedRoster{
		RosterStatement: team.RosterStatement{Team: st.Team, Version: st.Version, Prev: st.Prev, Body: st.Body, IssuedAt: st.IssuedAt},
		Signature:       team.Signature{KID: st.KID, Sig: st.Sig}}
	if t.chain == nil {
		h, herr := team.StatementHash(signed.RosterStatement)
		if herr != nil {
			return 0, proto.Errorf(proto.CodeInvalid, "team_roster_propose: %v", herr)
		}
		c, err := team.VerifyGenesis(signed, raw, h)
		if err != nil {
			return 0, proto.Errorf(proto.CodeInvalid, "team_roster_propose: %v", err)
		}
		if _, ok := c.Head().Body.MemberByUser(t.st.User); !ok {
			return 0, proto.Errorf(proto.CodeInvalid, "team_roster_propose: the genesis does not list this daemon's member")
		}
		t.chain, t.genesis = c, h
	} else if err := t.chain.Accept(signed, raw); err != nil {
		code := proto.CodeInvalid
		if err == team.ErrNotAdmin {
			code = proto.CodeForbidden
		}
		return 0, proto.Errorf(code, "team_roster_propose: %v", err)
	}
	rec.Accepted = true
	head := t.chain.Head()
	x := f.extrasLocked(t)
	for _, c := range head.Body.Channels {
		if !slices.Contains(x.channels, c.Name) {
			x.channels = append(x.channels, c.Name)
		}
	}
	t.st.RosterVersion = head.Statement.Version
	t.st.Members = len(head.Body.Members)
	if m, ok := head.Body.MemberByUser(t.st.User); ok {
		t.st.Role = m.Role
		if t.st.State == proto.TeamPending {
			t.st.State = proto.TeamOnline
		}
	}
	t.pendingM = slices.DeleteFunc(t.pendingM, func(p proto.TeamPendingMember) bool {
		m, ok := head.Body.MemberByHostKey(p.HostKey)
		return ok && m.User == p.User
	})
	t.pendingD = slices.DeleteFunc(t.pendingD, func(p proto.TeamPendingDevice) bool {
		_, _, ok := head.Body.DeviceByKID(p.KID)
		return ok
	})
	f.publishLocked()
	return head.Statement.Version, nil
}

// TeamDeviceAdd implements backend.Backend (pending until a roster lists it).
func (f *Fake) TeamDeviceAdd(ctx context.Context, hostID, name, pub, devName string, hw bool, level string) (*proto.TeamDeviceAddResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return nil, err
	}
	spki, derr := team.DecodeB64(pub)
	if derr != nil {
		return nil, proto.Errorf(proto.CodeInvalid, "team_device_add: pub is not base64url")
	}
	if _, perr := team.ParsePublicKey(spki); perr != nil {
		return nil, proto.Errorf(proto.CodeInvalid, "team_device_add: %v", perr)
	}
	kid := team.KeyID(spki)
	f.teams.calls = append(f.teams.calls, TeamCall{HostID: hostID, Team: t.st.Team, Op: "device_add", Args: []string{kid, devName}})
	if t.chain != nil {
		if _, _, ok := t.chain.Head().Body.DeviceByKID(kid); ok {
			return &proto.TeamDeviceAddResult{KID: kid, State: "active"}, nil
		}
	}
	if !slices.ContainsFunc(t.pendingD, func(p proto.TeamPendingDevice) bool { return p.KID == kid }) {
		t.pendingD = append(t.pendingD, proto.TeamPendingDevice{User: t.st.User, KID: kid, Pub: pub, Name: devName, HW: hw,
			Level: level, RequestedAt: time.Now().UTC().Format(time.RFC3339)})
		f.publishLocked() // the daemon publishes team.pending
	}
	return &proto.TeamDeviceAddResult{KID: kid, State: "pending"}, nil
}

// AddPendingMember queues a pending member on a team, as a daemon redeeming
// an invite does (the hub tells admins; the daemon publishes team.pending).
func (f *Fake) AddPendingMember(hostID, name string, m proto.TeamPendingMember) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return err
	}
	t.pendingM = append(t.pendingM, m)
	f.publishLocked()
	return nil
}

func (f *Fake) teamPause(hostID, name string, pause bool) (*proto.TeamStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return nil, err
	}
	op := "resume"
	if pause {
		op = "pause"
	}
	f.teams.calls = append(f.teams.calls, TeamCall{HostID: hostID, Team: t.st.Team, Op: op})
	switch {
	case pause:
		t.st.State = proto.TeamPaused
	case t.chain == nil:
		t.st.State = proto.TeamPending
	default:
		t.st.State = proto.TeamOnline
	}
	st := t.st
	return &st, nil
}

// TeamPause implements backend.Backend.
func (f *Fake) TeamPause(ctx context.Context, hostID, name string) (*proto.TeamStatus, error) {
	return f.teamPause(hostID, name, true)
}

// TeamResume implements backend.Backend.
func (f *Fake) TeamResume(ctx context.Context, hostID, name string) (*proto.TeamStatus, error) {
	return f.teamPause(hostID, name, false)
}

// TeamUnlink implements backend.Backend: like the daemon, the only admin of a
// team needs force.
func (f *Fake) TeamUnlink(ctx context.Context, hostID, name string, force bool) (*proto.TeamUnlinkResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return nil, err
	}
	if t.chain != nil && t.st.Role == team.RoleAdmin && !force {
		admins := 0
		for _, m := range t.chain.Head().Body.Members {
			if m.IsAdmin() {
				admins++
			}
		}
		if admins == 1 {
			return nil, proto.Errorf(proto.CodeConflict, "team_unlink: this host is the only admin host of team %s", name)
		}
	}
	op := "unlink"
	if force {
		op = "unlink-force"
	}
	f.teams.calls = append(f.teams.calls, TeamCall{HostID: hostID, Team: name, Op: op})
	f.teams.teams = slices.DeleteFunc(f.teams.teams, func(x *fakeTeam) bool { return x == t })
	f.publishLocked()
	return &proto.TeamUnlinkResult{Team: name, Sessions: []string{}, InRoster: t.chain != nil}, nil
}

// TeamJoinLink implements backend.Backend: any link naming a team (t=) links
// it in the pending state; "bad" links are invalid.
func (f *Fake) TeamJoinLink(ctx context.Context, hostID, link, user, display string) (*proto.TeamJoinLinkResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	inv, err := team.ParseInvite(link)
	if err != nil {
		return nil, proto.WithCode(proto.CodeInvalid, err)
	}
	if user == "" {
		user = "jose"
	}
	f.teams.calls = append(f.teams.calls, TeamCall{HostID: hostID, Team: inv.Team, Op: "join", Args: []string{user, display}})
	if err := f.seedTeamLocked(TeamSeed{Host: hostID, Team: inv.Team, User: user, HostKey: hostKeyFor(200), HostLabel: hostID}); err != nil {
		return nil, err
	}
	return &proto.TeamJoinLinkResult{Team: inv.Team, User: user, State: proto.TeamPending}, nil
}

// TeamProposals returns the recorded TeamRosterPropose calls.
func (f *Fake) TeamProposals() []TeamPropose {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.teams.proposed)
}

// TeamCalls returns the recorded simple team ops.
func (f *Fake) TeamCalls() []TeamCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.teams.calls)
}

// TeamChain returns a copy of the accepted chain head of a team (nil when it
// has no roster).
func (f *Fake) TeamChain(hostID, name string) *team.Chain {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.teamLocked(hostID, name)
	if err != nil || t.chain == nil {
		return nil
	}
	h := t.chain.Head()
	c, err := team.RestoreChain(t.genesis, h.Statement, h.Raw)
	if err != nil {
		return nil
	}
	return c
}

// syncAllRosterChannelsLocked puts every seeded team's team-wide channels
// into its roster head.
func (f *Fake) syncAllRosterChannelsLocked() {
	for _, t := range f.teams.teams {
		f.syncRosterChannelsLocked(t)
	}
}

// syncRosterChannelsLocked makes the roster head list the fake's team-wide
// channels (the board channels that are not a group's), re-signed in place
// with the seed's admin key, as a real team_members would show them.
func (f *Fake) syncRosterChannelsLocked(t *fakeTeam) {
	if t.chain == nil || t.admin == nil {
		return
	}
	x := f.extrasLocked(t)
	var chans []team.Channel
	for _, c := range x.channels {
		grouped := false
		for _, g := range x.groups {
			grouped = grouped || g.Name == c || slices.Contains(g.Channels, c)
		}
		if !grouped {
			chans = append(chans, team.Channel{Name: c, Members: []string{"*"}, Post: []string{"*"}})
		}
	}
	head := t.chain.Head()
	body := head.Body
	body.Channels = chans
	raw, err := jsonMarshal(body)
	if err != nil {
		return
	}
	st := head.Statement.RosterStatement
	st.Body = team.HashHex(raw)
	sig, err := team.SignStatement(t.admin, st)
	if err != nil {
		return
	}
	signed := team.SignedRoster{RosterStatement: st, Signature: sig}
	if st.Version == 1 {
		h, _ := team.StatementHash(st)
		if c, err := team.VerifyGenesis(signed, raw, h); err == nil {
			t.chain, t.genesis = c, h
		}
		return
	}
	if c, err := team.RestoreChain(t.genesis, signed, raw); err == nil {
		t.chain = c
	}
}

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// SetTeamHostKeys sets the daemon's host key in use and the one prepared by a
// host key rotation (team_status host_key / next_host_key) of a team.
func (f *Fake) SetTeamHostKeys(hostID, name, cur, next string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return
	}
	t.hostKey, t.st.HostKey, t.st.NextHostKey = cur, cur, next
}
