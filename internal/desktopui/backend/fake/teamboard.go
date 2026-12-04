package fake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// Valid values of the join spec, as the daemon checks them.
var (
	teamCaps       = []string{"post", "direct", "ask", "resources", "board"}
	teamDeliveries = []string{"mentions", "digest", "all"}
	teamOutbounds  = []string{"auto", "review"}
)

// teamExtras is the board data of a fake team beyond its roster: other
// members' sessions, open asks, leases, the held outbound messages, the
// channels of the roster and the joins of this daemon's sessions.
type teamExtras struct {
	channels []string
	others   []proto.TeamBoardMember
	asks     []proto.TeamBoardAsk
	leases   []proto.TeamBoardLease
	outbox   []proto.TeamOutboxItem
	joined   map[string]*proto.TeamJoinResult // by session name
	hubAsks  []fakeAsk                        // cross asks (SeedTeamAsk)
	groups   []proto.TeamGroup                // team groups (SeedTeamGroups)
}

// TeamJoinCall is one recorded TeamJoin / TeamLeave.
type TeamJoinCall struct {
	HostID string
	Join   *proto.TeamJoinArgs
	Leave  *proto.TeamLeaveArgs
}

// TeamReviewCall is one recorded TeamOutboxReview.
type TeamReviewCall struct {
	HostID string
	ID     int64
	Action string
}

type teamBoardState struct {
	subs     []chan []backend.HostTeam
	extras   map[string]*teamExtras // host + "/" + team
	joins    []TeamJoinCall
	reviews  []TeamReviewCall
	watchers int // WatchTeams consumers asking for boards
	askCalls []TeamAskCall
	askErr   error // returned by the next ask action (FailTeamAsk)
	askSeq   int
	// groupCalls are the recorded group actions; views the board view per
	// host + "/" + team (TeamBoardView).
	groupCalls []TeamGroupCall
	views      map[string]boardView
}

func (t *fakeTeam) key() string { return t.host + "/" + t.st.Team }

func (f *Fake) extrasLocked(t *fakeTeam) *teamExtras {
	if f.teamBoard.extras == nil {
		f.teamBoard.extras = map[string]*teamExtras{}
	}
	x := f.teamBoard.extras[t.key()]
	if x == nil {
		x = &teamExtras{joined: map[string]*proto.TeamJoinResult{}}
		f.teamBoard.extras[t.key()] = x
	}
	return x
}

// SeedTeamBoard replaces the board data of a seeded team (tests): the other
// members' sessions, open asks, leases and the channels of the roster.
func (f *Fake) SeedTeamBoard(hostID, name string, channels []string, others []proto.TeamBoardMember,
	asks []proto.TeamBoardAsk, leases []proto.TeamBoardLease) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return err
	}
	x := f.extrasLocked(t)
	x.channels, x.others, x.asks, x.leases = slices.Clone(channels), slices.Clone(others), slices.Clone(asks), slices.Clone(leases)
	f.syncRosterChannelsLocked(t)
	f.publishLocked()
	return nil
}

// SeedTeamOutbox replaces the held outbound messages of a team (tests).
func (f *Fake) SeedTeamOutbox(hostID, name string, items []proto.TeamOutboxItem) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return err
	}
	f.extrasLocked(t).outbox = slices.Clone(items)
	f.publishLocked()
	return nil
}

