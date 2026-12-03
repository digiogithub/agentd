package hub

// Team board (design docs/design/team-channels.md §8, §13; story
// AGED-US-0060). Member daemons feed their joined sessions that have cap
// board with `publish`; `board` answers what the caller may see; the hub
// emits board.changed {digest} (debounced 500 ms, one event per member with
// that member's own digest, only when it changed).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/digiogithub/agentd/internal/hubstore"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// boardDebounce is the delay between a change and board.changed.
const boardDebounce = 500 * time.Millisecond

// boardState is the in-memory mirror of board_sessions (its own lock: never
// held together with Server.mu or chanState.mu).
type boardState struct {
	mu     sync.Mutex
	rows   map[string]map[string]hubstore.BoardRow // user -> session
	timer  *time.Timer
	digest map[string]string // last digest emitted per user
}

func (s *Server) loadBoard(ctx context.Context) error {
	rows, err := s.store.BoardRows(ctx)
	if err != nil {
		return err
	}
	s.bd.mu.Lock()
	defer s.bd.mu.Unlock()
	s.bd.rows = map[string]map[string]hubstore.BoardRow{}
	s.bd.digest = map[string]string{}
	for _, r := range rows {
		if s.bd.rows[r.User] == nil {
			s.bd.rows[r.User] = map[string]hubstore.BoardRow{}
		}
		s.bd.rows[r.User][r.Session] = r
	}
	return nil
}

// cleanText drops control characters and cuts to max runes.
func cleanText(v string, max int) string {
	v = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}
		return r
	}, v)
	if r := []rune(v); len(r) > max {
		v = string(r[:max])
	}
	return v
}

func cleanTasks(in []proto.Task) []proto.Task {
	out := make([]proto.Task, 0, min(len(in), proto.MaxTasks))
	for _, t := range in {
		if len(out) == proto.MaxTasks {
			break
		}
		out = append(out, proto.Task{ID: cleanText(t.ID, 64), Title: cleanText(t.Title, proto.MaxTaskTitle),
			Status: cleanText(t.Status, 16), Note: cleanText(t.Note, proto.MaxTaskNote), Origin: cleanText(t.Origin, 16),
			UpdatedAt: t.UpdatedAt})
	}
	return out
}

// publish replaces the caller's published sessions. Only sessions currently
// joined with cap board are kept; the rest are ignored.
func (s *Server) publish(ctx context.Context, c caller, a team.PublishArgs) (team.PublishResult, error) {
	if len(a.Sessions) > team.MaxJoinedSessions {
		return team.PublishResult{}, proto.Errorf(proto.CodeInvalid, "publish: at most %d sessions", team.MaxJoinedSessions)
	}
	now := s.now()
	var rows []hubstore.BoardRow
	seen := map[string]bool{}
	s.ch.mu.Lock()
	s.ch.init()
	for _, bs := range a.Sessions {
		j := s.ch.get(c.user, bs.Name)
		if j == nil || !j.has(team.CapBoard) || seen[bs.Name] {
			continue
		}
		seen[bs.Name] = true
		tasks, _ := json.Marshal(cleanTasks(bs.Tasks))
		counts, _ := json.Marshal(bs.Counts)
		rows = append(rows, hubstore.BoardRow{User: c.user, Session: bs.Name, Team: s.team, Status: cleanText(bs.Status, 16),
			Attention: bs.Attention, Turn: bs.Turn, Tasks: tasks, Counts: counts, UpdatedAt: now})
	}
	s.ch.mu.Unlock()
	if err := s.store.ReplaceBoard(ctx, c.user, rows); err != nil {
		return team.PublishResult{}, err
	}
	s.bd.mu.Lock()
	if len(rows) == 0 {
		delete(s.bd.rows, c.user)
	} else {
		m := make(map[string]hubstore.BoardRow, len(rows))
		for _, r := range rows {
			m[r.Session] = r
		}
		s.bd.rows[c.user] = m
	}
	s.bd.mu.Unlock()
	s.boardSchedule()
	return team.PublishResult{Accepted: len(rows)}, nil
}

