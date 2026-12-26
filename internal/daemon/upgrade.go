package daemon

// In-place upgrade (op upgrade, plan docs/plans/agentd/daemon-upgrade_plan.md):
// the daemon execs a new binary in the same process and hands it every
// session. exec(2) keeps the pid, the children and the descriptors without
// FD_CLOEXEC, so the agents never notice: their PTY masters, the listening
// socket and the daemon lock are passed by number in a handoff file, itself an
// unlinked private file passed by descriptor (AGENTD_HANDOFF_FD).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/inject"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/screen"
	"github.com/digiogithub/agentd/internal/session"
)

// HandoffVersion is the handoff format this daemon writes and reads. A binary
// is only exec'ed if `<binary> daemon handoff-version` lists it.
const HandoffVersion = 1

// EnvHandoffFD names the descriptor of the handoff file in the new daemon.
const EnvHandoffFD = "AGENTD_HANDOFF_FD"

// PrevBinaryName is the copy of the running binary kept for the fallback.
const PrevBinaryName = "daemon-prev"

// upgradeLockWait bounds the wait for a session's input lock (an act or a
// delivery in progress) before the upgrade gives up.
const upgradeLockWait = 10 * time.Second

// handoff is the file passed to the next daemon.
type handoff struct {
	Version    int    `json:"version"`
	FromPid    int    `json:"from_pid"`
	FromVer    string `json:"from_version"`
	ListenerFD int    `json:"listener_fd"`
	LockFD     int    `json:"lock_fd"`
	// Prev is the copy of the binary that wrote this file: the new daemon
	// execs it when it cannot use the handoff ("" = no fallback).
	Prev     string           `json:"prev,omitempty"`
	Fallback bool             `json:"fallback,omitempty"` // this exec is already the fallback
	Sessions []handoffSession `json:"sessions"`
}

// handoffSession is one registry entry. FD is -1 for an exited session.
type handoffSession struct {
	State     session.State      `json:"state"`
	FD        int                `json:"fd"`
	Profile   string             `json:"profile"`
	BaseCols  uint16             `json:"base_cols"`
	BaseRows  uint16             `json:"base_rows"`
	Restore   bool               `json:"restore"`
	Labels    map[string]string  `json:"labels,omitempty"`
	Tasks     []proto.Task       `json:"tasks,omitempty"`
	TasksRev  uint64             `json:"tasks_rev,omitempty"`
	Turns     []proto.TurnRecord `json:"turns,omitempty"`
	Turn      uint64             `json:"turn,omitempty"`
	Attention screen.Attention   `json:"attention"`
	// ACP is set for an ACP session (acpupgrade.go); State then only names
	// it and FD is -1.
	ACP *handoffACP `json:"acp,omitempty"`
	// External is set for an external session (external.go); State then
	// only names it and FD is -1.
	External *handoffExternal `json:"external,omitempty"`
	// SelfDelivery: session_delivery self (the session takes its mail).
	SelfDelivery bool `json:"self_delivery,omitempty"`
}

