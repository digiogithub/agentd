package core

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/client"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// teamState is the teams of one host monitor (guarded by hostMon.mu).
type teamState struct {
	loaded bool
	teams  []backend.TeamStatus
	boards map[string]*teamBoardEntry // by team name
	asks   map[string]*teamAsksEntry  // by team name
	// views is the board view (scope, group) WatchTeams fetches per team;
	// missing = the default one.
	views  map[string]boardView
	groups map[string]*teamGroupsEntry // by team name
	// pending is team_pending per team name (admin teams only).
	pending map[string]*teamPendingEntry
	// unsupported: the daemon has no team ops (or the device no CapTeam);
	// asked again after the event stream reconnects.
	unsupported bool
}

type teamBoardEntry struct {
	res     *proto.TeamBoardResult // last full answer (its Digest feeds since_digest)
	updated time.Time
	err     string
	// unsupported: this daemon has no op team_board.
	unsupported bool
}

// teamAsksEntry is the asks waiting for this user on one team.
type teamAsksEntry struct {
	asks []backend.HostAsk
	err  string
	// unsupported: this daemon has no op team_asks.
	unsupported bool
}

// teamPendingEntry is the pending lists of one team (op team_pending).
type teamPendingEntry struct {
	res *proto.TeamPendingResult
	err string
}

// boardView is the scope and group a team's board is fetched with.
type boardView struct{ scope, group string }

// teamGroupsEntry is the groups of one team (op team_groups).
type teamGroupsEntry struct {
	res *proto.TeamGroupsResult
	err string
	// unsupported: this daemon has no op team_groups.
	unsupported bool
}

// TeamBoardView implements backend.Backend (see there).
func (b *Backend) TeamBoardView(ctx context.Context, hostID, teamName, scope, group string) error {
	b.mu.Lock()
	m := b.mons[hostID]
	b.mu.Unlock()
	if m == nil {
		return proto.Errorf(proto.CodeNotFound, "unknown host %q", hostID)
	}
	m.mu.Lock()
	if m.team.views == nil {
		m.team.views = map[string]boardView{}
	}
	v := boardView{scope, group}
	changed := m.team.views[teamName] != v
	m.team.views[teamName] = v
	if e := m.team.boards[teamName]; e != nil && changed {
		e.res, e.err, e.unsupported = nil, "", false
	}
	m.mu.Unlock()
	if changed {
		kick(m.teamK)
	}
	return nil
}

// teamEvent reports whether an event kind may change the teams or a board.
func teamEvent(kind string) bool {
	return strings.HasPrefix(kind, "team.") || kind == proto.EvResync
}

// WatchTeams implements backend.Backend (see there).
func (b *Backend) WatchTeams(ctx context.Context, boards bool) <-chan []backend.HostTeam {
	b.startWatching()
	b.mu.Lock()
	b.teamWatchers++
	if boards {
		b.teamBoardWatchers++
	}
	mons := b.monList()
	b.mu.Unlock()
	ch := b.teamB.subscribe(ctx)
	context.AfterFunc(ctx, func() {
		b.mu.Lock()
		b.teamWatchers--
		if boards {
			b.teamBoardWatchers--
		}
		b.mu.Unlock()
	})
	for _, m := range mons {
		kick(m.teamK)
	}
	b.publishTeams()
	return ch
}

func (b *Backend) teamWatch() (watching, boards bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.teamWatchers > 0, b.teamBoardWatchers > 0
}

// kickTeams refreshes a host's teams after a local change (join, review).
func (b *Backend) kickTeams(hostID string) {
	b.mu.Lock()
	m := b.mons[hostID]
	b.mu.Unlock()
	if m != nil {
		kick(m.teamK)
	}
}