// seedTeamBoards gives "acme" on estudio its mockup board: Ana's sessions,
// two channels more than the joined ones, an open ask, one held message and
// pando@agentd already joined to general + backend.
func (f *Fake) seedTeamBoards(now time.Time) {
	t, err := f.teamLocked("estudio", "acme")
	if err != nil {
		return
	}
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	x := f.extrasLocked(t)
	x.channels = []string{"general", "backend", "infra"}
	x.others = []proto.TeamBoardMember{{User: "ana", Display: "Ana", Sessions: []proto.TeamBoardSession{{
		Name: "claude@db", Status: "working", Turn: 9, Channels: []string{"backend"},
		Tasks: []proto.Task{
			{ID: "t1", Title: "Índices de la tabla orders", Status: proto.TaskDone, UpdatedAt: ago(30 * time.Minute)},
			{ID: "t2", Title: "Migración de pedidos", Status: proto.TaskInProgress, UpdatedAt: ago(2 * time.Minute)},
			{ID: "t3", Title: "Limpiar datos de prueba", Status: proto.TaskPending, UpdatedAt: ago(time.Hour)},
		},
		Counts: proto.TaskCounts{Done: 1, InProgress: 1, Pending: 1}, UpdatedAt: ago(2 * time.Minute).UTC().Format(time.RFC3339),
	}, {
		Name: "codex@infra", Status: "waiting", Attention: true, Turn: 3, Channels: []string{"infra", "general"},
		Tasks: []proto.Task{
			{ID: "t1", Title: "Rotar certificados del balanceador", Status: proto.TaskBlocked, Note: "Falta acceso al DNS", UpdatedAt: ago(20 * time.Minute)},
		},
		Counts: proto.TaskCounts{Blocked: 1}, UpdatedAt: ago(20 * time.Minute).UTC().Format(time.RFC3339),
	}}}}
	x.asks = []proto.TeamBoardAsk{{Ask: "a1", From: "ana/claude@db", To: "jose/pando@agentd", State: "open", Age: 540}}
	x.outbox = []proto.TeamOutboxItem{{ID: 7, Team: "acme", Name: "pando@agentd", To: "acme/ana", Subject: "Esquema del buzón",
		Body: "¿Puedes revisar la migración v4 antes de publicarla?", CreatedAt: ago(3 * time.Minute)}}
	f.joinLocked("estudio", t, "pando@agentd", proto.TeamJoinSpec{Channels: []string{"general", "backend"}, Group: "backend"})
}

// joinLocked records a join of a session of this daemon and mirrors it into
// SessionInfo.team (f.mu held).
func (f *Fake) joinLocked(hostID string, t *fakeTeam, name string, spec proto.TeamJoinSpec) *proto.TeamJoinResult {
	x := f.extrasLocked(t)
	res := x.joined[name]
	if res == nil {
		res = &proto.TeamJoinResult{Name: name, Team: t.st.Team, Caps: []string{"post", "board"}, Delivery: "mentions", Outbound: "auto"}
		x.joined[name] = res
	}
	if spec.Group != "" && spec.Group != res.Group {
		// Another group replaces the old one with its channels.
		if res.Group != "" {
			if gi := groupIndex(x.groups, res.Group); gi >= 0 {
				res.Channels = slices.DeleteFunc(res.Channels, func(c string) bool { return slices.Contains(x.groups[gi].Channels, c) })
			}
		}
		res.Group = spec.Group
	}
	for _, c := range spec.Channels {
		if !slices.Contains(res.Channels, c) {
			res.Channels = append(res.Channels, c)
		}
	}
	if len(spec.Caps) > 0 {
		res.Caps = slices.Clone(spec.Caps)
	}
	if spec.Delivery != "" {
		res.Delivery = spec.Delivery
	}
	if spec.Outbound != "" {
		res.Outbound = spec.Outbound
	}
	f.syncTeamInfoLocked(hostID, name, res)
	return res
}

func (f *Fake) syncTeamInfoLocked(hostID, name string, res *proto.TeamJoinResult) {
	for _, r := range f.sessions {
		if r.s.HostID != hostID || r.s.Name != name || r.s.Info == nil {
			continue
		}
		if res == nil || len(res.Channels) == 0 {
			r.s.Info.Team = nil
		} else {
			r.s.Info.Team = &proto.TeamSessionInfo{Team: res.Team, Channels: slices.Clone(res.Channels), Caps: slices.Clone(res.Caps), Group: res.Group}
		}
	}
}

func (f *Fake) agentdSessionLocked(hostID, name string) (*sessRec, error) {
	for _, r := range f.sessions {
		if r.s.HostID == hostID && r.s.Source == backend.SourceAgentd && r.s.Name == name {
			if r.s.Status == "exited" {
				return nil, proto.Errorf(proto.CodeExited, "session %s has exited", name)
			}
			return r, nil
		}
	}
	return nil, proto.Errorf(proto.CodeNotFound, "no such session %q", name)
}

func counts(ts []proto.Task) proto.TaskCounts {
	var c proto.TaskCounts
	for _, t := range ts {
		switch t.Status {
		case proto.TaskPending:
			c.Pending++
		case proto.TaskInProgress:
			c.InProgress++
		case proto.TaskBlocked:
			c.Blocked++
		case proto.TaskDone:
			c.Done++
		case proto.TaskCancelled:
			c.Cancelled++
		}
	}
	return c
}

