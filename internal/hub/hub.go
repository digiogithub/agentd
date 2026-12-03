// Package hub is agentd-hub (design docs/design/team-channels.md §3, §7, §8,
// §15): it registers its own route on an agentd-relay, admits member daemons
// through Noise (mode "pair" with a one-time invite, mode "connect" for roster
// hosts and pending members), stores and distributes the admin-signed roster
// chain, keeps the pending members and devices, and streams hub events.
// Story AGED-US-0054 (F1) covers ops hello, subscribe, invite, pending,
// roster_propose and device_add; AGED-US-0057 adds channels (join, leave,
// post, ack, pending_msgs: channels.go), AGED-US-0058 cross asks (asks.go),
// AGED-US-0060 the team board (board.go), AGED-US-0062 leases (leases.go),
// AGED-US-0070 team groups (groups.go).
//
// It imports relaywire, team, proto (types) and hubstore only: never the
// daemon, sessions, the mailbox or the desktop.
package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/relaywire"
	"github.com/digiogithub/agentd/internal/team"
)

// State dir files.
const (
	HostKeyFileName = "host_key.json"
	DBFileName      = "hub.db"
	LockFileName    = "hub.lock"
)

// Defaults and limits.
const (
	DefaultInviteTTL    = 10 * time.Minute
	MaxInviteTTL        = time.Hour
	DefaultBootstrapTTL = time.Hour
	MaxBootstrapTTL     = 24 * time.Hour
	DefaultHeartbeat    = 15 * time.Second
	MaxPendingMembers   = 64
	MaxPendingDevices   = 64
	TunnelsPerHost      = 4
	pairReadTimeout     = 30 * time.Second
	handshakeTimeout    = 20 * time.Second
	helloBudget         = 4 << 20 // bytes of roster bodies in one hello answer
)

// Config configures a hub server.
type Config struct {
	Dir       string // state dir (created by Init)
	RelayURL  string // overrides the URL recorded by Init
	JoinToken string // relay join token (from the env variable named at init/serve)
	Log       *slog.Logger
	Now       func() time.Time

	HeartbeatInterval      time.Duration // default 15 s
	MinBackoff, MaxBackoff time.Duration // relay link backoff (tests)
	AuditMaxBytes          int64         // default team.AuditMaxBytes
	EventRing              int           // default team.EventRing
}

// Server is a running hub.
type Server struct {
	cfg      Config
	log      *slog.Logger
	now      func() time.Time
	key      relaywire.HostKey
	store    *hubstore.Store
	audit    *auditLog
	bus      *bus
	team     string
	epoch    string
	relayURL string
	lock     *os.File

	proposeMu sync.Mutex // serializes roster proposals
	ch        chanState  // channel joins, rates, loop guard (channels.go)
	bd        boardState // team board feed (board.go)
	ls        leaseState // shared resource leases (leases.go)
	grp       groupHub   // folded group state (groups.go)

	mu           sync.Mutex
	chain        *team.Chain                            // nil before the genesis
	pending      map[string]hubstore.PendingMember      // by host key
	tunnels      map[string]map[*relaywire.Mux]struct{} // by host key
	pairFailures []time.Time
	closed       bool
	wg           sync.WaitGroup
	linkCancel   context.CancelFunc
	linkDone     chan struct{}
	linkState    string
}