// boardGC drops the rows whose session is no longer joined with cap board
// (leave, a smaller join, a removed member) and schedules board.changed.
func (s *Server) boardGC(ctx context.Context) {
	type key struct{ user, session string }
	var gone []key
	var goneUsers []string
	s.bd.mu.Lock()
	snap := map[string][]string{}
	for u, m := range s.bd.rows {
		for name := range m {
			snap[u] = append(snap[u], name)
		}
	}
	s.bd.mu.Unlock()
	s.ch.mu.Lock()
	s.ch.init()
	for u, names := range snap {
		kept := 0
		for _, name := range names {
			if j := s.ch.get(u, name); j != nil && j.has(team.CapBoard) {
				kept++
			} else {
				gone = append(gone, key{u, name})
			}
		}
		if kept == 0 {
			goneUsers = append(goneUsers, u)
		}
	}
	s.ch.mu.Unlock()
	if len(gone) == 0 {
		return
	}
	for _, g := range gone {
		if err := s.store.DeleteBoardSession(ctx, g.user, g.session); err != nil {
			s.log.Error("hub: drop board row", "user", g.user, "session", g.session, "err", err)
		}
	}
	s.bd.mu.Lock()
	for _, g := range gone {
		delete(s.bd.rows[g.user], g.session)
	}
	for _, u := range goneUsers {
		delete(s.bd.rows, u)
	}
	s.bd.mu.Unlock()
	s.boardSchedule()
}

// boardSchedule arms the debounce timer once.
func (s *Server) boardSchedule() {
	s.bd.mu.Lock()
	defer s.bd.mu.Unlock()
	if s.bd.timer != nil {
		return
	}
	s.bd.timer = time.AfterFunc(boardDebounce, func() {
		s.bd.mu.Lock()
		s.bd.timer = nil
		s.bd.mu.Unlock()
		s.boardEmit()
	})
}

// boardStop cancels a pending emission (Close).
func (s *Server) boardStop() {
	s.bd.mu.Lock()
	defer s.bd.mu.Unlock()
	if s.bd.timer != nil {
		s.bd.timer.Stop()
		s.bd.timer = nil
	}
}

// boardEmit publishes board.changed to every member whose digest changed.
func (s *Server) boardEmit() {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	head := s.head()
	if closed || head == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for i := range head.Members {
		m := &head.Members[i]
		res, err := s.boardFor(ctx, head, m.User, team.BoardQuery{})
		if err != nil {
			return
		}
		s.bd.mu.Lock()
		same := s.bd.digest[m.User] == res.Digest
		s.bd.digest[m.User] = res.Digest
		s.bd.mu.Unlock()
		if !same {
			s.bus.publish(ringEntry{ev: team.Event{Kind: team.EventBoardChanged}, to: m.User}, team.BoardChangedEvent{Digest: res.Digest})
		}
	}
}

// board answers op board for the caller.
func (s *Server) board(ctx context.Context, c caller, a team.BoardArgs) (team.BoardResult, error) {
	head := s.head()
	if head == nil {
		return team.BoardResult{}, proto.Errorf(proto.CodeNotReady, "board: the team has no roster yet")
	}
	if _, ok := head.MemberByUser(c.user); !ok {
		return team.BoardResult{}, proto.Errorf(proto.CodeForbidden, "board: not a member of this team")
	}
	q := team.BoardQuery{Scope: a.Scope, Group: a.Group}
	var qerr error
	s.withGroups(func(gs *team.GroupState) {
		if gs == nil {
			qerr = proto.Errorf(proto.CodeNotReady, "board: the team has no roster yet")
		} else if err := gs.CheckBoardQuery(c.user, q); err != nil {
			qerr = groupErr("board", err)
		}
	})
	if qerr != nil {
		return team.BoardResult{}, qerr
	}
	res, err := s.boardFor(ctx, head, c.user, q)
	if err != nil {
		return res, err
	}
	if a.SinceDigest != "" && a.SinceDigest == res.Digest {
		return team.BoardResult{Scope: res.Scope, Group: res.Group, Groups: res.Groups, Members: []team.BoardMember{},
			Asks: []team.BoardAsk{}, Leases: []team.BoardLease{}, Digest: res.Digest, NotModified: true}, nil
	}
	return res, nil
}

// reviewerNamed reports whether an ask's reviewers JSON names user (a list of
// user names or of objects with a "user" field).
func reviewerNamed(raw json.RawMessage, user string) bool {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return false
	}
	for _, it := range list {
		var name string
		if json.Unmarshal(it, &name) == nil && name == user {
			return true
		}
		var obj struct {
			User string `json:"user"`
		}
		if json.Unmarshal(it, &obj) == nil && obj.User == user {
			return true
		}
	}
	return false
}