// teamBoardLocked builds the board of a team: this daemon's user with the
// joined sessions (live statuses and task lists), then the seeded members.
func (f *Fake) teamBoardLocked(t *fakeTeam) proto.TeamBoardResult {
	v := f.teamBoard.views[t.key()]
	res, err := f.teamBoardQueryLocked(t, v.scope, v.group)
	if err != nil {
		// A view the user no longer fits (left the group): the default one.
		res, _ = f.teamBoardQueryLocked(t, "", "")
	}
	return res
}

func (f *Fake) teamBoardQueryLocked(t *fakeTeam, scope, group string) (proto.TeamBoardResult, error) {
	if err := f.checkBoardQueryLocked(t, f.extrasLocked(t), scope, group); err != nil {
		return proto.TeamBoardResult{}, err
	}
	res := f.fullBoardLocked(t)
	f.filterBoardLocked(t, f.extrasLocked(t), &res, scope, group)
	raw, _ := json.Marshal(res)
	sum := sha256.Sum256(raw)
	res.Digest = "t" + hex.EncodeToString(sum[:8])
	return res, nil
}

func (f *Fake) fullBoardLocked(t *fakeTeam) proto.TeamBoardResult {
	x := f.extrasLocked(t)
	res := proto.TeamBoardResult{Team: t.st.Team, Members: []proto.TeamBoardMember{}, Asks: slices.Clone(x.asks), Leases: slices.Clone(x.leases)}
	if res.Asks == nil {
		res.Asks = []proto.TeamBoardAsk{}
	}
	if res.Leases == nil {
		res.Leases = []proto.TeamBoardLease{}
	}
	me := proto.TeamBoardMember{User: t.st.User, Display: t.st.User, Sessions: []proto.TeamBoardSession{}}
	names := make([]string, 0, len(x.joined))
	for n := range x.joined {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		j := x.joined[n]
		if len(j.Channels) == 0 {
			continue
		}
		for _, r := range f.sessions {
			if r.s.HostID != t.host || r.s.Name != n {
				continue
			}
			bs := proto.TeamBoardSession{Name: n, Status: r.s.Status, Attention: r.s.Attention, Tasks: slices.Clone(r.tasks),
				Counts: counts(r.tasks), Channels: slices.Clone(j.Channels), UpdatedAt: r.s.Updated.UTC().Format(time.RFC3339), Group: j.Group}
			if bs.Tasks == nil {
				bs.Tasks = []proto.Task{}
			}
			if r.s.Info != nil {
				bs.Turn = r.s.Info.Turn
			}
			me.Sessions = append(me.Sessions, bs)
		}
	}
	res.Members = append(res.Members, me)
	res.Members = append(res.Members, x.others...)
	raw, _ := json.Marshal(res)
	sum := sha256.Sum256(raw)
	res.Digest = "t" + hex.EncodeToString(sum[:8])
	return res
}

func (f *Fake) hostTeamsLocked() []backend.HostTeam {
	out := []backend.HostTeam{}
	now := time.Now()
	for _, t := range f.teams.teams {
		h := f.hostLocked(t.host)
		if h == nil || h.st.State != backend.HostOnline || !h.st.Host.Allows(backend.CapTeam) {
			continue
		}
		ht := backend.HostTeam{HostID: t.host, Status: backend.TeamStatus{TeamStatus: t.st, HostKey: t.hostKey, HostLabel: t.hostLabel}, Updated: now}
		ht.Asks = f.waitingAsksLocked(t)
		ht.Groups = f.groupsResultLocked(t)
		if t.chain != nil && t.st.Role == team.RoleAdmin {
			ht.Pending = &proto.TeamPendingResult{Members: slices.Clone(t.pendingM), Devices: slices.Clone(t.pendingD)}
			if ht.Pending.Members == nil {
				ht.Pending.Members = []proto.TeamPendingMember{}
			}
			if ht.Pending.Devices == nil {
				ht.Pending.Devices = []proto.TeamPendingDevice{}
			}
		}
		if t.chain != nil {
			b := f.teamBoardLocked(t)
			ht.Board = &b
		}
		out = append(out, ht)
	}
	slices.SortFunc(out, func(a, b backend.HostTeam) int {
		if c := compareStr(a.HostID, b.HostID); c != 0 {
			return c
		}
		return compareStr(a.Status.Team, b.Status.Team)
	})
	return out
}