func ensureDir(dir string) error {
	if dir == "" {
		return errors.New("hub: empty state dir")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

func writeFile0600(p string, b []byte) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// loadHostKey reads host_key.json, generating it when create is set.
func loadHostKey(dir string, create bool) (relaywire.HostKey, error) {
	p := filepath.Join(dir, HostKeyFileName)
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) && create {
		k, err := relaywire.GenerateHostKey()
		if err != nil {
			return k, err
		}
		kb, _ := json.Marshal(k)
		return k, writeFile0600(p, kb)
	}
	if err != nil {
		return relaywire.HostKey{}, err
	}
	var k relaywire.HostKey
	if err := json.Unmarshal(b, &k); err != nil {
		return k, fmt.Errorf("hub: %s: %w", p, err)
	}
	return k, nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// InitOptions configures Init.
type InitOptions struct {
	Dir          string
	Team         string
	RelayURL     string
	JoinTokenEnv string        // name of the env variable holding the relay join token
	TTL          time.Duration // bootstrap invite lifetime (default 1 h, max 24 h)
	Now          func() time.Time
}

// InitResult is what Init created.
type InitResult struct {
	Invite  team.Invite // the bootstrap invite (secret: print it, never log it)
	Expires time.Time
	Route   string
}

// Init creates (or reuses) the state dir, the host key and the team meta, and
// issues a bootstrap invite. Running it again before any roster exists issues
// a new bootstrap invite; once the genesis is accepted it fails.
func Init(o InitOptions) (InitResult, error) {
	if !team.ValidName(o.Team) {
		return InitResult{}, fmt.Errorf("hub: bad team name %q ([a-z0-9._-]{1,64})", o.Team)
	}
	if err := relaywire.CheckRelayURL(o.RelayURL); err != nil {
		return InitResult{}, err
	}
	ttl := o.TTL
	if ttl == 0 {
		ttl = DefaultBootstrapTTL
	}
	if ttl < 0 || ttl > MaxBootstrapTTL {
		return InitResult{}, fmt.Errorf("hub: bootstrap invite ttl must be in (0, %s]", MaxBootstrapTTL)
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}
	if err := ensureDir(o.Dir); err != nil {
		return InitResult{}, err
	}
	key, err := loadHostKey(o.Dir, true)
	if err != nil {
		return InitResult{}, err
	}
	st, err := hubstore.Open(filepath.Join(o.Dir, DBFileName))
	if err != nil {
		return InitResult{}, err
	}
	defer st.Close()
	st.SetClock(now)
	ctx := context.Background()
	cur, err := st.Meta(ctx, hubstore.MetaTeam)
	if err != nil {
		return InitResult{}, err
	}
	if cur != "" && cur != o.Team {
		return InitResult{}, fmt.Errorf("hub: %s already holds team %q", o.Dir, cur)
	}
	if head, err := st.HeadVersion(ctx); err != nil {
		return InitResult{}, err
	} else if head > 0 {
		return InitResult{}, fmt.Errorf("hub: team %q already has a roster (version %d): admins invite members from their daemon", o.Team, head)
	}
	for k, v := range map[string]string{hubstore.MetaTeam: o.Team, hubstore.MetaRelayURL: o.RelayURL} {
		if err := st.SetMeta(ctx, k, v); err != nil {
			return InitResult{}, err
		}
	}
	if o.JoinTokenEnv != "" {
		if err := st.SetMeta(ctx, hubstore.MetaJoinTokenEnv, o.JoinTokenEnv); err != nil {
			return InitResult{}, err
		}
	}
	if c, _ := st.Meta(ctx, hubstore.MetaCreatedAt); c == "" {
		_ = st.SetMeta(ctx, hubstore.MetaCreatedAt, team.FormatTime(now()))
	}
	inv, exp, err := newInvite(ctx, st, key, o.RelayURL, o.Team, "", team.RoleAdmin, ttl, true, now())
	if err != nil {
		return InitResult{}, err
	}
	a := openAudit(filepath.Join(o.Dir, AuditFileName), 0, now)
	_ = a.Write("invite", map[string]any{"by": "init", "id": inv.ID, "role": team.RoleAdmin, "bootstrap": true,
		"expires": team.FormatTime(exp)})
	return InitResult{Invite: inv, Expires: exp, Route: key.Route()}, nil
}

// newInvite stores a new invite (code sealed) and returns its link content.
func newInvite(ctx context.Context, st *hubstore.Store, key relaywire.HostKey, relayURL, teamName, genesis, role string,
	ttl time.Duration, bootstrap bool, now time.Time) (team.Invite, time.Time, error) {
	code := make([]byte, 32)
	if _, err := rand.Read(code); err != nil {
		return team.Invite{}, time.Time{}, err
	}
	id := randomHex(8)
	sealed, err := sealCode(key.DH.Private, id, code)
	if err != nil {
		return team.Invite{}, time.Time{}, err
	}
	exp := now.Add(ttl).Truncate(time.Second)
	if err := st.AddInvite(ctx, hubstore.Invite{ID: id, CodeSealed: sealed, Role: role, CreatedAt: now, ExpiresAt: exp,
		Bootstrap: bootstrap}, team.MaxLiveInvites, team.InviteFailBurn); err != nil {
		return team.Invite{}, time.Time{}, err
	}
	return team.Invite{RelayURL: relayURL, Route: key.Route(), HubKey: append([]byte(nil), key.DH.Public...), ID: id,
		Code: code, Team: teamName, Genesis: genesis}, exp, nil
}

// Open loads a state dir created by Init (host key, store, roster chain) and
// takes the hub lock. Start the relay link with Start; Close stops everything.
func Open(cfg Config) (*Server, error) {
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if _, err := os.Stat(filepath.Join(cfg.Dir, HostKeyFileName)); err != nil {
		return nil, fmt.Errorf("hub: %s is not initialised (run agentd-hub init): %w", cfg.Dir, err)
	}
	_ = os.Chmod(cfg.Dir, 0o700)
	lock, err := os.OpenFile(filepath.Join(cfg.Dir, LockFileName), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("hub: another agentd-hub serves %s", cfg.Dir)
	}
	s := &Server{cfg: cfg, log: cfg.Log, now: cfg.Now, lock: lock,
		pending: map[string]hubstore.PendingMember{}, tunnels: map[string]map[*relaywire.Mux]struct{}{}}
	if err := s.load(); err != nil {
		if s.store != nil {
			_ = s.store.Close()
		}
		_ = lock.Close()
		return nil, err
	}
	return s, nil
}

func (s *Server) load() error {
	var err error
	if s.key, err = loadHostKey(s.cfg.Dir, false); err != nil {
		return err
	}
	if s.store, err = hubstore.Open(filepath.Join(s.cfg.Dir, DBFileName)); err != nil {
		return err
	}
	s.store.SetClock(s.now)
	ctx := context.Background()
	if s.team, err = s.store.Meta(ctx, hubstore.MetaTeam); err != nil {
		return err
	}
	if s.team == "" {
		return errors.New("hub: no team in the state dir (run agentd-hub init)")
	}
	s.relayURL = s.cfg.RelayURL
	if s.relayURL == "" {
		if s.relayURL, err = s.store.Meta(ctx, hubstore.MetaRelayURL); err != nil {
			return err
		}
	}
	if err := s.restoreChain(ctx); err != nil {
		return err
	}
	pm, err := s.store.PendingMembers(ctx)
	if err != nil {
		return err
	}
	for _, m := range pm {
		s.pending[m.HostKey] = m
	}
	if err := s.loadJoins(ctx); err != nil {
		return err
	}
	if err := s.loadBoard(ctx); err != nil {
		return err
	}
	if err := s.loadLeases(ctx); err != nil {
		return err
	}
	s.epoch = randomHex(8)
	if err := s.store.SetMeta(ctx, hubstore.MetaEpoch, s.epoch); err != nil {
		return err
	}
	s.audit = openAudit(filepath.Join(s.cfg.Dir, AuditFileName), s.cfg.AuditMaxBytes, s.now)
	s.bus = newBus(s.epoch, s.cfg.EventRing)
	return s.loadGroups(ctx)
}

// restoreChain replays every stored roster version through the chain rules
// (genesis signature, then each version against the previous one).
func (s *Server) restoreChain(ctx context.Context) error {
	rows, err := s.store.Rosters(ctx, 0)
	if err != nil || len(rows) == 0 {
		return err
	}
	genesis, err := s.store.Meta(ctx, hubstore.MetaGenesis)
	if err != nil {
		return err
	}
	var chain *team.Chain
	for _, r := range rows {
		var st team.SignedRoster
		if err := json.Unmarshal(r.Statement, &st); err != nil {
			return fmt.Errorf("hub: stored roster %d: %w", r.Version, err)
		}
		if chain == nil {
			if chain, err = team.VerifyGenesis(st, r.Body, genesis); err != nil {
				return fmt.Errorf("hub: stored genesis: %w", err)
			}
			continue
		}
		if err := chain.Accept(st, r.Body); err != nil {
			return fmt.Errorf("hub: stored roster %d: %w", r.Version, err)
		}
	}
	s.chain = chain
	return nil
}

// Team is the team name.
func (s *Server) Team() string { return s.team }

// Route is the hub's relay route.
func (s *Server) Route() string { return s.key.Route() }

// HubKey is the hub's X25519 public key (pinned by invite links).
func (s *Server) HubKey() []byte { return append([]byte(nil), s.key.DH.Public...) }

// Epoch is this run's event epoch.
func (s *Server) Epoch() string { return s.epoch }

// RelayURL is the relay the hub links to.
func (s *Server) RelayURL() string { return s.relayURL }

// Genesis is the team's genesis hash ("" before the genesis roster).
func (s *Server) Genesis() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chain == nil {
		return ""
	}
	return s.chain.Genesis()
}

// RosterVersion is the head version (0 before the genesis).
func (s *Server) RosterVersion() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chain == nil {
		return 0
	}
	return s.chain.Head().Statement.Version
}