// upgradeOp answers op upgrade and schedules the handoff once the answer is
// on its way (serveConn calls upgradeAfterReply). Humans on the socket only.
func (s *Server) upgradeOp(who caller, a proto.UpgradeArgs) (proto.UpgradeResult, error) {
	if who.session || who.dev != nil {
		return proto.UpgradeResult{}, proto.Errorf(proto.CodeForbidden, "upgrade: only a human on the daemon's socket may upgrade it")
	}
	bin := a.Binary
	if bin == "" {
		exe, err := os.Executable() // Linux strips the " (deleted)" of a replaced file
		if err != nil {
			return proto.UpgradeResult{}, proto.Errorf(proto.CodeInternal, "upgrade: find own binary: %v", err)
		}
		bin = exe
	}
	if !filepath.IsAbs(bin) {
		return proto.UpgradeResult{}, proto.Errorf(proto.CodeInvalid, "upgrade: binary %q is not an absolute path", bin)
	}
	if err := checkHandoffVersion(bin); err != nil {
		return proto.UpgradeResult{}, proto.Errorf(proto.CodeInvalid, "upgrade: %s cannot take over this daemon: %v", bin, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.upgradeBin != "" {
		return proto.UpgradeResult{}, proto.Errorf(proto.CodeConflict, "upgrade: the daemon is already shutting down or upgrading")
	}
	if len(s.starting) > 0 {
		return proto.UpgradeResult{}, proto.Errorf(proto.CodeBusy, "upgrade: a session is starting; try again")
	}
	s.upgradeBin = bin
	return proto.UpgradeResult{Pid: os.Getpid(), Version: Version, Binary: bin, Sessions: len(s.sessions), Epoch: s.epoch}, nil
}

// checkHandoffVersion runs `<bin> daemon handoff-version` and checks that it
// reads HandoffVersion.
func checkHandoffVersion(bin string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "daemon", "handoff-version")
	cmd.Env = withoutEnv(os.Environ(), EnvHandoffFD)
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("it does not support in-place upgrades (%v)", err)
	}
	for _, f := range strings.Fields(string(out)) {
		if n, err := strconv.Atoi(f); err == nil && n == HandoffVersion {
			return nil
		}
	}
	return fmt.Errorf("handoff formats %q, need %d", strings.TrimSpace(string(out)), HandoffVersion)
}

func withoutEnv(env []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return strings.HasPrefix(kv, name+"=") })
}

// upgradeAfterReply runs the upgrade scheduled by upgradeOp (after its answer
// was written). On failure before the point of no return the daemon keeps
// serving; after it, the process is gone or exits.
func (s *Server) upgradeAfterReply() {
	s.mu.Lock()
	bin := s.upgradeBin
	s.mu.Unlock()
	if bin == "" {
		return
	}
	if err := s.upgrade(bin); err != nil {
		s.Log.Error("upgrade aborted", "err", err)
		s.mu.Lock()
		s.upgradeBin = ""
		s.mu.Unlock()
	}
}

// execFn replaces the process (tests swap it).
var execFn = syscall.Exec

// upgrade performs the handoff and execs bin. It returns an error only while
// the daemon can still go on serving (nothing was stopped yet).
func (s *Server) upgrade(bin string) error {
	s.Log.Info("upgrade: starting", "binary", bin, "version", Version)
	entries := s.sortedEntries()

	// 1. Input locks: no act or delivery may be typing during the handoff.
	ctx, cancel := context.WithTimeout(context.Background(), upgradeLockWait)
	defer cancel()
	var unlocks []func()
	release := func() {
		for _, u := range unlocks {
			u()
		}
	}
	for _, e := range entries {
		if e.state() != session.StateRunning || e.isACP() || e.isExternal() {
			continue // an ACP session has no input lock: its prompts are requests
		}
		u, err := inject.Lock(ctx, e.sess)
		if err != nil {
			release()
			return fmt.Errorf("session %s is busy (input lock): %w", e.name(), err)
		}
		unlocks = append(unlocks, u)
	}
	prev := s.keepPrevBinary()

	// 2. Point of no return: stop everything but the sessions.
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		release()
		return errors.New("daemon is shutting down")
	}
	s.closing = true
	ln, lock := s.ln, s.lockFile
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	stopDelivery, deliveryDone := s.stopDelivery, s.deliveryDone
	stopRetention, retentionDone := s.stopRetention, s.retentionDone
	s.mu.Unlock()
	if ul, ok := ln.(*net.UnixListener); ok {
		_ = ul.SetDeadline(time.Now()) // the accept loop ends; the socket stays bound
	}
	s.stopHC("daemon upgrade")
	s.stopCheckpoint() // the checkpoint stays for the next daemon
	s.stopNotify()
	s.stopPush()
	s.stopTeam()
	s.bus.close()
	s.stopRelay()
	for _, c := range conns {
		_ = c.Close()
	}
	if stopDelivery != nil {
		stopDelivery()
		<-deliveryDone
	}
	if stopRetention != nil {
		stopRetention()
		<-retentionDone
	}

	// 3. Sessions.
	h := handoff{Version: HandoffVersion, FromPid: os.Getpid(), FromVer: Version, Prev: prev, Sessions: []handoffSession{}}
	for _, e := range entries {
		if e.view != nil {
			e.view.shutdown()
		}
		if e.isExternal() {
			h.Sessions = append(h.Sessions, s.extHandoffEntry(e))
			continue
		}
		if e.isACP() {
			hs, err := s.acpHandoffEntry(e)
			if err != nil {
				s.Log.Error("upgrade: detach failed; the session will be lost", "session", e.name(), "err", err)
				continue
			}
			h.Sessions = append(h.Sessions, hs)
			continue
		}
		st, fd, err := e.sess.Detach()
		if err != nil {
			s.Log.Error("upgrade: detach failed; the session will be lost", "session", e.name(), "err", err)
			continue
		}
		h.Sessions = append(h.Sessions, s.handoffEntry(e, st, fd))
	}
	if s.Store != nil {
		_ = s.Store.Close()
	}
	if s.Backlog != nil {
		_ = s.Backlog.Close()
	}

	// 4. Descriptors and the handoff file, then exec.
	var err error
	if h.ListenerFD, err = inheritableFD(ln); err == nil {
		h.LockFD, err = inheritableFD(lock)
	}
	if err != nil {
		s.Log.Error("upgrade: descriptors", "err", err)
		os.Exit(1)
	}
	s.execHandoff(bin, h)
	return nil
}