func compareStr(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// WatchTeams implements backend.Backend. The fake always carries boards.
func (f *Fake) WatchTeams(ctx context.Context, boards bool) <-chan []backend.HostTeam {
	f.mu.Lock()
	defer f.mu.Unlock()
	if boards {
		f.teamBoard.watchers++
		context.AfterFunc(ctx, func() {
			f.mu.Lock()
			f.teamBoard.watchers--
			f.mu.Unlock()
		})
	}
	return watch(ctx, f, &f.teamBoard.subs, f.hostTeamsLocked())
}

// TeamBoardWatchers is how many WatchTeams consumers asked for boards and
// have not stopped (tests: the Panel releases it when it leaves the view).
func (f *Fake) TeamBoardWatchers() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.teamBoard.watchers
}

// TeamBoard implements backend.Backend.
func (f *Fake) TeamBoard(ctx context.Context, hostID, name, scope, group, since string) (*proto.TeamBoardResult, error) {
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
	b, err := f.teamBoardQueryLocked(t, scope, group)
	if err != nil {
		return nil, err
	}
	if since != "" && since == b.Digest {
		return &proto.TeamBoardResult{Team: b.Team, Digest: b.Digest, NotModified: true,
			Members: []proto.TeamBoardMember{}, Asks: []proto.TeamBoardAsk{}, Leases: []proto.TeamBoardLease{}}, nil
	}
	return &b, nil
}

func checkSet(what string, got []string, valid []string) error {
	for _, g := range got {
		if !slices.Contains(valid, g) {
			return proto.Errorf(proto.CodeInvalid, "unknown %s %q", what, g)
		}
	}
	return nil
}

// TeamJoin implements backend.Backend.
func (f *Fake) TeamJoin(ctx context.Context, hostID string, a proto.TeamJoinArgs) (*proto.TeamJoinResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := a
	cp.Channels = slices.Clone(a.Channels)
	f.teamBoard.joins = append(f.teamBoard.joins, TeamJoinCall{HostID: hostID, Join: &cp})
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, a.Team)
	if err != nil {
		return nil, err
	}
	if _, err := f.agentdSessionLocked(hostID, a.Name); err != nil {
		return nil, err
	}
	x := f.extrasLocked(t)
	if len(a.Channels) == 0 {
		return nil, proto.Errorf(proto.CodeInvalid, "no channels given")
	}
	if err := checkSet("channel", a.Channels, x.channels); err != nil {
		return nil, err
	}
	if a.Group != "" {
		gi := groupIndex(x.groups, a.Group)
		if gi < 0 {
			return nil, proto.Errorf(proto.CodeNotFound, "no group %q", a.Group)
		}
		if !slices.Contains(x.groups[gi].Members, t.st.User) {
			return nil, proto.Errorf(proto.CodeForbidden, "you are not in group %q", a.Group)
		}
	}
	// Channels must be team-wide or the (new or current) group's.
	group := a.Group
	if group == "" && x.joined[a.Name] != nil {
		group = x.joined[a.Name].Group
	}
	for _, c := range a.Channels {
		for _, g := range x.groups {
			if slices.Contains(g.Channels, c) && g.Name != group {
				return nil, proto.Errorf(proto.CodeInvalid, "channel %q belongs to group %q", c, g.Name)
			}
		}
	}
	if err := checkSet("cap", a.Caps, teamCaps); err != nil {
		return nil, err
	}
	if a.Delivery != "" && !slices.Contains(teamDeliveries, a.Delivery) {
		return nil, proto.Errorf(proto.CodeInvalid, "unknown delivery %q", a.Delivery)
	}
	if a.Outbound != "" && !slices.Contains(teamOutbounds, a.Outbound) {
		return nil, proto.Errorf(proto.CodeInvalid, "unknown outbound %q", a.Outbound)
	}
	res := *f.joinLocked(hostID, t, a.Name, a.TeamJoinSpec)
	f.publishLocked()
	return &res, nil
}