// LinkState is the relay link state ("", connecting, online, offline).
func (s *Server) LinkState() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.linkState
}

// Start runs the relay host link in the background until Close.
func (s *Server) Start() error {
	if err := relaywire.CheckRelayURL(s.relayURL); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed || s.linkCancel != nil {
		s.mu.Unlock()
		return errors.New("hub: already started or closed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.linkCancel, s.linkDone = cancel, make(chan struct{})
	done := s.linkDone
	s.mu.Unlock()
	go s.purgeLoop(ctx)
	go s.askLoop(ctx)
	go s.leaseLoop(ctx)
	go func() {
		defer close(done)
		relaywire.RunHostLink(ctx, relaywire.HostLinkConfig{
			URL: s.relayURL, Key: s.key, JoinToken: s.cfg.JoinToken, Serve: s.ServeTunnel,
			MinBackoff: s.cfg.MinBackoff, MaxBackoff: s.cfg.MaxBackoff,
			OnState: func(state string, err error) {
				s.mu.Lock()
				s.linkState = state
				s.mu.Unlock()
				switch {
				case state == "online":
					s.log.Info("hub: linked to the relay", "url", s.relayURL, "route", s.key.Route())
				case state == "offline" && err != nil:
					s.log.Warn("hub: relay link down", "err", err)
				}
			},
		})
	}()
	return nil
}

// Close says bye to subscribers, stops the relay link, closes every tunnel
// and the store, and releases the lock.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.boardStop()
	s.bus.close()
	s.mu.Lock()
	cancel, done := s.linkCancel, s.linkDone
	var muxes []*relaywire.Mux
	for _, set := range s.tunnels {
		for m := range set {
			muxes = append(muxes, m)
		}
	}
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, m := range muxes {
		_ = m.Close()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}
	wdone := make(chan struct{})
	go func() { s.wg.Wait(); close(wdone) }()
	select {
	case <-wdone:
	case <-time.After(5 * time.Second):
		s.log.Warn("hub: tunnels still running at close")
	}
	err := s.store.Close()
	_ = s.lock.Close()
	return err
}

// track registers a goroutine that uses the store; false once closing.
func (s *Server) track() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.wg.Add(1)
	return true
}