func (b *Backend) publishTeams() {
	if b.ctx.Err() != nil {
		return
	}
	b.mu.Lock()
	mons := b.monList()
	b.mu.Unlock()
	out := []backend.HostTeam{}
	for _, m := range mons {
		out = append(out, m.hostTeams()...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	b.teamB.publish(out)
}

// hostTeams lists the host's linked teams while its daemon is up.
func (m *hostMon) hostTeams() []backend.HostTeam {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.up {
		return nil
	}
	var out []backend.HostTeam
	for _, st := range m.team.teams {
		ht := backend.HostTeam{HostID: m.id, Status: st}
		if e := m.team.boards[st.Team]; e != nil {
			ht.Board, ht.Updated, ht.Err = e.res, e.updated, e.err
		}
		if e := m.team.asks[st.Team]; e != nil {
			ht.Asks, ht.AsksErr = e.asks, e.err
		}
		if e := m.team.groups[st.Team]; e != nil {
			ht.Groups, ht.GroupsErr = e.res, e.err
		}
		if e := m.team.pending[st.Team]; e != nil {
			ht.Pending, ht.PendingErr = e.res, e.err
		}
		out = append(out, ht)
	}
	return out
}

// runTeams refreshes the teams after kicks (events, reconnects, a new
// watcher), at most once per Options.BoardDebounce, while someone watches.
func (m *hostMon) runTeams() {
	for {
		select {
		case <-m.teamK:
		case <-m.ctx.Done():
			return
		}
		t := time.NewTimer(m.b.opts.BoardDebounce)
		select {
		case <-t.C:
		case <-m.ctx.Done():
			t.Stop()
			return
		}
		select {
		case <-m.teamK:
		default:
		}
		if watching, _ := m.b.teamWatch(); !watching {
			continue
		}
		m.refreshTeams()
	}
}

func (m *hostMon) refreshTeams() {
	m.mu.Lock()
	up, unsupported := m.up, m.team.unsupported
	m.mu.Unlock()
	if !up || unsupported {
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, 20*time.Second)
	defer cancel()
	sts, err := m.b.TeamStatus(ctx, m.id)
	if m.ctx.Err() != nil {
		return
	}
	if err != nil {
		m.mu.Lock()
		// An older daemon (invalid) or a relay device without CapTeam
		// (forbidden): no teams here.
		if code := client.ErrorCode(err); code == proto.CodeInvalid || code == proto.CodeForbidden {
			m.team.unsupported = true
		}
		m.team.teams, m.team.loaded = nil, true
		m.mu.Unlock()
		m.b.log.Debug("team status", "host", m.id, "err", err)
		m.b.publishTeams()
		return
	}
	m.mu.Lock()
	m.team.teams, m.team.loaded = sts, true
	if m.team.boards == nil {
		m.team.boards = map[string]*teamBoardEntry{}
	}
	for name := range m.team.boards {
		linked := false
		for _, st := range sts {
			linked = linked || st.Team == name
		}
		if !linked {
			delete(m.team.boards, name)
		}
	}
	for name := range m.team.asks {
		linked := false
		for _, st := range sts {
			linked = linked || st.Team == name
		}
		if !linked {
			delete(m.team.asks, name)
		}
	}
	for name := range m.team.groups {
		linked := false
		for _, st := range sts {
			linked = linked || st.Team == name
		}
		if !linked {
			delete(m.team.groups, name)
		}
	}
	for name := range m.team.pending {
		admin := false
		for _, st := range sts {
			admin = admin || (st.Team == name && st.Role == team.RoleAdmin)
		}
		if !admin {
			delete(m.team.pending, name)
		}
	}
	m.mu.Unlock()
	m.b.publishTeams() // statuses first: the tab can show before the boards arrive
	asked := false
	for _, st := range sts {
		if st.State == proto.TeamOnline {
			m.refreshTeamAsks(ctx, st.Team)
			m.refreshTeamGroups(ctx, st.Team)
			asked = true
		}
		if st.Role == team.RoleAdmin {
			m.refreshTeamPending(ctx, st.Team)
			asked = true
		}
	}
	if asked {
		m.b.publishTeams()
	}
	if _, boards := m.b.teamWatch(); boards {
		for _, st := range sts {
			m.refreshTeamBoard(ctx, st.Team)
		}
		m.b.publishTeams()
	}
}

func (m *hostMon) refreshTeamBoard(ctx context.Context, name string) {
	m.mu.Lock()
	e := m.team.boards[name]
	if e == nil {
		e = &teamBoardEntry{}
		m.team.boards[name] = e
	}
	since := ""
	if e.res != nil && e.err == "" {
		since = e.res.Digest
	}
	skip := e.unsupported
	view := m.team.views[name]
	m.mu.Unlock()
	if skip {
		return
	}
	res, err := m.b.TeamBoard(ctx, m.id, name, view.scope, view.group, since)
	if m.ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case err != nil:
		e.err = err.Error()
		if code := client.ErrorCode(err); code == proto.CodeInvalid {
			e.unsupported = true
		}
		m.b.log.Debug("team board", "host", m.id, "team", name, "err", err)
	case m.team.views[name] != view:
		// The view changed while asking: the next refresh fetches the new one.
	case res.NotModified && e.res != nil:
		e.err, e.updated = "", time.Now()
	default:
		if res.Members == nil {
			res.Members = []proto.TeamBoardMember{}
		}
		e.res, e.err, e.updated = res, "", time.Now()
	}
}

// Asks waiting for this user: as a reviewer and as the owner of the asking
// agent (the states a decision is expected in).
var (
	reviewerStates = []string{team.AskPendingReviewer}
	ownerStates    = []string{team.AskPendingOwnerPre, team.AskPendingOwner}
)

func (m *hostMon) refreshTeamAsks(ctx context.Context, name string) {
	m.mu.Lock()
	if m.team.asks == nil {
		m.team.asks = map[string]*teamAsksEntry{}
	}
	e := m.team.asks[name]
	if e == nil {
		e = &teamAsksEntry{}
		m.team.asks[name] = e
	}
	skip := e.unsupported
	m.mu.Unlock()
	if skip {
		return
	}
	var all []backend.HostAsk
	var err error
	for _, role := range []struct {
		name   string
		states []string
	}{{backend.AskRoleReviewer, reviewerStates}, {backend.AskRoleOwner, ownerStates}} {
		var got []team.AskInfo
		if got, err = m.b.TeamAsks(ctx, m.id, name, role.name, role.states); err != nil {
			break
		}
		for _, a := range got {
			all = append(all, backend.HostAsk{Role: role.name, AskInfo: a})
		}
	}
	if m.ctx.Err() != nil {
		return
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Created < all[j].Created })
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		e.asks, e.err = nil, err.Error()
		// An older daemon (invalid) or a device without access (forbidden).
		if code := client.ErrorCode(err); code == proto.CodeInvalid || code == proto.CodeForbidden {
			e.unsupported = true
		}
		m.b.log.Debug("team asks", "host", m.id, "team", name, "err", err)
		return
	}
	e.asks, e.err = all, ""
}

