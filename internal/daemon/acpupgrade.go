package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/digiogithub/agentd/internal/acp"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/session"
)

// In-place upgrade of an ACP session (upgrade.go): the agent's pipes are
// passed by number like a PTY master, with the acp.Conn state (next id,
// calls without an answer, partial line) and the folded acp.State. A prompt
// in flight is answered to the next daemon, whose Conn hands the answer to
// onOrphan: the turn ends there.

// handoffACP is the ACP part of a handoffSession (FD is -1 for these).
type handoffACP struct {
	Spec      session.Spec          `json:"spec"` // with the AGENTD_TOKEN: the handoff file is private
	Pid       int                   `json:"pid"`
	StartedAt time.Time             `json:"started_at"`
	StdinFD   int                   `json:"stdin_fd"`
	StdoutFD  int                   `json:"stdout_fd"`
	StderrFD  int                   `json:"stderr_fd"`
	Conn      acp.ConnState         `json:"conn"`
	State     json.RawMessage       `json:"state"`
	Phase     string                `json:"phase"`
	SessionID string                `json:"session_id,omitempty"`
	Agent     *proto.ACPAgent       `json:"agent,omitempty"`
	Caps      acp.AgentCapabilities `json:"caps"`
	Prompting bool                  `json:"prompting,omitempty"`
	PromptSeq uint64                `json:"prompt_seq,omitempty"`
	Resumed   bool                  `json:"resumed,omitempty"`
	LastOut   time.Time             `json:"last_output"`
	Exited    bool                  `json:"exited,omitempty"`
	ExitCode  int                   `json:"exit_code,omitempty"`
	// AgentTasks: the agent set its own task list (plan updates ignored).
	AgentTasks bool `json:"agent_tasks,omitempty"`
}

// acpDetachTimeout bounds the wait for the readers to stop.
const acpDetachTimeout = 5 * time.Second

// detach stops reading (read deadlines: unread output stays in the pipes)
// and captures the session for the next daemon. After it the session must
// not be used.
func (a *acpSession) detach() (*handoffACP, error) {
	h := &handoffACP{Spec: a.Spec(), Pid: a.pid, StartedAt: a.startedAt, StdinFD: -1, StdoutFD: -1, StderrFD: -1}
	select {
	case <-a.done:
	default:
		a.detaching.Store(true)
		_ = a.stdout.SetReadDeadline(time.Now())
		_ = a.stderr.SetReadDeadline(time.Now())
		for _, ch := range []<-chan struct{}{a.conn.Done(), a.stderrDone} {
			select {
			case <-ch:
			case <-time.After(acpDetachTimeout):
				return nil, errors.New("acp: reader did not stop")
			}
		}
		cs, err := a.conn.Export()
		if err != nil {
			return nil, err
		}
		h.Conn = cs
		fds := []*int{&h.StdinFD, &h.StdoutFD, &h.StderrFD}
		for i, f := range []*os.File{a.stdin, a.stdout, a.stderr} {
			fd, err := inheritableFD(f)
			if err != nil {
				for _, p := range fds[:i] {
					_ = syscall.Close(*p)
				}
				return nil, fmt.Errorf("acp: pass descriptor: %w", err)
			}
			*fds[i] = fd
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	st, err := a.st.MarshalJSON()
	if err != nil {
		return nil, err
	}
	h.State, h.Phase, h.SessionID, h.Agent, h.Caps = st, a.phase, a.sid, a.agent, a.caps
	h.Prompting, h.PromptSeq, h.Resumed, h.LastOut = a.prompting, a.promptSeq, a.resumed, a.lastOutput
	h.Exited, h.ExitCode = a.exited, a.exitCode
	return h, nil
}

// acpAdopt rebuilds a handed-over ACP session in this daemon.
func acpAdopt(h *handoffACP, logMax int64, hooks acpHooks) (*acpSession, error) {
	st := acp.NewState()
	if len(h.State) > 0 {
		if err := st.UnmarshalJSON(h.State); err != nil {
			return nil, fmt.Errorf("acp state: %w", err)
		}
	}
	a := &acpSession{
		spec: h.Spec, pid: h.Pid, startedAt: h.StartedAt, hooks: hooks, mcp: acpMCPServers(h.Spec.Env),
		st: st, phase: h.Phase, sid: h.SessionID, agent: h.Agent, caps: h.Caps,
		prompting: h.Prompting, promptSeq: h.PromptSeq, resumed: h.Resumed, lastOutput: h.LastOut,
		changed: make(chan struct{}), done: make(chan struct{}),
	}
	if h.Exited || h.StdinFD < 0 {
		a.exited, a.exitCode = true, h.ExitCode
		a.log = openACPLog("", 0)
		close(a.done)
		return a, nil
	}
	for _, fd := range []int{h.StdinFD, h.StdoutFD, h.StderrFD} {
		syscall.CloseOnExec(fd)
	}
	a.stdin = os.NewFile(uintptr(h.StdinFD), "acp-stdin")
	a.stdout = os.NewFile(uintptr(h.StdoutFD), "acp-stdout")
	a.stderr = os.NewFile(uintptr(h.StderrFD), "acp-stderr")
	proc, err := os.FindProcess(h.Pid)
	if err != nil {
		closeFiles(a.stdin, a.stdout, a.stderr)
		return nil, err
	}
	a.proc = proc
	a.log = openACPLog(h.Spec.LogPath, logMax)
	a.connect(h.Conn)
	go a.readStderr()
	go a.wait()
	return a, nil
}

// acpHandoffEntry captures an ACP registry entry (step 3 of upgrade).
func (s *Server) acpHandoffEntry(e *entry) (handoffSession, error) {
	h, err := e.acp.detach()
	if err != nil {
		return handoffSession{}, err
	}
	e.mu.Lock()
	h.AgentTasks = e.agentTasks
	e.mu.Unlock()
	hs := s.handoffEntry(e, session.State{Spec: session.Spec{Name: h.Spec.Name}, Exited: h.Exited}, -1)
	hs.ACP = h
	return hs, nil
}

// adoptACP registers a handed-over ACP session (restoreSessions).
func (s *Server) adoptACP(hs handoffSession) error {
	h := hs.ACP
	name := h.Spec.Name
	profile := s.Cfg.Profile(hs.Profile)
	e := &entry{profile: profile, exitPub: make(chan struct{}), labels: hs.Labels, agentTasks: h.AgentTasks}
	e.selfDelivery.Store(hs.SelfDelivery)
	a, err := acpAdopt(h, s.Cfg.Run.LogMaxBytes(), s.acpHooks(e, name))
	if err != nil {
		for _, fd := range []int{h.StdinFD, h.StdoutFD, h.StderrFD} {
			if fd >= 0 {
				_ = syscall.Close(fd)
			}
		}
		return err
	}
	e.acp = a
	e.tasks = taskList{tasks: hs.Tasks, rev: hs.TasksRev}
	e.turns.records = hs.Turns
	e.view = newViewState(s, e, name)
	e.view.att, e.view.turn, e.view.acpSeen = hs.Attention, hs.Turn, h.PromptSeq
	s.mu.Lock()
	s.sessions[name] = e
	e.view.start()
	s.mu.Unlock()
	if a.exited {
		close(e.exitPub)
	} else {
		go s.watchExit(e, name)
	}
	s.Log.Info("session adopted", "name", name, "pid", a.pid, "mode", proto.RunModeACP, "state", a.State(),
		"prompting", h.Prompting)
	return nil
}
