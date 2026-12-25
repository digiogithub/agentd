package daemon

import (
	"os"
	"syscall"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/session"
)

// A registry entry holds exactly one of a PTY session (entry.sess), an ACP
// session (entry.acp) or an external session (entry.ext, external.go). Ops
// that apply to every kind go through these helpers; PTY-only paths (attach,
// type, dump of the screen, act keys...) check isExternal and isACP first and
// refuse with errExternalNoTerminal / errNoTerminal.

// isACP reports whether the entry is an ACP session.
func (e *entry) isACP() bool { return e.acp != nil }

// isExternal reports whether the entry is an external session.
func (e *entry) isExternal() bool { return e.ext != nil }

func (e *entry) name() string {
	if e.ext != nil {
		return e.ext.name
	}
	if e.acp != nil {
		return e.acp.Name()
	}
	return e.sess.Name()
}

// state is session.StateRunning or session.StateExited.
func (e *entry) state() string {
	if e.ext != nil {
		return e.ext.state()
	}
	if e.acp != nil {
		return e.acp.State()
	}
	return e.sess.State()
}

func (e *entry) pid() int {
	if e.ext != nil {
		return e.ext.pid
	}
	if e.acp != nil {
		return e.acp.pid
	}
	return e.sess.Pid()
}

// spec is the launch spec (Cmd, Cwd, Env with the session's AGENTD_TOKEN).
func (e *entry) spec() session.Spec {
	if e.ext != nil {
		return e.ext.spec()
	}
	if e.acp != nil {
		return e.acp.Spec()
	}
	return e.sess.Spec()
}

func (e *entry) done() <-chan struct{} {
	if e.ext != nil {
		return e.ext.done
	}
	if e.acp != nil {
		return e.acp.done
	}
	return e.sess.Done()
}

func (e *entry) exitCode() (int, bool) {
	if e.ext != nil {
		return e.ext.exitResult()
	}
	if e.acp != nil {
		return e.acp.ExitCode()
	}
	return e.sess.ExitCode()
}

func (e *entry) startedAt() time.Time {
	if e.ext != nil {
		return e.ext.startedAt
	}
	if e.acp != nil {
		return e.acp.StartedAt()
	}
	return e.sess.StartedAt()
}

// closeSession ends the child (daemon shutdown) and waits for it. An
// external session only ends in the registry.
func (e *entry) closeSession() error {
	if e.ext != nil {
		// Not our child: the daemon stopping never signals it; the session
		// only ends here (the process re-registers with the next daemon).
		e.ext.end(-1)
		return nil
	}
	if e.acp != nil {
		return e.acp.Close()
	}
	return e.sess.Close()
}

// signal sends sig to the session's child. An ACP session's SIGTERM is the
// graceful stop (cancel, close stdin, SIGTERM the group, SIGKILL after 3 s).
func (e *entry) signal(sig os.Signal) error {
	if e.ext != nil {
		return e.ext.signal(sig)
	}
	if e.acp != nil {
		s, _ := sig.(syscall.Signal)
		return e.acp.Terminate(s)
	}
	return e.sess.Signal(sig)
}

// markAgentTasks records that the agent wrote its task list itself through
// agentd (then ACP plan updates leave the list alone).
func (e *entry) markAgentTasks() {
	e.mu.Lock()
	e.agentTasks = true
	e.mu.Unlock()
}

// errNoTerminal refuses a PTY-only op on an ACP session.
func errNoTerminal(op, name string) error {
	return proto.Errorf(proto.CodeInvalid, "%s: session %q is an acp session and has no terminal (read it with agentd chat or view, drive it with agentd act)", op, name)
}