// handoffEntry captures a registry entry.
func (s *Server) handoffEntry(e *entry, st session.State, fd int) handoffSession {
	hs := handoffSession{State: st, FD: fd, Profile: e.profile.Name, BaseCols: e.baseCols, BaseRows: e.baseRows, Restore: e.restore,
		SelfDelivery: e.selfDelivery.Load()}
	e.mu.Lock()
	hs.Labels = e.labels
	hs.Tasks = slices.Clone(e.tasks.tasks)
	hs.TasksRev = e.tasks.rev
	hs.Turns = slices.Clone(e.turns.records)
	e.mu.Unlock()
	if v := e.view; v != nil {
		v.mu.Lock()
		hs.Attention, hs.Turn = v.att, v.turn
		v.mu.Unlock()
	}
	return hs
}

// execHandoff writes h and execs bin, then the kept previous binary. If both
// fail the process exits: its sessions are lost (the PTYs close with it).
func (s *Server) execHandoff(bin string, h handoff) {
	tries := []string{bin}
	if h.Prev != "" && h.Prev != bin {
		tries = append(tries, h.Prev)
	}
	for i, b := range tries {
		h.Fallback = i > 0
		fd, err := writeHandoff(h)
		if err != nil {
			s.Log.Error("upgrade: write handoff", "err", err)
			os.Exit(1)
		}
		env := append(withoutEnv(os.Environ(), EnvHandoffFD), EnvHandoffFD+"="+strconv.Itoa(fd))
		args := append([]string{b}, os.Args[1:]...)
		s.Log.Info("upgrade: exec", "binary", b, "sessions", len(h.Sessions))
		err = execFn(b, args, env)
		if err == nil { // tests only: execFn did not replace the process
			s.finishHandoff()
			return
		}
		s.Log.Error("upgrade: exec failed", "binary", b, "err", err)
		_ = syscall.Close(fd)
	}
	s.Log.Error("upgrade: no binary could take over; exiting (sessions are lost)")
	os.Exit(1)
}

// finishHandoff ends a server whose sessions were handed over without exec
// (tests): the handed-over descriptors stay open, nothing is removed.
func (s *Server) finishHandoff() {
	s.shutdownOnce.Do(func() {
		s.mu.Lock()
		ln, lock := s.ln, s.lockFile
		s.mu.Unlock()
		if ln != nil {
			_ = ln.Close()
		}
		if lock != nil {
			_ = lock.Close()
		}
		close(s.done)
	})
}

