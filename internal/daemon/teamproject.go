package daemon

// Project team memory (AGED-US-0079, plan docs/plans/agentd/team-agents-assign_plan.md B):
// the daemon remembers, per project directory, the team join of the agents
// that ran there ($STATE/team/projects.json). A new agent started by op run
// in such a directory gets a rejoin question (a mailbox question to the human
// with the options Sí, Sí y recordar, No) or, when the project is remembered,
// joins by itself once the team link is online. The answer is a reply to the
// question; it is intercepted (stored quiet, never typed into the agent).

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
)

// teamProjectWait bounds how long an automatic join waits for the link.
var teamProjectWait = 60 * time.Second

const teamProjectPoll = 250 * time.Millisecond

// teamProjectsUpdate loads projects.json, applies fn and saves when fn says
// so (all under projMu).
func (s *Server) teamProjectsUpdate(fn func(f *config.TeamProjectsFile) bool) error {
	root, err := s.teamRoot()
	if err != nil {
		return err
	}
	s.team.projMu.Lock()
	defer s.team.projMu.Unlock()
	f, err := config.LoadTeamProjectsIn(root)
	if err != nil {
		s.Log.Error("team: cannot read projects.json; starting empty", "err", err)
		f = config.TeamProjectsFile{Projects: map[string]config.TeamProject{}, Pending: map[string]config.TeamProjectPending{}}
	}
	if !fn(&f) {
		return nil
	}
	if err := config.SaveTeamProjectsIn(root, f); err != nil {
		s.Log.Error("team: save projects.json", "err", err)
		return err
	}
	return nil
}

func (s *Server) teamProjectsRead() config.TeamProjectsFile {
	var out config.TeamProjectsFile
	_ = s.teamProjectsUpdate(func(f *config.TeamProjectsFile) bool { out = *f; return false })
	return out
}

// teamProjectDir is the project key of a session (its cwd, cleaned).
func (s *Server) teamProjectDir(session string) string {
	e, err := s.lookup(session)
	if err != nil {
		return ""
	}
	d := e.spec().Cwd
	if d == "" || !filepath.IsAbs(d) {
		return ""
	}
	return filepath.Clean(d)
}

// teamProjectRecord remembers a successful join (teamJoinOp).
func (s *Server) teamProjectRecord(j *config.TeamJoin) {
	dir := s.teamProjectDir(j.Session)
	if dir == "" {
		return
	}
	_ = s.teamProjectsUpdate(func(f *config.TeamProjectsFile) bool {
		old, had := f.Projects[dir]
		p := config.TeamProject{Team: j.Team, Group: j.Group, Channels: append([]string{}, j.Channels...),
			Caps: append([]string{}, j.Caps...), Delivery: j.Delivery, Outbound: j.Outbound,
			LastSession: j.Session, UpdatedAt: time.Now().UTC().Truncate(time.Second)}
		if had && old.Team == j.Team {
			p.Remember = old.Remember
		}
		f.Projects[dir] = p
		return true
	})
}

func projectSpec(p config.TeamProject) proto.TeamJoinSpec {
	return proto.TeamJoinSpec{Team: p.Team, Channels: append([]string{}, p.Channels...), Caps: append([]string{}, p.Caps...),
		Delivery: p.Delivery, Outbound: p.Outbound, Group: p.Group}
}

