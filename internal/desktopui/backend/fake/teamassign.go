package fake

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// MessageAssignCall is one recorded TeamMessageAssign.
type MessageAssignCall struct {
	HostID   string
	ID       int64
	Session  string
	Channels []string
}

// ProjectCall is one recorded project memory change: Op "set" (Remember) or
// "forget".
type ProjectCall struct {
	HostID, Dir, Op string
	Remember        bool
}

// assignState is the fake's team messages and project memory (f.mu guards it).
type assignState struct {
	messages  map[string][]proto.BoardTeamMessage // per host
	projects  map[string][]proto.TeamProject      // per host
	assigned  []MessageAssignCall
	dismissed []string // host/id
	proj      []ProjectCall
	// unsupported makes the assign / project ops answer like an older daemon.
	unsupported bool
}

// TeamMessageID is the id of the seeded team message.
const TeamMessageID int64 = 301

// SeedTeamMessageDefault is a team message of the mockups (from ana of
// "acme"); tests and dev runs add it with SeedTeamMessage.
func SeedTeamMessageDefault(now time.Time) proto.BoardTeamMessage {
	return proto.BoardTeamMessage{ID: TeamMessageID, Team: "acme", From: "team:acme/ana/claude@db", FromUser: "ana", FromSession: "claude@db",
		Subject: "Migración de pedidos", Body: "¿Puedes revisar los índices nuevos de orders antes de que lance la migración?",
		CreatedAt: now.Add(-6 * time.Minute)}
}

// seedAssign gives "estudio" one remembered project; there are no team
// messages until SeedTeamMessage adds one.
func (f *Fake) seedAssign(now time.Time) {
	f.assign.messages = map[string][]proto.BoardTeamMessage{}
	f.assign.projects = map[string][]proto.TeamProject{"estudio": {{
		Dir: "~/src/webapp", Team: "acme", Group: "backend", Channels: []string{"backend"}, Caps: []string{"post", "board"},
		Remember: true, LastSession: "claude@webapp", UpdatedAt: now.Add(-26 * time.Hour)}}}
}

// SeedTeamMessage adds an unread team message to a host's board (tests).
func (f *Fake) SeedTeamMessage(hostID string, m proto.BoardTeamMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now()
	}
	f.assign.messages[hostID] = append(f.assign.messages[hostID], m)
	f.publishLocked()
}

// SetAssignUnsupported makes the team message and project ops fail like a
// daemon that predates them.
func (f *Fake) SetAssignUnsupported(v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.assign.unsupported = v
}

// MessageAssignCalls returns the recorded TeamMessageAssign calls.
func (f *Fake) MessageAssignCalls() []MessageAssignCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.assign.assigned)
}

// MessageDismissed returns the recorded dismissals ("host/id").
func (f *Fake) MessageDismissed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.assign.dismissed)
}

// ProjectCalls returns the recorded project memory changes.
func (f *Fake) ProjectCalls() []ProjectCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.assign.proj)
}

func (f *Fake) teamMessagesLocked(hostID string) []proto.BoardTeamMessage {
	return slices.Clone(f.assign.messages[hostID])
}

func (f *Fake) assignGateLocked(hostID string) error {
	if err := f.allowTeamLocked(hostID); err != nil {
		return err
	}
	if f.assign.unsupported {
		return proto.Errorf(proto.CodeInvalid, "unknown op")
	}
	return nil
}

// TeamMessageAssign implements backend.Backend: the message leaves the board,
// the session joins the message's team when it is not in it (channels, else
// the project memory's, else the first channel of the roster).
func (f *Fake) TeamMessageAssign(ctx context.Context, hostID string, id int64, session string, channels []string) (*proto.TeamMessageAssignResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.assign.assigned = append(f.assign.assigned, MessageAssignCall{HostID: hostID, ID: id, Session: session, Channels: slices.Clone(channels)})
	if err := f.assignGateLocked(hostID); err != nil {
		return nil, err
	}
	if !f.hostLocked(hostID).st.Host.Allows(backend.CapOperate) {
		return nil, proto.Errorf(proto.CodeForbidden, "no operate scope for this device")
	}
	i := slices.IndexFunc(f.assign.messages[hostID], func(m proto.BoardTeamMessage) bool { return m.ID == id })
	if i < 0 {
		return nil, proto.Errorf(proto.CodeNotFound, "no such team message %d", id)
	}
	msg := f.assign.messages[hostID][i]
	if _, err := f.agentdSessionLocked(hostID, session); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, msg.Team)
	if err != nil {
		return nil, err
	}
	x := f.extrasLocked(t)
	res := &proto.TeamMessageAssignResult{ID: id, Session: session}
	if j := x.joined[session]; j != nil {
		res.Channels = slices.Clone(j.Channels)
	} else {
		chs := slices.Clone(channels)
		spec := proto.TeamJoinSpec{Team: msg.Team}
		if len(chs) == 0 {
			// The project memory of the session's directory, like the daemon.
			if r, err := f.agentdSessionLocked(hostID, session); err == nil && r.s.Info != nil {
				for _, p := range f.assign.projects[hostID] {
					if p.Dir == r.s.Info.Cwd && p.Team == msg.Team {
						chs, spec.Group = slices.Clone(p.Channels), p.Group
					}
				}
			}
		}
		if len(chs) == 0 && len(x.channels) > 0 {
			chs = []string{x.channels[0]}
		}
		if len(chs) == 0 {
			return nil, proto.Errorf(proto.CodeInvalid, "no channels given")
		}
		spec.Channels, spec.Caps = chs, []string{"post", "board", "direct"}
		j := f.joinLocked(hostID, t, session, spec)
		res.Joined, res.Channels = true, slices.Clone(j.Channels)
	}
	f.assign.messages[hostID] = slices.Delete(f.assign.messages[hostID], i, i+1)
	f.publishLocked()
	return res, nil
}