// keepPrevBinary copies the running binary to $STATE/daemon-prev (best
// effort; "" when it cannot).
func (s *Server) keepPrevBinary() string {
	dir, err := config.StateDir()
	if err != nil {
		return ""
	}
	src, err := os.Open("/proc/self/exe")
	if err != nil {
		exe, eerr := os.Executable()
		if eerr != nil {
			return ""
		}
		if src, err = os.Open(exe); err != nil {
			return ""
		}
	}
	defer func() { _ = src.Close() }()
	dst := filepath.Join(dir, PrevBinaryName)
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return ""
	}
	_, cerr := io.Copy(f, src)
	if err := errors.Join(cerr, f.Close()); err != nil {
		_ = os.Remove(tmp)
		s.Log.Warn("upgrade: keep previous binary", "err", err)
		return ""
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return ""
	}
	return dst
}

// writeHandoff stores h in an unlinked private file and returns its
// descriptor (inherited across exec, offset 0).
func writeHandoff(h handoff) (int, error) {
	dir, err := config.StateDir()
	if err != nil {
		return -1, err
	}
	f, err := os.CreateTemp(dir, ".handoff-*")
	if err != nil {
		return -1, err
	}
	defer func() { _ = f.Close() }()
	_ = os.Remove(f.Name()) // never visible on disk with its secrets
	if err := f.Chmod(0o600); err != nil {
		return -1, err
	}
	if err := json.NewEncoder(f).Encode(h); err != nil {
		return -1, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return -1, err
	}
	return inheritableFD(f)
}

// inheritableFD duplicates the descriptor of x (a listener or a file) without
// FD_CLOEXEC.
func inheritableFD(x any) (int, error) {
	sc, ok := x.(syscall.Conn)
	if !ok {
		return -1, fmt.Errorf("%T has no descriptor", x)
	}
	raw, err := sc.SyscallConn()
	if err != nil {
		return -1, err
	}
	nfd := -1
	var derr error
	if cerr := raw.Control(func(fd uintptr) { nfd, derr = syscall.Dup(int(fd)) }); cerr != nil {
		return -1, cerr
	}
	return nfd, derr
}

// ---- New daemon side ----

// readHandoff reads the handoff named by AGENTD_HANDOFF_FD (nil, nil when the
// variable is not set) and removes the variable, so children never see it.
func readHandoff() (*handoff, []byte, error) {
	v, ok := os.LookupEnv(EnvHandoffFD)
	if !ok {
		return nil, nil, nil
	}
	_ = os.Unsetenv(EnvHandoffFD)
	fd, err := strconv.Atoi(v)
	if err != nil || fd < 0 {
		return nil, nil, fmt.Errorf("%s=%q is not a descriptor", EnvHandoffFD, v)
	}
	f := os.NewFile(uintptr(fd), "handoff")
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, fmt.Errorf("read handoff: %w", err)
	}
	var h handoff
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, raw, fmt.Errorf("read handoff: %w", err)
	}
	if h.Version != HandoffVersion {
		return &h, raw, fmt.Errorf("handoff format %d, this binary reads %d", h.Version, HandoffVersion)
	}
	return &h, raw, nil
}

// adoptListener takes over the socket and the lock of the previous daemon.
func (s *Server) adoptListener(h *handoff) error {
	// The handed-over numbers stay open until this succeeds: a fallback exec
	// passes them on unchanged.
	lf := os.NewFile(uintptr(h.ListenerFD), "listener")
	ln, err := net.FileListener(lf) // dups the descriptor
	if err != nil {
		return fmt.Errorf("adopt listener: %w", err)
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		_ = ln.Close()
		return fmt.Errorf("adopt listener: %T is not a unix listener", ln)
	}
	fi, err := os.Lstat(s.socketPath())
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("adopt listener: %w", err)
	}
	_ = lf.Close()
	_ = ul.SetDeadline(time.Time{})
	ul.SetUnlinkOnClose(false)
	syscall.CloseOnExec(h.LockFD)
	lock := os.NewFile(uintptr(h.LockFD), "agentd.lock")
	s.mu.Lock()
	s.ln, s.lockFile, s.sockInfo = ln, lock, fi
	s.mu.Unlock()
	s.Log.Info("listening (handed over)", "socket", s.socketPath(), "pid", os.Getpid(), "version", Version,
		"from_version", h.FromVer)
	return nil
}