// teamProjectOnRun is the run hook: a session started by op run in a
// remembered project asks (or joins). It never fails the run.
func (s *Server) teamProjectOnRun(info proto.SessionInfo) {
	if info.Cwd == "" || !filepath.IsAbs(info.Cwd) || info.Team != nil {
		return
	}
	dir := filepath.Clean(info.Cwd)
	f := s.teamProjectsRead()
	p, ok := f.Projects[dir]
	if !ok {
		return
	}
	if _, err := s.teamPick(p.Team); err != nil {
		return // team no longer linked
	}
	if p.Remember {
		go s.teamProjectAutoJoin(info.Name, dir, p)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	body := fmt.Sprintf("Este proyecto ha tenido agentes en tu team %s (canales #%s), ¿quieres introducir este agente al team?",
		p.Team, strings.Join(p.Channels, ", #"))
	if p.Group != "" {
		body = fmt.Sprintf("Este proyecto ha tenido agentes en tu team %s y grupo %s, ¿quieres introducir este agente al team y al grupo?",
			p.Team, p.Group)
	}
	m, err := s.Store.Send(ctx, mailbox.Message{Sender: info.Name, Recipient: humanAddr(os.Getuid()),
		Subject: "Team " + p.Team + ": ¿unir este agente?", Body: body, Kind: mailbox.KindQuestion,
		Options: []string{proto.TeamRejoinYes, proto.TeamRejoinYesRemember, proto.TeamRejoinNo}})
	if err != nil {
		s.Log.Warn("team: rejoin question not stored", "session", info.Name, "err", err)
		return
	}
	_ = s.teamProjectsUpdate(func(f *config.TeamProjectsFile) bool {
		f.Pending[strconv.FormatInt(m.ID, 10)] = config.TeamProjectPending{Dir: dir, Session: info.Name}
		return true
	})
	s.Log.Info("team: rejoin question", "id", m.ID, "session", info.Name, "team", p.Team)
	s.publishMailKind(proto.EvMailQueued, m.ID, m.Sender, m.Recipient, m.Kind)
}

// teamProjectAutoJoin joins a remembered project's session once the link is
// online (waits up to teamProjectWait).
func (s *Server) teamProjectAutoJoin(name, dir string, p config.TeamProject) {
	s.teamJoinWhenOnline(name, projectSpec(p), "auto join")
}

// teamJoinWhenOnline joins a running session to a team once the link is
// online, retrying while the join fails for a cause that may pass (link not
// online, not_ready, timeout) for up to teamProjectWait. A failure is logged
// and told to the human as a local message from the session (what names the
// step: "auto join", "rejoin after restore"). Run it in a goroutine.
func (s *Server) teamJoinWhenOnline(name string, spec proto.TeamJoinSpec, what string) {
	fail := func(cause string) {
		s.Log.Warn("team: "+what+" failed", "session", name, "team", spec.Team, "err", cause)
		if s.Store == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		m, err := s.Store.Send(ctx, mailbox.Message{Sender: name, Recipient: humanAddr(os.Getuid()),
			Subject: "Team " + spec.Team + ": " + what + " failed", Body: cause})
		if err == nil {
			s.publishMail(proto.EvMailQueued, m.ID, m.Sender, m.Recipient)
		}
	}
	deadline := time.Now().Add(teamProjectWait)
	var last error
	for {
		if e, err := s.lookup(name); err != nil || e.state() != "running" {
			return // gone or exited: nothing to join
		}
		l, err := s.teamPick(spec.Team)
		if err != nil {
			fail(err.Error())
			return
		}
		if _, err = l.liveTunnel(); err == nil {
			ctx, cancel := context.WithTimeout(context.Background(), teamCallTimeout)
			_, err = s.teamJoinOp(ctx, proto.TeamJoinArgs{Name: name, TeamJoinSpec: spec})
			cancel()
			if err == nil {
				s.Log.Info("team: "+what, "session", name, "team", spec.Team)
				return
			}
			if !isRetryableJoin(err) {
				fail(err.Error())
				return
			}
		}
		last = err
		if time.Now().After(deadline) {
			fail(fmt.Sprintf("team %s link is not online: %v", spec.Team, last))
			return
		}
		time.Sleep(teamProjectPoll)
	}
}

// isRetryableJoin: the link is not ready yet (not a refusal).
func isRetryableJoin(err error) bool {
	c := proto.CodeOf(err)
	return c == proto.CodeNotReady || c == proto.CodeTimeout
}

// normAnswer lowercases, drops accents and collapses spaces.
func normAnswer(s string) string {
	r := strings.NewReplacer("á", "a", "é", "e", "í", "i", "ó", "o", "ú", "u", "ü", "u", "Á", "a", "É", "e", "Í", "i", "Ó", "o", "Ú", "u")
	return strings.Join(strings.Fields(strings.ToLower(r.Replace(s))), " ")
}

// teamProjectPendingOf returns the pending rejoin entry of a message id.
func (s *Server) teamProjectPendingOf(id int64) (config.TeamProjectPending, bool) {
	p, ok := s.teamProjectsRead().Pending[strconv.FormatInt(id, 10)]
	return p, ok
}

// teamProjectAnswer applies the human's answer to a rejoin question. It
// returns a warning text ("" = fine).
func (s *Server) teamProjectAnswer(id int64, pe config.TeamProjectPending, body string) string {
	_ = s.teamProjectsUpdate(func(f *config.TeamProjectsFile) bool {
		delete(f.Pending, strconv.FormatInt(id, 10))
		return true
	})
	var remember bool
	switch normAnswer(body) {
	case "si":
	case "si y recordar":
		remember = true
	default:
		return ""
	}
	p, ok := s.teamProjectsRead().Projects[pe.Dir]
	if !ok {
		return "the project memory of " + pe.Dir + " is gone: the agent was not joined"
	}
	ctx, cancel := context.WithTimeout(context.Background(), teamCallTimeout+5*time.Second)
	defer cancel()
	if _, err := s.teamJoinOp(ctx, proto.TeamJoinArgs{Name: pe.Session, TeamJoinSpec: projectSpec(p)}); err != nil {
		return fmt.Sprintf("joining %s to team %s failed: %v", pe.Session, p.Team, err)
	}
	if remember {
		_ = s.teamProjectsUpdate(func(f *config.TeamProjectsFile) bool {
			if cur, ok := f.Projects[pe.Dir]; ok {
				cur.Remember = true
				f.Projects[pe.Dir] = cur
			}
			return true
		})
	}
	return ""
}

// teamProjectCloseQuiet answers the open rejoin questions picked by sel
// without typing anything into the agent.
func (s *Server) teamProjectCloseQuiet(ids []int64, text string) {
	if len(ids) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for _, id := range ids {
			orig, err := s.Store.Get(ctx, id)
			if err != nil || orig.State == mailbox.StateReplied {
				continue
			}
			m, err := s.Store.ReplyNotify(ctx, orig.Recipient, id, text, false)
			if err != nil {
				continue
			}
			s.publishMail(proto.EvMailDelivered, m.ID, m.Sender, m.Recipient)
			s.pushResolveQuestion(orig.Sender, id)
		}
	}()
}

