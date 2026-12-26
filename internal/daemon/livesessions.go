package daemon

// Running checkpoint of the session list, so `agentd restore` also works after
// a crash (SIGKILL, out of memory, node failure), when Shutdown never ran and
// wrote last-sessions.json.
//
// While the daemon runs, $STATE/live-sessions.json holds the sessions that
// Shutdown would save right now (same LastSession entries, same rules:
// wasRunning, no external sessions). It is rewritten, only when its content
// changes, liveDebounce after a session event and every liveSweep (the
// harness conversation id appears after the start and changes with /clear or
// --resume). A session that ends goes away with the next write, except one
// killed by a signal without a kill op, kept for stopExitWindow like
// Shutdown does (the children of an OOM-killed cgroup may die first).
//
// A normal stop writes last-sessions.json and then removes the checkpoint. An
// in-place upgrade leaves it to the next daemon, which adopts the sessions and
// goes on writing it. A daemon that starts without a handoff and finds the
// checkpoint knows the previous one did not stop cleanly: it merges the
// checkpoint into last-sessions.json (checkpoint entries win by name), then
// removes it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

const liveSessionsName = "live-sessions.json"

// Checkpoint timings (variables for tests).
var (
	liveDebounce = 2 * time.Second
	liveSweep    = 30 * time.Second
)

// liveKinds are the bus kinds that change the checkpoint.
var liveKinds = []string{proto.EvSessionStarted, proto.EvSessionExited, proto.EvSessionRemoved,
	proto.EvSessionLabels, "team"}

type liveCheckpoint struct {
	cancel context.CancelFunc
	done   chan struct{}
	last   []byte // content last written (nil = not written yet)
}

// liveSessionsPath is the checkpoint path, next to last-sessions.json ("" =
// restore is off).
func (s *Server) liveSessionsPath() string {
	if s.LastSessionsFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.LastSessionsFile), liveSessionsName)
}

// liveSessions is what Shutdown would save now (StoppedAt left zero so equal
// lists marshal to equal bytes).
func (s *Server) liveSessions() LastSessionsFile {
	s.mu.Lock()
	entries := make([]*entry, 0, len(s.sessions))
	for _, e := range s.sessions {
		entries = append(entries, e)
	}
	s.mu.Unlock()
	now := time.Now()
	f := LastSessionsFile{Version: lastSessionsVersion, Sessions: []LastSession{}}
	for _, e := range entries {
		if e.isExternal() || !s.wasRunning(e, now) {
			continue
		}
		l := s.lastSessionOf(e, now)
		l.StoppedAt = time.Time{}
		f.Sessions = append(f.Sessions, l)
	}
	slices.SortFunc(f.Sessions, func(a, b LastSession) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		}
		return 0
	})
	return f
}

// writeLive writes the checkpoint when its content changed.
func (s *Server) writeLive(c *liveCheckpoint) {
	path := s.liveSessionsPath()
	if path == "" {
		return
	}
	f := s.liveSessions()
	b, err := json.Marshal(f)
	if err != nil {
		return
	}
	if c.last != nil && bytes.Equal(b, c.last) {
		return
	}
	if err := writeLastSessions(path, f); err != nil {
		s.Log.Error("save live sessions", "err", err)
		return
	}
	c.last = b
}