// restoreSessions registers the sessions of h. A session that cannot be
// adopted is logged and its descriptor closed (that agent gets SIGHUP).
func (s *Server) restoreSessions(h *handoff) {
	for _, hs := range h.Sessions {
		if hs.External != nil {
			s.adoptExternal(hs)
			continue
		}
		if hs.ACP != nil {
			if err := s.adoptACP(hs); err != nil {
				s.Log.Error("upgrade: adopt failed; session lost", "session", hs.ACP.Spec.Name, "err", err)
			}
			continue
		}
		name := hs.State.Spec.Name
		if hs.FD >= 0 {
			syscall.CloseOnExec(hs.FD)
		}
		sess, err := session.Adopt(hs.State, hs.FD)
		if err != nil {
			s.Log.Error("upgrade: adopt failed; session lost", "session", name, "err", err)
			if hs.FD >= 0 {
				_ = syscall.Close(hs.FD)
			}
			continue
		}
		profile := s.Cfg.Profile(hs.Profile)
		e := &entry{sess: sess, profile: profile, baseCols: hs.BaseCols, baseRows: hs.BaseRows, restore: hs.Restore,
			exitPub: make(chan struct{}), labels: hs.Labels}
		e.tasks = taskList{tasks: hs.Tasks, rev: hs.TasksRev}
		e.turns.records = hs.Turns
		e.selfDelivery.Store(hs.SelfDelivery)
		e.view = newViewState(s, e, name)
		e.view.att, e.view.turn = hs.Attention, hs.Turn
		s.mu.Lock()
		s.sessions[name] = e
		e.view.start()
		s.mu.Unlock()
		if hs.State.Exited {
			close(e.exitPub) // session.exited was published by the previous daemon
		} else {
			go s.watchExit(e, name)
		}
		s.Log.Info("session adopted", "name", name, "pid", sess.Pid(), "state", sess.State())
	}
}

// watchExit publishes session.exited when the session ends.
func (s *Server) watchExit(e *entry, name string) {
	<-e.done()
	code, _ := e.exitCode()
	e.exitedAt.Store(time.Now().UnixNano())
	s.Log.Info("session exited", "name", name, "code", code)
	s.publish(proto.EvSessionExited, name, proto.ExitedData{ExitCode: code})
	// An exited session leaves every team channel.
	s.teamSessionGone(name)
	s.approvalsSessionGone(name, proto.ApprovalReasonSessionExited)
	close(e.exitPub) // rm waits for this before it publishes session.removed
}

// fallbackExec execs the previous binary with the same handoff when this one
// cannot use it. It returns only if that is impossible.
func fallbackExec(h *handoff, raw []byte) error {
	if h == nil || h.Prev == "" || h.Fallback {
		return errors.New("no fallback binary")
	}
	h.Fallback = true
	fd, err := writeHandoffRaw(raw, h)
	if err != nil {
		return err
	}
	env := append(withoutEnv(os.Environ(), EnvHandoffFD), EnvHandoffFD+"="+strconv.Itoa(fd))
	return execFn(h.Prev, append([]string{h.Prev}, os.Args[1:]...), env)
}

// writeHandoffRaw rewrites a handoff this binary could only partly parse:
// the original bytes with fallback set, so the older binary reads every field.
func writeHandoffRaw(raw []byte, h *handoff) (int, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return writeHandoff(*h)
	}
	m["fallback"] = true
	dir, err := config.StateDir()
	if err != nil {
		return -1, err
	}
	f, err := os.CreateTemp(dir, ".handoff-*")
	if err != nil {
		return -1, err
	}
	defer func() { _ = f.Close() }()
	_ = os.Remove(f.Name())
	if err := json.NewEncoder(f).Encode(m); err != nil {
		return -1, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return -1, err
	}
	return inheritableFD(f)
}