// boardFor builds the board a viewer may see under q (already checked with
// GroupState.CheckBoardQuery; design §18.8): GroupState.BoardVisible decides
// per row from the session's group and channels, so a grouped session is
// never visible through a team-wide channel and admins see the whole team
// only with scope team. Asks: admins every open ask, others their own and
// those they review.
func (s *Server) boardFor(ctx context.Context, head *team.RosterBody, viewer string, q team.BoardQuery) (team.BoardResult, error) {
	res := team.BoardResult{Scope: q.Scope, Group: q.Group, Members: []team.BoardMember{}, Asks: []team.BoardAsk{},
		Leases: []team.BoardLease{}}
	if res.Scope == "" {
		res.Scope = team.BoardScopeGroups
	}
	admin := false
	if m, ok := head.MemberByUser(viewer); ok {
		admin = m.IsAdmin()
	}
	type snap struct {
		row      hubstore.BoardRow
		group    string
		channels []string
	}
	s.bd.mu.Lock()
	var all []hubstore.BoardRow
	for _, m := range s.bd.rows {
		for _, r := range m {
			all = append(all, r)
		}
	}
	s.bd.mu.Unlock()
	var rows []snap
	s.ch.mu.Lock()
	s.ch.init()
	for _, r := range all {
		j := s.ch.get(r.User, r.Session)
		if j == nil || !j.has(team.CapBoard) {
			continue
		}
		rows = append(rows, snap{r, j.group, append([]string{}, j.channels...)})
	}
	s.ch.mu.Unlock()
	byUser := map[string][]snap{}
	s.withGroups(func(gs *team.GroupState) {
		if gs == nil {
			return
		}
		res.Groups = gs.GroupsOf(viewer)
		for _, sn := range rows {
			if gs.BoardVisible(viewer, q, sn.row.User, sn.group, sn.channels) {
				byUser[sn.row.User] = append(byUser[sn.row.User], sn)
			}
		}
	})
	if res.Groups == nil {
		res.Groups = []string{}
	}
	users := make([]string, 0, len(byUser))
	for u := range byUser {
		users = append(users, u)
	}
	sort.Strings(users)
	h := sha256.New()
	h.Write([]byte("q" + res.Scope + "\x00" + res.Group + "\x00" + strings.Join(res.Groups, ",") + ";"))
	for _, u := range users {
		bm := team.BoardMember{User: u, Sessions: []team.BoardSession{}}
		if m, ok := head.MemberByUser(u); ok {
			bm.Display = m.Display
		}
		list := byUser[u]
		sort.Slice(list, func(i, j int) bool { return list[i].row.Session < list[j].row.Session })
		h.Write([]byte("u" + u + "\x00"))
		for _, sn := range list {
			r := sn.row
			bs := team.BoardSession{Name: r.Session, Status: r.Status, Attention: r.Attention, Turn: r.Turn,
				Channels: sn.channels, UpdatedAt: r.UpdatedAt.UTC().Format(time.RFC3339), Group: sn.group}
			if json.Unmarshal(r.Tasks, &bs.Tasks) != nil || bs.Tasks == nil {
				bs.Tasks = []proto.Task{}
			}
			_ = json.Unmarshal(r.Counts, &bs.Counts)
			bm.Sessions = append(bm.Sessions, bs)
			h.Write([]byte(r.Session + "\x00" + r.Status + "\x00" + strconv.FormatBool(r.Attention) + "\x00" +
				strconv.FormatUint(r.Turn, 10) + "\x00" + strings.Join(sn.channels, ",") + "\x00" + sn.group + "\x00"))
			h.Write(r.Tasks)
			h.Write(r.Counts)
			h.Write([]byte{';'})
		}
		res.Members = append(res.Members, bm)
	}
	asks, err := s.store.OpenAsksForBoard(ctx)
	if err != nil {
		return res, err
	}
	now := s.now()
	for _, k := range asks {
		if !admin && k.FromUser != viewer && !reviewerNamed(k.Reviewers, viewer) {
			continue
		}
		res.Asks = append(res.Asks, team.BoardAsk{Ask: k.ID, From: k.FromUser + "/" + k.FromSession, To: k.Target,
			State: k.State, AgeS: max(int64(now.Sub(k.CreatedAt).Seconds()), 0)})
		h.Write([]byte("a" + k.ID + "\x00" + k.State + ";"))
	}
	leases, key := s.boardLeases(head)
	res.Leases = leases
	h.Write([]byte(key))
	res.Digest = "d" + hex.EncodeToString(h.Sum(nil)[:8])
	return res, nil
}