// StatusInfo is what `agentd-hub status` prints.
type StatusInfo struct {
	Team           string `json:"team"`
	Route          string `json:"route"`
	RelayURL       string `json:"relay_url"`
	Genesis        string `json:"genesis,omitempty"`
	RosterVersion  uint64 `json:"roster_version"`
	Members        int    `json:"members"`
	PendingMembers int    `json:"pending_members"`
	PendingDevices int    `json:"pending_devices"`
	LiveInvites    int    `json:"live_invites"`
	Epoch          string `json:"epoch,omitempty"`
	AuditEntries   int    `json:"audit_entries"`
	AuditOK        bool   `json:"audit_ok"`
}

// Status reads a state dir (also while a hub serves it).
func Status(dir string) (StatusInfo, error) {
	key, err := loadHostKey(dir, false)
	if err != nil {
		return StatusInfo{}, fmt.Errorf("hub: %s is not initialised: %w", dir, err)
	}
	st, err := hubstore.Open(filepath.Join(dir, DBFileName))
	if err != nil {
		return StatusInfo{}, err
	}
	defer st.Close()
	ctx := context.Background()
	var out StatusInfo
	out.Route = key.Route()
	out.Team, _ = st.Meta(ctx, hubstore.MetaTeam)
	out.RelayURL, _ = st.Meta(ctx, hubstore.MetaRelayURL)
	out.Genesis, _ = st.Meta(ctx, hubstore.MetaGenesis)
	out.Epoch, _ = st.Meta(ctx, hubstore.MetaEpoch)
	if out.RosterVersion, err = st.HeadVersion(ctx); err != nil {
		return out, err
	}
	if out.RosterVersion > 0 {
		rows, err := st.Rosters(ctx, out.RosterVersion-1)
		if err != nil {
			return out, err
		}
		if len(rows) == 1 {
			if b, err := team.ParseRosterBody(rows[0].Body); err == nil {
				out.Members = len(b.Members)
			}
		}
	}
	if out.PendingMembers, out.PendingDevices, err = st.PendingCounts(ctx); err != nil {
		return out, err
	}
	if out.LiveInvites, err = st.LiveInvites(ctx, team.InviteFailBurn); err != nil {
		return out, err
	}
	n, aerr := VerifyAudit(filepath.Join(dir, AuditFileName))
	out.AuditEntries, out.AuditOK = n, aerr == nil
	return out, nil
}