func (m *hostMon) refreshTeamGroups(ctx context.Context, name string) {
	m.mu.Lock()
	if m.team.groups == nil {
		m.team.groups = map[string]*teamGroupsEntry{}
	}
	e := m.team.groups[name]
	if e == nil {
		e = &teamGroupsEntry{}
		m.team.groups[name] = e
	}
	skip := e.unsupported
	m.mu.Unlock()
	if skip {
		return
	}
	res, err := m.b.TeamGroups(ctx, m.id, name)
	if m.ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		e.res, e.err = nil, err.Error()
		// A daemon without groups (invalid) or a device without access.
		if code := client.ErrorCode(err); code == proto.CodeInvalid || code == proto.CodeForbidden {
			e.unsupported = true
		}
		m.b.log.Debug("team groups", "host", m.id, "team", name, "err", err)
		return
	}
	e.res, e.err = res, ""
}

// refreshTeamPending reads team_pending for a team this daemon's user
// administers (the lists the admin approves in Ajustes > Equipos).
func (m *hostMon) refreshTeamPending(ctx context.Context, name string) {
	res, err := m.b.TeamPending(ctx, m.id, name)
	if m.ctx.Err() != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.team.pending == nil {
		m.team.pending = map[string]*teamPendingEntry{}
	}
	if err != nil {
		m.team.pending[name] = &teamPendingEntry{err: err.Error()}
		m.b.log.Debug("team pending", "host", m.id, "team", name, "err", err)
		return
	}
	if res.Members == nil {
		res.Members = []proto.TeamPendingMember{}
	}
	if res.Devices == nil {
		res.Devices = []proto.TeamPendingDevice{}
	}
	m.team.pending[name] = &teamPendingEntry{res: res}
}
