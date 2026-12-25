package daemon

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/digiogithub/agentd/internal/acp"
	"github.com/digiogithub/agentd/internal/acpinstall"
	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/screen"
	"github.com/digiogithub/agentd/internal/session"
)

// acpLaunch: the resolved ACP command and the ACP session id to resume of a
// restored session (restore.go); zero for op run.
type acpLaunch struct {
	cmd    []string
	resume string
}

// runMode decides the launch mode of a run (before resolveRun): mode acp
// needs a harness and no explicit command; "" takes the profile's run_mode
// for a harness run without a command.
func (s *Server) runMode(a proto.RunArgs, al acpLaunch) (string, error) {
	if len(al.cmd) > 0 {
		return proto.RunModeACP, nil
	}
	switch a.Mode {
	case "", proto.RunModeTerminal, proto.RunModeACP:
	default:
		return "", proto.Errorf(proto.CodeInvalid, "run: mode must be %q or %q, got %q", proto.RunModeTerminal, proto.RunModeACP, a.Mode)
	}
	if a.Mode == proto.RunModeTerminal {
		return proto.RunModeTerminal, nil
	}
	explicit := a.Mode == proto.RunModeACP
	if a.Harness == proto.HarnessShell || len(a.Cmd) > 0 {
		if explicit {
			return "", proto.Errorf(proto.CodeInvalid, "run: mode acp starts the harness's acp_cmd: it takes no command and no harness shell")
		}
		return proto.RunModeTerminal, nil
	}
	key := a.Profile
	if key == "" && a.Harness != "" {
		key = filepath.Base(a.Harness)
	}
	if key == "" && a.Target != "" {
		key = "claude" // ResolveRun's default harness
	}
	if key == "" {
		if explicit {
			return "", proto.Errorf(proto.CodeInvalid, "run: mode acp needs a harness")
		}
		return proto.RunModeTerminal, nil
	}
	if explicit {
		return proto.RunModeACP, nil
	}
	return s.Cfg.ACP(key).RunMode, nil
}

// acpCommand resolves the ACP argv of a resolved run (its profile = the
// harness): resolveACP's order, programs looked up like a run command.
func (s *Server) acpCommand(a proto.RunArgs, al acpLaunch) ([]string, error) {
	if len(al.cmd) > 0 {
		return al.cmd, nil
	}
	r, err := resolveACP(s.Cfg, s.ACPDir, a.Profile, a.EnvBase)
	if err != nil {
		return nil, proto.Errorf(proto.CodeInvalid, "run: harness %q cannot start in acp mode: %v", a.Profile, err)
	}
	return r.Argv, nil
}

// resolveACP resolves a harness's ACP command (config.ResolveACPFrom): the
// managed adapter installed under acpDir (`agentd acp install`) when acp_cmd
// names its bin, else acp_cmd on the host, else acp_fallback (npx).
func resolveACP(cfg *config.Config, acpDir, harness string, envBase []string) (config.ACPResolved, error) {
	var managed config.ManagedACP
	if acpDir != "" {
		managed = func(program string) ([]string, string, bool) {
			in, ok := acpinstall.ForProgram(acpDir, program)
			if !ok {
				return nil, "", false
			}
			return in.Command(), in.Version, true
		}
	}
	return config.ResolveACPFrom(cfg.ACP(harness), managed, func(name string) (string, bool) {
		if filepath.IsAbs(name) {
			fi, err := os.Stat(name)
			return name, err == nil && !fi.IsDir() && fi.Mode().Perm()&0o111 != 0
		}
		return findHarness(name, envBase)
	})
}

// acpAdapterVersion is the managed adapter version an ACP argv runs ("" =
// not a managed install).
func (s *Server) acpAdapterVersion(argv []string) string {
	_, v, _ := acpinstall.Owner(s.ACPDir, argv)
	return v
}

// acpMCPServers is agentd's own MCP server for the agent (mailbox, tasks,
// team tools): this daemon's binary with "mcp" and the session's identity.
func acpMCPServers(env map[string]string) []acp.McpServer {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	var vars []acp.EnvVariable
	for _, k := range []string{EnvID, EnvSocket, EnvToken} {
		if v, ok := env[k]; ok {
			vars = append(vars, acp.EnvVariable{Name: k, Value: v})
		}
	}
	return []acp.McpServer{{Name: "agentd", Command: exe, Args: []string{"mcp"}, Env: vars}}
}