// TeamLeave implements backend.Backend.
func (f *Fake) TeamLeave(ctx context.Context, hostID, name, tm string, channels []string) (*proto.TeamJoinResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.teamBoard.joins = append(f.teamBoard.joins, TeamJoinCall{HostID: hostID,
		Leave: &proto.TeamLeaveArgs{Name: name, Team: tm, Channels: slices.Clone(channels)}})
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, tm)
	if err != nil {
		return nil, err
	}
	if _, err := f.agentdSessionLocked(hostID, name); err != nil {
		return nil, err
	}
	x := f.extrasLocked(t)
	res := x.joined[name]
	if res == nil {
		return nil, proto.Errorf(proto.CodeNotFound, "session %s has not joined team %s", name, t.st.Team)
	}
	if len(channels) == 0 {
		res.Channels = nil
	} else {
		res.Channels = slices.DeleteFunc(res.Channels, func(c string) bool { return slices.Contains(channels, c) })
	}
	out := *res
	out.Channels = slices.Clone(res.Channels)
	if out.Channels == nil {
		out.Channels = []string{}
	}
	if len(res.Channels) == 0 {
		delete(x.joined, name)
	}
	f.syncTeamInfoLocked(hostID, name, res)
	f.publishLocked()
	return &out, nil
}

// TeamRoster implements backend.Backend.
func (f *Fake) TeamRoster(ctx context.Context, hostID, name string) (*proto.TeamRosterResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	if _, err := f.agentdSessionLocked(hostID, name); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, "")
	if err != nil {
		return nil, err
	}
	if t.chain == nil {
		return nil, proto.Errorf(proto.CodeNotReady, "team %s: no roster yet", t.st.Team)
	}
	x := f.extrasLocked(t)
	if x.joined[name] == nil {
		// As the daemon: team_roster answers only joined sessions.
		return nil, proto.Errorf(proto.CodeForbidden, "not joined to a team")
	}
	res := &proto.TeamRosterResult{Team: t.st.Team, User: t.st.User, Name: name, Channels: []string{}, Caps: []string{},
		Delivery: "mentions", Outbound: "auto", Members: []proto.TeamRosterMember{}, TeamChannels: slices.Clone(x.channels)}
	if j := x.joined[name]; j != nil {
		res.Channels, res.Caps, res.Delivery, res.Outbound = slices.Clone(j.Channels), slices.Clone(j.Caps), j.Delivery, j.Outbound
		res.Group = j.Group
		if gi := groupIndex(x.groups, j.Group); gi >= 0 {
			res.GroupChannels = slices.Clone(x.groups[gi].Channels)
		}
	}
	for _, m := range t.chain.Head().Body.Members {
		res.Members = append(res.Members, proto.TeamRosterMember{User: m.User, Display: m.Display, Role: m.Role, Areas: m.Areas})
	}
	return res, nil
}

// TeamOutbox implements backend.Backend.
func (f *Fake) TeamOutbox(ctx context.Context, hostID, name string) (*proto.TeamOutboxResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, name)
	if err != nil {
		return nil, err
	}
	return &proto.TeamOutboxResult{Items: append([]proto.TeamOutboxItem{}, f.extrasLocked(t).outbox...)}, nil
}

// TeamOutboxReview implements backend.Backend.
func (f *Fake) TeamOutboxReview(ctx context.Context, hostID string, id int64, action string) (*proto.TeamOutboxReviewResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.teamBoard.reviews = append(f.teamBoard.reviews, TeamReviewCall{HostID: hostID, ID: id, Action: action})
	if err := f.allowTeamLocked(hostID); err != nil {
		return nil, err
	}
	if action != proto.TeamReviewApprove && action != proto.TeamReviewDrop {
		return nil, proto.Errorf(proto.CodeInvalid, "unknown action %q", action)
	}
	for _, t := range f.teams.teams {
		if t.host != hostID {
			continue
		}
		x := f.extrasLocked(t)
		for i, it := range x.outbox {
			if it.ID != id {
				continue
			}
			x.outbox = slices.Delete(x.outbox, i, i+1)
			state := "failed"
			if action == proto.TeamReviewApprove {
				state = "pending"
			}
			f.publishLocked()
			return &proto.TeamOutboxReviewResult{ID: id, TeamState: state}, nil
		}
	}
	return nil, proto.Errorf(proto.CodeNotFound, "no held message %d", id)
}

// TeamJoinCalls returns the recorded TeamJoin / TeamLeave calls.
func (f *Fake) TeamJoinCalls() []TeamJoinCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.teamBoard.joins)
}

// TeamReviews returns the recorded TeamOutboxReview calls.
func (f *Fake) TeamReviews() []TeamReviewCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.teamBoard.reviews)
}
