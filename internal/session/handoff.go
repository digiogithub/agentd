package session

// Handoff of a session to the next daemon process (in-place upgrade, plan
// docs/plans/agentd/daemon-upgrade_plan.md). Detach stops the reader without
// closing the PTY and returns the session's State plus a duplicate of the PTY
// master that survives exec(2); Adopt rebuilds a Session from them in the new
// process. The child keeps running throughout: it never sees the upgrade.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"

	"github.com/digiogithub/agentd/internal/screen"
)

// State is the serializable state of a session handed to the next daemon.
// Spec carries the child's environment, including its AGENTD_TOKEN: a State
// is secret and must only travel through private files.
type State struct {
	Spec      Spec      `json:"spec"`
	Pid       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	Cols      uint16    `json:"cols"`
	Rows      uint16    `json:"rows"`
	// Paint reproduces the screen (scrollback lines, then the redraw) on a
	// fresh emulator of Cols x Rows.
	Paint      []byte                 `json:"paint"`
	DECModes   map[int]bool           `json:"dec_modes,omitempty"`
	Title      string                 `json:"title,omitempty"`
	Cwd        string                 `json:"cwd,omitempty"` // last OSC 7 directory
	SyncFrames uint64                 `json:"sync_frames,omitempty"`
	Bells      uint64                 `json:"bells,omitempty"`
	LastBell   time.Time              `json:"last_bell"`
	Notifies   uint64                 `json:"notifies,omitempty"`
	LastNotify screen.Notify          `json:"last_notify"`
	Prog       screen.ProgramStatuses `json:"prog"`
	OutputGen  uint64                 `json:"output_gen"`
	LastOutput int64                  `json:"last_output,omitempty"` // unix nanos
	LastHuman  int64                  `json:"last_human,omitempty"`
	LastAct    int64                  `json:"last_act,omitempty"`
	DraftAt    int64                  `json:"draft_at,omitempty"`
	Ring       []byte                 `json:"ring,omitempty"`
	Exited     bool                   `json:"exited,omitempty"`
	ExitCode   int                    `json:"exit_code,omitempty"`
}

// detachTimeout bounds the wait for the reader to stop.
const detachTimeout = 5 * time.Second

// Detach prepares the session for the next daemon: emulator replies and input
// stop, the reader stops at a read deadline (output not read yet stays in the
// kernel's PTY buffer for the next daemon) and the screen is captured. It
// returns the state and a duplicate of the PTY master without FD_CLOEXEC, or
// fd -1 for an exited session. After Detach the session must not be used: the
// process is about to exec. Detach is not reversible.
func (s *Session) Detach() (State, int, error) {
	select {
	case <-s.done:
		return s.state(), -1, nil
	default:
	}
	if !s.detaching.CompareAndSwap(false, true) {
		return State{}, -1, errors.New("session: already detached")
	}
	s.SetReplyForwarding(false)
	s.dlMu.Lock()
	s.inputClosed = true
	s.dlMu.Unlock()
	if err := s.ptmx.SetReadDeadline(time.Now()); err != nil {
		return State{}, -1, fmt.Errorf("session: stop reader: %w", err)
	}
	select {
	case <-s.readerDone:
	case <-time.After(detachTimeout):
		return State{}, -1, errors.New("session: reader did not stop")
	}
	fd, err := dupNoCloexec(s.ptmx)
	if err != nil {
		return State{}, -1, err
	}
	st := s.state()
	if st.Exited { // the child exited while detaching
		_ = syscall.Close(fd)
		fd = -1
	}
	return st, fd, nil
}

// state captures the session. The caller made sure no output is being fed.
func (s *Session) state() State {
	s.outMu.RLock()
	st := State{
		Spec: cloneSpec(s.spec), Pid: s.pid, StartedAt: s.startedAt, Cols: s.cols, Rows: s.rows,
		Paint: s.paintLocked(vt.DefaultScrollbackSize), DECModes: make(map[int]bool, len(s.decModes)),
		Title: s.title, Cwd: s.oscCwd, SyncFrames: s.syncFrames,
		Bells: s.bells, LastBell: s.lastBell, Notifies: s.notifies, LastNotify: s.lastNotify,
		Prog: s.prog.Copy(), Ring: s.ring.Bytes(),
	}
	for m, on := range s.decModes {
		st.DECModes[m] = on
	}
	s.outMu.RUnlock()
	st.OutputGen = s.outputGen.Load()
	st.LastOutput, st.LastHuman, st.LastAct = s.lastOutput.Load(), s.lastHuman.Load(), s.lastAct.Load()
	st.DraftAt = s.draftAt.Load()
	st.ExitCode, st.Exited = s.ExitCode()
	return st
}