// teamProjectSessionGone drops the pending questions of an exited or removed
// session (not while the daemon stops: they survive an upgrade).
func (s *Server) teamProjectSessionGone(name string) {
	s.team.mu.Lock()
	stopped := s.team.stopped
	s.team.mu.Unlock()
	if stopped {
		return
	}
	var ids []int64
	_ = s.teamProjectsUpdate(func(f *config.TeamProjectsFile) bool {
		for k, pe := range f.Pending {
			if pe.Session == name {
				if id, err := strconv.ParseInt(k, 10, 64); err == nil {
					ids = append(ids, id)
				}
				delete(f.Pending, k)
			}
		}
		return len(ids) > 0
	})
	s.teamProjectCloseQuiet(ids, "(sesión terminada)")
}

// teamProjectsDropTeam forgets a team's projects (team_unlink) and closes
// the questions that pointed at them.
func (s *Server) teamProjectsDropTeam(teamName string) {
	var ids []int64
	_ = s.teamProjectsUpdate(func(f *config.TeamProjectsFile) bool {
		changed := false
		for dir, p := range f.Projects {
			if p.Team != teamName {
				continue
			}
			delete(f.Projects, dir)
			changed = true
			for k, pe := range f.Pending {
				if pe.Dir == dir {
					if id, err := strconv.ParseInt(k, 10, 64); err == nil {
						ids = append(ids, id)
					}
					delete(f.Pending, k)
				}
			}
		}
		return changed
	})
	s.teamProjectCloseQuiet(ids, "(equipo desvinculado)")
}