// TeamMessageDismiss implements backend.Backend.
func (f *Fake) TeamMessageDismiss(ctx context.Context, hostID string, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.assign.dismissed = append(f.assign.dismissed, hostID+"/"+strconv.FormatInt(id, 10))
	if err := f.assignGateLocked(hostID); err != nil {
		return err
	}
	i := slices.IndexFunc(f.assign.messages[hostID], func(m proto.BoardTeamMessage) bool { return m.ID == id })
	if i < 0 {
		return proto.Errorf(proto.CodeNotFound, "no such team message %d", id)
	}
	f.assign.messages[hostID] = slices.Delete(f.assign.messages[hostID], i, i+1)
	f.publishLocked()
	return nil
}

// TeamProjects implements backend.Backend.
func (f *Fake) TeamProjects(ctx context.Context, hostID, team string) ([]proto.TeamProject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.assignGateLocked(hostID); err != nil {
		return nil, err
	}
	out := []proto.TeamProject{}
	for _, p := range f.assign.projects[hostID] {
		if team == "" || p.Team == team {
			p.Channels = slices.Clone(p.Channels)
			out = append(out, p)
		}
	}
	return out, nil
}

// TeamProjectSet implements backend.Backend.
func (f *Fake) TeamProjectSet(ctx context.Context, hostID, dir string, remember bool) (*proto.TeamProject, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.assign.proj = append(f.assign.proj, ProjectCall{HostID: hostID, Dir: dir, Op: "set", Remember: remember})
	if err := f.assignGateLocked(hostID); err != nil {
		return nil, err
	}
	ps := f.assign.projects[hostID]
	for i := range ps {
		if ps[i].Dir == dir {
			ps[i].Remember = remember
			p := ps[i]
			f.publishLocked()
			return &p, nil
		}
	}
	return nil, proto.Errorf(proto.CodeNotFound, "no remembered project %q", dir)
}

// TeamProjectForget implements backend.Backend.
func (f *Fake) TeamProjectForget(ctx context.Context, hostID, dir string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.assign.proj = append(f.assign.proj, ProjectCall{HostID: hostID, Dir: dir, Op: "forget"})
	if err := f.assignGateLocked(hostID); err != nil {
		return err
	}
	ps := f.assign.projects[hostID]
	i := slices.IndexFunc(ps, func(p proto.TeamProject) bool { return p.Dir == dir })
	if i < 0 {
		return proto.Errorf(proto.CodeNotFound, "no remembered project %q", dir)
	}
	f.assign.projects[hostID] = slices.Delete(ps, i, i+1)
	f.publishLocked()
	return nil
}

// TeamAgents implements backend.Backend: this daemon's joined sessions and the
// other members' sessions of the team board.
func (f *Fake) TeamAgents(ctx context.Context, hostID, tm string) (*proto.TeamAgentsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.assignGateLocked(hostID); err != nil {
		return nil, err
	}
	t, err := f.teamLocked(hostID, tm)
	if err != nil {
		return nil, err
	}
	x := f.extrasLocked(t)
	out := &proto.TeamAgentsResult{Team: t.st.Team, Agents: []proto.TeamAgent{}}
	for name, j := range x.joined {
		out.Agents = append(out.Agents, proto.TeamAgent{User: t.st.User, Session: name, Address: "team:" + t.st.Team + "/" + t.st.User + "/" + name,
			Channels: slices.Clone(j.Channels), Caps: slices.Clone(j.Caps), Group: j.Group, Status: "idle"})
	}
	for _, m := range x.others {
		for _, s := range m.Sessions {
			out.Agents = append(out.Agents, proto.TeamAgent{User: m.User, Display: m.Display, Session: s.Name,
				Address: "team:" + t.st.Team + "/" + m.User + "/" + s.Name, Channels: slices.Clone(s.Channels), Status: s.Status, Attention: s.Attention})
		}
	}
	slices.SortFunc(out.Agents, func(a, b proto.TeamAgent) int {
		if a.User != b.User {
			if a.User < b.User {
				return -1
			}
			return 1
		}
		if a.Session < b.Session {
			return -1
		}
		if a.Session > b.Session {
			return 1
		}
		return 0
	})
	return out, nil
}

// SeedQuestion adds an open mailbox question asked by an agentd session (tests:
// the daemon's rejoin question).
func (f *Fake) SeedQuestion(hostID, session string, q proto.BoardQuestion) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if q.CreatedAt.IsZero() {
		q.CreatedAt = time.Now()
	}
	for _, r := range f.sessions {
		if r.s.HostID == hostID && r.s.Name == session {
			r.questions = append(r.questions, q)
		}
	}
	f.publishLocked()
}