// startACP starts a reserved ACP session (the tail of runWith).
func (s *Server) startACP(ctx context.Context, a proto.RunArgs, profile config.Profile, labels, env map[string]string,
	logPath string, created proto.SessionInfo, resume string) (proto.SessionInfo, error) {
	base := s.childBaseEnv(a.EnvBase)
	if filepath.IsAbs(a.Cmd[0]) {
		addPathDir(env, a.EnvBase, filepath.Dir(a.Cmd[0]))
	}
	spec := session.Spec{Name: a.Name, Cwd: a.Cwd, Cmd: a.Cmd, Env: env, LogPath: logPath}
	e := &entry{profile: profile, exitPub: make(chan struct{}), labels: labels}
	e.selfDelivery.Store(a.Delivery == proto.DeliverySelf)
	as, err := acpStart(spec, mergeEnv(base, env), s.Cfg.Run.LogMaxBytes(), s.acpHooks(e, a.Name), acpMCPServers(env))
	s.mu.Lock()
	delete(s.starting, a.Name)
	if err != nil {
		s.mu.Unlock()
		return proto.SessionInfo{}, err
	}
	if s.closing {
		s.mu.Unlock()
		_ = as.Close()
		return proto.SessionInfo{}, proto.Errorf(proto.CodeNotReady, "daemon is shutting down")
	}
	e.acp = as
	e.view = newViewState(s, e, a.Name)
	s.sessions[a.Name] = e
	s.publish(proto.EvSessionCreated, a.Name, created)
	started := created
	started.State, started.Pid, started.StartedAt, started.Labels = session.StateRunning, as.pid, as.startedAt, maps.Clone(labels)
	s.publish(proto.EvSessionStarted, a.Name, started)
	e.view.start()
	s.mu.Unlock()

	s.Log.Info("session started", "name", a.Name, "pid", as.pid, "mode", proto.RunModeACP, "cmd", a.Cmd, "cwd", a.Cwd,
		"profile", profile.Name, "resume", resume != "")
	go s.watchExit(e, a.Name)
	as.begin(resume)
	return s.info(ctx, e), nil
}

// acpHooks wires an ACP session to its entry.
func (s *Server) acpHooks(e *entry, name string) acpHooks {
	return acpHooks{
		input:   e.noteInput,
		plan:    func(p []acp.PlanEntry) { s.acpPlan(name, e, p) },
		ready:   func() { s.kick(name) },
		turnEnd: func() { s.kick(name) },
	}
}

// acpPlan replaces the session's task list with the agent's plan (ids p1..,
// origin acp), unless the agent set its tasks itself through agentd.
func (s *Server) acpPlan(name string, e *entry, plan []acp.PlanEntry) {
	e.mu.Lock()
	own := e.agentTasks
	e.mu.Unlock()
	if own {
		return
	}
	next := make([]proto.Task, 0, len(plan))
	for i, p := range plan {
		if len(next) == proto.MaxTasks {
			break
		}
		title, err := cleanTitle("plan", p.Content)
		if err != nil {
			continue
		}
		st := proto.TaskPending
		switch p.Status {
		case "in_progress":
			st = proto.TaskInProgress
		case "completed":
			st = proto.TaskDone
		}
		next = append(next, proto.Task{ID: fmt.Sprintf("p%d", i+1), Title: title, Status: st})
	}
	if _, _, err := s.tasksSetLocked(name, e, next, time.Now(), proto.TaskOriginACP); err != nil {
		s.Log.Warn("acp plan: task list not updated", "session", name, "err", err)
	}
}

// acpInfo is SessionInfo for an ACP session.
func (s *Server) acpInfo(ctx context.Context, e *entry) proto.SessionInfo {
	a := e.acp
	spec := a.Spec()
	info := proto.SessionInfo{
		Name: a.Name(), State: a.State(), Pid: a.pid, Cwd: spec.Cwd, Cmd: spec.Cmd, Profile: e.profile.Name,
		StartedAt: a.startedAt, LastOutput: a.LastOutput(), Labels: e.labelsCopy(), Tasks: e.taskSummary(),
		Team: s.teamSessionInfo(a.Name()), Mode: proto.RunModeACP, ACP: a.info(),
		Delivery: deliveryOf(e),
	}
	info.ACP.AdapterVersion = s.acpAdapterVersion(spec.Cmd)
	if code, ok := a.ExitCode(); ok {
		info.ExitCode = &code
	} else {
		info.InputState = screen.InputEmpty
	}
	last := info.LastOutput
	if last.IsZero() {
		last = info.StartedAt
	}
	info.IdleMS = time.Since(last).Milliseconds()
	if e.view != nil {
		info.Status, info.Attention, info.Revision, info.Preview, info.Turn = e.view.summary()
	}
	if n, err := s.Store.UnreadCount(ctx, info.Name); err == nil {
		info.Unread = n
	}
	return info
}