// ---- ops ----

func wireProject(dir string, p config.TeamProject) proto.TeamProject {
	return proto.TeamProject{Dir: dir, Team: p.Team, Group: p.Group, Channels: append([]string{}, p.Channels...),
		Caps: append([]string{}, p.Caps...), Delivery: p.Delivery, Outbound: p.Outbound, Remember: p.Remember,
		LastSession: p.LastSession, UpdatedAt: p.UpdatedAt}
}

func (s *Server) teamProjectsOp(a proto.TeamProjectsArgs) (proto.TeamProjectsResult, error) {
	res := proto.TeamProjectsResult{Projects: []proto.TeamProject{}}
	for dir, p := range s.teamProjectsRead().Projects {
		if a.Team == "" || a.Team == p.Team {
			res.Projects = append(res.Projects, wireProject(dir, p))
		}
	}
	sort.Slice(res.Projects, func(i, j int) bool { return res.Projects[i].Dir < res.Projects[j].Dir })
	return res, nil
}

func projectDirArg(op, dir string) (string, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return "", proto.Errorf(proto.CodeInvalid, "%s: dir must be an absolute path", op)
	}
	return filepath.Clean(dir), nil
}

func (s *Server) teamProjectSetOp(a proto.TeamProjectSetArgs) (proto.TeamProject, error) {
	dir, err := projectDirArg(proto.OpTeamProjectSet, a.Dir)
	if err != nil {
		return proto.TeamProject{}, err
	}
	var out config.TeamProject
	found := false
	if err := s.teamProjectsUpdate(func(f *config.TeamProjectsFile) bool {
		p, ok := f.Projects[dir]
		if !ok {
			return false
		}
		found = true
		p.Remember = a.Remember
		p.UpdatedAt = time.Now().UTC().Truncate(time.Second)
		f.Projects[dir] = p
		out = p
		return true
	}); err != nil {
		return proto.TeamProject{}, proto.Errorf(proto.CodeInternal, "%s: %v", proto.OpTeamProjectSet, err)
	}
	if !found {
		return proto.TeamProject{}, proto.Errorf(proto.CodeNotFound, "%s: no remembered project %s", proto.OpTeamProjectSet, dir)
	}
	return wireProject(dir, out), nil
}

func (s *Server) teamProjectForgetOp(a proto.TeamProjectForgetArgs) (proto.TeamProjectForgetResult, error) {
	dir, err := projectDirArg(proto.OpTeamProjectForget, a.Dir)
	if err != nil {
		return proto.TeamProjectForgetResult{}, err
	}
	found := false
	var ids []int64
	if err := s.teamProjectsUpdate(func(f *config.TeamProjectsFile) bool {
		if _, ok := f.Projects[dir]; !ok {
			return false
		}
		found = true
		delete(f.Projects, dir)
		for k, pe := range f.Pending {
			if pe.Dir == dir {
				if id, err := strconv.ParseInt(k, 10, 64); err == nil {
					ids = append(ids, id)
				}
				delete(f.Pending, k)
			}
		}
		return true
	}); err != nil {
		return proto.TeamProjectForgetResult{}, proto.Errorf(proto.CodeInternal, "%s: %v", proto.OpTeamProjectForget, err)
	}
	if !found {
		return proto.TeamProjectForgetResult{}, proto.Errorf(proto.CodeNotFound, "%s: no remembered project %s", proto.OpTeamProjectForget, dir)
	}
	s.teamProjectCloseQuiet(ids, "(proyecto olvidado)")
	return proto.TeamProjectForgetResult{Dir: dir}, nil
}