// dupNoCloexec duplicates f's descriptor; the copy is inherited across exec.
func dupNoCloexec(f *os.File) (int, error) {
	sc, err := f.SyscallConn()
	if err != nil {
		return -1, err
	}
	nfd := -1
	var derr error
	if cerr := sc.Control(func(fd uintptr) { nfd, derr = syscall.Dup(int(fd)) }); cerr != nil {
		return -1, cerr
	}
	if derr != nil {
		return -1, fmt.Errorf("session: dup pty: %w", derr)
	}
	return nfd, nil
}

// Adopt rebuilds a session handed over by Detach in a previous daemon: fd is
// the PTY master (ignored and may be -1 when st.Exited) and the child must be
// a child of this process (same pid across exec). The screen is repainted on a
// new emulator from st.Paint; replies to it are never sent to the child.
func Adopt(st State, fd int) (*Session, error) {
	spec := cloneSpec(st.Spec)
	if spec.WriteTimeout <= 0 {
		spec.WriteTimeout = DefaultWriteTimeout
	}
	cols, rows := st.Cols, st.Rows
	if cols == 0 {
		cols = DefaultCols
	}
	if rows == 0 {
		rows = DefaultRows
	}
	exited := st.Exited || fd < 0
	var proc *os.Process
	if !exited {
		p, err := os.FindProcess(st.Pid)
		if err != nil {
			return nil, fmt.Errorf("session: adopt %s: find pid %d: %w", spec.Name, st.Pid, err)
		}
		proc = p
	}

	s := &Session{
		spec:       spec,
		proc:       proc,
		pid:        st.Pid,
		startedAt:  st.StartedAt,
		emu:        vt.NewSafeEmulator(int(cols), int(rows)),
		subs:       make(map[int]chan []byte),
		ring:       newRing(RingSize),
		cols:       cols,
		rows:       rows,
		decModes:   make(map[int]bool, len(st.DECModes)),
		replySig:   make(chan struct{}, 1),
		readerDone: make(chan struct{}),
		done:       make(chan struct{}),
		changed:    make(chan struct{}),
	}
	s.replyW, _ = s.emu.InputPipe().(*io.PipeWriter)
	s.replyOff.Store(true)
	go s.replyPump() // drains anything the paint makes the emulator answer
	_, _ = s.emu.Write(st.Paint)

	s.emu.SetCallbacks(vt.Callbacks{
		Title:            func(t string) { s.title = t },
		Bell:             s.onBell,
		WorkingDirectory: s.onWorkingDirectory,
		EnableMode:       func(m ansi.Mode) { s.trackMode(m, true) },
		DisableMode:      func(m ansi.Mode) { s.trackMode(m, false) },
	})
	s.registerNotifyHandlers()
	for m, on := range st.DECModes {
		s.decModes[m] = on
	}
	s.title, s.oscCwd, s.syncFrames = st.Title, st.Cwd, st.SyncFrames
	s.bells, s.lastBell, s.notifies, s.lastNotify = st.Bells, st.LastBell, st.Notifies, st.LastNotify
	s.prog = st.Prog.Copy()
	s.ring.Write(st.Ring)
	s.outputGen.Store(st.OutputGen)
	s.lastOutput.Store(st.LastOutput)
	s.lastHuman.Store(st.LastHuman)
	s.lastAct.Store(st.LastAct)
	s.draftAt.Store(st.DraftAt)

	if exited {
		if fd >= 0 {
			_ = syscall.Close(fd)
		}
		s.exited, s.inputClosed = true, true
		s.exitCode, s.hasExit = st.ExitCode, true
		if s.replyW != nil {
			_ = s.replyW.CloseWithError(io.EOF)
		}
		close(s.readerDone)
		close(s.done)
		return s, nil
	}

	if spec.LogPath != "" {
		if err := os.MkdirAll(filepath.Dir(spec.LogPath), 0o700); err == nil {
			if f, err := os.OpenFile(spec.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				if fi, err := f.Stat(); err == nil {
					s.logSize = fi.Size()
				}
				s.logf = f
			}
		}
	}
	s.ptmx = pollable(os.NewFile(uintptr(fd), "/dev/ptmx"))
	s.replyOff.Store(false)
	go s.readLoop()
	go s.replyWriter()
	go s.wait()
	return s, nil
}