// startCheckpoint starts the checkpoint writer (Serve). Off when restore is.
func (s *Server) startCheckpoint() {
	if s.liveSessionsPath() == "" {
		return
	}
	c := &s.live
	s.mu.Lock()
	if c.cancel != nil {
		s.mu.Unlock()
		return
	}
	sub, _ := s.bus.subscribe(eventFilter{kinds: liveKinds}, 0, "")
	if sub == nil {
		s.mu.Unlock()
		return // bus already closed
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel, c.done = cancel, make(chan struct{})
	s.mu.Unlock()
	go func() {
		defer close(c.done)
		defer s.bus.unsubscribe(sub)
		s.writeLive(c)
		sweep := time.NewTicker(liveSweep)
		defer sweep.Stop()
		debounce := time.NewTimer(0)
		if !debounce.Stop() {
			<-debounce.C
		}
		var later []*time.Timer // window ends of sessions killed by a signal
		defer func() {
			for _, t := range later {
				t.Stop()
			}
		}()
		wake := make(chan struct{}, 1)
		for {
			select {
			case ev := <-sub.ch:
				if ev.Kind == proto.EvHeartbeat || ev.Kind == proto.EvHello {
					continue
				}
				if ev.Kind == proto.EvSessionExited {
					later = append(later, time.AfterFunc(stopExitWindow+time.Second, func() {
						select {
						case wake <- struct{}{}:
						default:
						}
					}))
				}
				debounce.Reset(liveDebounce)
			case <-wake:
				s.writeLive(c)
			case <-debounce.C:
				s.writeLive(c)
			case <-sweep.C:
				s.writeLive(c)
			case <-sub.quit:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
}

// stopCheckpoint stops the writer and waits for it (Shutdown, upgrade).
func (s *Server) stopCheckpoint() {
	s.mu.Lock()
	c := &s.live
	cancel, done := c.cancel, c.done
	c.cancel = nil
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
}

// removeLive drops the checkpoint after a normal stop saved last-sessions.json.
func (s *Server) removeLive() {
	path := s.liveSessionsPath()
	if path == "" {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.Log.Error("remove live sessions", "err", err)
		return
	}
	syncDir(filepath.Dir(path))
}

// RecoverLiveSessions runs at a start without handoff: a checkpoint left
// behind means the previous daemon did not stop cleanly. Its sessions are
// merged into last-sessions.json (they win by name; earlier entries younger
// than lastSessionsKeep stay), written and synced before the checkpoint is
// removed. A broken checkpoint is renamed .bad with a warning; a broken
// last-sessions.json is kept as .bad too, never silently overwritten. Never
// fails the start.
func (s *Server) RecoverLiveSessions() {
	path := s.liveSessionsPath()
	if path == "" {
		return
	}
	st, err := os.Stat(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.Log.Warn("live sessions: cannot read checkpoint", "err", err)
		}
		return
	}
	live, err := readLastSessions(path)
	if err != nil {
		s.Log.Warn("live sessions: broken checkpoint, kept as .bad", "err", err)
		_ = os.Rename(path, path+".bad")
		return
	}
	stopped := st.ModTime()
	if len(live.Sessions) > 0 {
		s.restoreMu.Lock()
		file := LastSessionsFile{Version: lastSessionsVersion, StoppedAt: stopped}
		for _, l := range live.Sessions {
			l.StoppedAt = stopped
			file.Sessions = append(file.Sessions, l)
		}
		prev, perr := readLastSessions(s.LastSessionsFile)
		switch {
		case perr == nil:
			for _, p := range prev.Sessions {
				if stopped.Sub(p.StoppedAt) > lastSessionsKeep ||
					slices.ContainsFunc(file.Sessions, func(l LastSession) bool { return l.Name == p.Name }) {
					continue
				}
				file.Sessions = append(file.Sessions, p)
			}
		case !errors.Is(perr, os.ErrNotExist):
			s.Log.Warn("live sessions: broken last-sessions.json, kept as .bad", "err", perr)
			_ = os.Rename(s.LastSessionsFile, s.LastSessionsFile+".bad")
		}
		err := writeLastSessions(s.LastSessionsFile, file)
		s.restoreMu.Unlock()
		if err != nil {
			s.Log.Error("live sessions: cannot save last sessions; checkpoint kept", "err", err)
			return
		}
		s.Log.Warn("daemon did not stop cleanly; run 'agentd restore' to relaunch its sessions", "count", len(live.Sessions))
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		s.Log.Error("live sessions: remove checkpoint", "err", err)
		return
	}
	syncDir(filepath.Dir(path))
}

// syncDir fsyncs a directory so a rename or removal in it survives a power
// loss (best effort).
func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
