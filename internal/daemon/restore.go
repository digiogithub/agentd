package daemon

// Session restore after a daemon stop (op restore). A normal stop (SIGTERM,
// SIGINT, op shutdown; never the in-place upgrade, which keeps sessions) ends
// every session. Before closing them Shutdown writes the running ones to
// $STATE/last-sessions.json; `agentd restore` relaunches them, resuming the
// conversation of Claude Code and Codex sessions.
//
// The file never holds environment, tokens or secrets: only what is needed to
// start the same command again (argv, cwd, profile, size, labels, team join,
// harness conversation id).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/chat"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/session"
	"github.com/digiogithub/agentd/internal/transcript"
)

const (
	lastSessionsVersion = 1
	// lastSessionsKeep: entries of an earlier stop that were never restored
	// are kept this long when a later stop saves its own list.
	lastSessionsKeep = 7 * 24 * time.Hour
	// stopExitWindow: a session that died by a signal this recently before
	// Shutdown started counts as running (systemd signals the whole cgroup, so
	// the children may be gone before the daemon looks).
	stopExitWindow = 15 * time.Second
)

// LastSession is one saved session.
type LastSession struct {
	Name           string              `json:"name"`
	Cmd            []string            `json:"cmd"`
	Cwd            string              `json:"cwd,omitempty"`
	Profile        string              `json:"profile,omitempty"`
	Cols           uint16              `json:"cols,omitempty"` // only when run gave a size
	Rows           uint16              `json:"rows,omitempty"`
	Labels         map[string]string   `json:"labels,omitempty"`
	Team           *proto.TeamJoinSpec `json:"team,omitempty"`
	Harness        string              `json:"harness,omitempty"` // claude | codex
	ConversationID string              `json:"conversation_id,omitempty"`
	// Mode is proto.RunModeACP for an ACP session: Cmd is its resolved ACP
	// command and ConversationID its ACP session id (session/resume or
	// session/load on restore).
	Mode string `json:"mode,omitempty"`
	// ACPAdapterVersion is the managed adapter version (`agentd acp
	// install`) an ACP session ran: restore starts the saved command while
	// that version is installed, else the current managed install (warning).
	ACPAdapterVersion string    `json:"acp_adapter_version,omitempty"`
	StoppedAt         time.Time `json:"stopped_at"`
}

// LastSessionsFile is the content of last-sessions.json.
type LastSessionsFile struct {
	Version   int           `json:"version"`
	StoppedAt time.Time     `json:"stopped_at"`
	Sessions  []LastSession `json:"sessions"`
}

// stoppedBySignal: exit codes of a child ended by SIGHUP/SIGINT/SIGKILL/SIGTERM.
func stoppedBySignal(code int) bool {
	return code == 129 || code == 130 || code == 137 || code == 143
}

// saveLastSessions writes the sessions that were running when the daemon was
// told to stop. With none, nothing is written and an earlier file stays: a
// second restart right after the first must not wipe the list. A save merges
// with the previous file (names in this stop win, earlier entries younger than
// lastSessionsKeep stay), so restoring a few sessions by hand and stopping the
// daemon again does not lose the rest.
func (s *Server) saveLastSessions(entries []*entry) {
	if s.LastSessionsFile == "" {
		return
	}
	now := time.Now()
	var saved []LastSession
	for _, e := range entries {
		if e.isExternal() || !s.wasRunning(e, now) {
			continue // agentd cannot start an external session again
		}
		saved = append(saved, s.lastSessionOf(e, now))
	}
	if len(saved) == 0 {
		return
	}
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	file := LastSessionsFile{Version: lastSessionsVersion, StoppedAt: now, Sessions: saved}
	if prev, err := readLastSessions(s.LastSessionsFile); err == nil {
		for _, p := range prev.Sessions {
			if now.Sub(p.StoppedAt) > lastSessionsKeep || slices.ContainsFunc(saved, func(l LastSession) bool { return l.Name == p.Name }) {
				continue
			}
			file.Sessions = append(file.Sessions, p)
		}
	}
	if err := writeLastSessions(s.LastSessionsFile, file); err != nil {
		s.Log.Error("save last sessions", "err", err)
		return
	}
	s.Log.Warn("sessions stopped with the daemon; run 'agentd restore' to relaunch them", "count", len(saved))
}

// wasRunning: running now, or killed by a signal moments ago without a kill op.
func (s *Server) wasRunning(e *entry, now time.Time) bool {
	switch e.state() {
	case session.StateRunning:
		return true
	case session.StateExited:
		code, _ := e.exitCode()
		at := e.exitedAt.Load()
		return stoppedBySignal(code) && !e.opKilled.Load() && at > 0 && now.Sub(time.Unix(0, at)) <= stopExitWindow
	}
	return false
}

func (s *Server) lastSessionOf(e *entry, now time.Time) LastSession {
	sp := e.spec()
	name := e.name()
	l := LastSession{Name: name, Cmd: sp.Cmd, Cwd: sp.Cwd, Profile: e.profile.Name, Labels: e.labelsCopy(), StoppedAt: now}
	if e.baseCols != uint16(e.profile.Cols) || e.baseRows != uint16(e.profile.Rows) {
		l.Cols, l.Rows = e.baseCols, e.baseRows
	}
	if j := s.teamJoinOf(name); j != nil {
		l.Team = &proto.TeamJoinSpec{Team: j.Team, Channels: j.Channels, Caps: j.Caps, Delivery: j.Delivery, Outbound: j.Outbound, Group: j.Group}
	}
	if e.isACP() {
		l.Mode = proto.RunModeACP
		l.ConversationID = e.acp.info().SessionID
		l.ACPAdapterVersion = s.acpAdapterVersion(sp.Cmd)
		return l
	}
	if f := chatFormat(e); f != "" {
		l.Harness = string(f)
		l.ConversationID = s.conversationID(e, name, f)
	}
	return l
}

// conversationID is the harness's own id of the session's conversation, from
// the bound transcript file (binding it first when the chat was never asked
// for), or "" when unknown.
func (s *Server) conversationID(e *entry, name string, f transcript.Format) string {
	tap := s.chatTapFor(e, name)
	if tap == nil {
		return ""
	}
	path := tap.boundPath()
	if path == "" {
		var scr []chat.Item
		if vr, err := s.viewOp(caller{id: "human:daemon"}, proto.ViewArgs{Name: name, LinesLimit: chatViewLines, Markup: true}); err == nil {
			if v, ok := vr.(proto.View); ok {
				scr = chat.FromLines(v.Lines, chat.LineOpts{HideDialog: v.Dialog != nil})
			}
		}
		tap.mu.Lock()
		if tap.tail == nil {
			tap.bind(s, e, name, scr)
		}
		tap.mu.Unlock()
		path = tap.boundPath()
	}
	if path == "" {
		return ""
	}
	switch f {
	case transcript.Claude:
		return strings.TrimSuffix(filepath.Base(path), ".jsonl")
	case transcript.Codex:
		return codexSessionID(path)
	}
	return ""
}

func (t *chatTap) boundPath() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tail == nil {
		return ""
	}
	return t.tail.Path()
}

// codexSessionID reads the session id of a Codex rollout (session_meta on the
// first line), falling back to the uuid ending the file name.
func codexSessionID(path string) string {
	if f, err := os.Open(path); err == nil {
		buf := make([]byte, 64<<10)
		n, _ := f.Read(buf)
		_ = f.Close()
		line, _, _ := strings.Cut(string(buf[:n]), "\n")
		var meta struct {
			Type    string `json:"type"`
			Payload struct {
				ID string `json:"id"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &meta) == nil && meta.Type == "session_meta" && meta.Payload.ID != "" {
			return meta.Payload.ID
		}
	}
	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if len(base) >= 36 {
		return base[len(base)-36:]
	}
	return ""
}

func readLastSessions(path string) (LastSessionsFile, error) {
	var f LastSessionsFile
	b, err := os.ReadFile(path)
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return LastSessionsFile{}, err
	}
	return f, nil
}

// writeLastSessions writes f atomically (temp file in the same directory, 0600).
func writeLastSessions(path string, f LastSessionsFile) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".last-sessions-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	syncDir(filepath.Dir(path))
	return nil
}

// ResumeCommand rewrites cmd so the harness continues conversation id.
// harness is "claude", "codex" or "" (detected from the argv: the first
// element whose base name is claude or codex, so wrappers such as
// `env -u X claude ...` or `cma claude --profile p -- ...` work). Claude: any
// `--resume ID`, `--resume=ID`, `-r ID`, `--continue` and `-c` after the
// binary are dropped and `--resume ID` is appended. Codex: `resume ID` is
// inserted after the binary unless a `resume` subcommand is already there.
// ok is false (cmd returned unchanged) for an unknown harness, an empty id or
// an already-resuming Codex command.
func ResumeCommand(cmd []string, harness, id string) (out []string, ok bool) {
	if id == "" {
		return cmd, false
	}
	idx := -1
	for i, a := range cmd {
		b := filepath.Base(a)
		if (harness == "" || harness == b) && (b == "claude" || b == "codex") {
			idx, harness = i, b
			break
		}
	}
	if idx < 0 {
		return cmd, false
	}
	switch harness {
	case "claude":
		out = slices.Clone(cmd[:idx+1])
		rest := cmd[idx+1:]
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			switch {
			case a == "--continue" || a == "-c":
			case strings.HasPrefix(a, "--resume="):
			case a == "--resume" || a == "-r":
				if i+1 < len(rest) && !strings.HasPrefix(rest[i+1], "-") {
					i++
				}
			default:
				out = append(out, a)
			}
		}
		return append(out, "--resume", id), true
	case "codex":
		if slices.Contains(cmd[idx+1:], "resume") {
			return cmd, false
		}
		out = slices.Clone(cmd[:idx+1])
		out = append(out, "resume", id)
		return append(out, cmd[idx+1:]...), true
	}
	return cmd, false
}

// restoreOp serves op restore (humans on the socket only).
func (s *Server) restoreOp(ctx context.Context, who caller, a proto.RestoreArgs) (proto.RestoreResult, error) {
	if who.session || who.dev != nil {
		return proto.RestoreResult{}, proto.Errorf(proto.CodeForbidden, "restore: only a human on the daemon's socket may restore sessions")
	}
	res := proto.RestoreResult{Sessions: []proto.RestoreEntry{}}
	if s.LastSessionsFile == "" {
		return res, nil
	}
	s.restoreMu.Lock()
	defer s.restoreMu.Unlock()
	file, err := readLastSessions(s.LastSessionsFile)
	if errors.Is(err, os.ErrNotExist) {
		return res, nil
	}
	if err != nil {
		return res, proto.Errorf(proto.CodeInternal, "restore: read %s: %v", filepath.Base(s.LastSessionsFile), err)
	}
	var left []LastSession
	for _, l := range file.Sessions {
		if len(a.Names) > 0 && !slices.Contains(a.Names, l.Name) {
			left = append(left, l)
			continue
		}
		cmd, resumed := ResumeCommand(l.Cmd, l.Harness, l.ConversationID)
		var al acpLaunch
		if l.Mode == proto.RunModeACP {
			// The ACP command as saved; the conversation is resumed through
			// the protocol (session/resume, else session/load) when the agent
			// offers it, else a new ACP session starts.
			cmd, resumed = l.Cmd, l.ConversationID != ""
			al = acpLaunch{cmd: l.Cmd, resume: l.ConversationID}
		}
		var warn string
		if al.cmd != nil && l.ACPAdapterVersion != "" && !argvPresent(l.Cmd) {
			// The managed adapter version it ran was removed: start the
			// harness's current ACP command instead.
			if r, err := resolveACP(s.Cfg, s.ACPDir, l.Profile, a.EnvBase); err == nil {
				cmd, al.cmd = r.Argv, r.Argv
				now := r.Source
				if r.Version != "" {
					now = "managed " + r.Version
				}
				warn = fmt.Sprintf("acp adapter %s is no longer installed; started with %s", l.ACPAdapterVersion, now)
			}
		}
		ent := proto.RestoreEntry{Name: l.Name, Cmd: cmd, Cwd: l.Cwd, Resumed: resumed, Warning: warn}
		if a.DryRun {
			if _, err := s.lookup(l.Name); err == nil {
				ent.Resumed, ent.Error, ent.Code = false, "session "+l.Name+" already exists", proto.CodeExists
			}
			left = append(left, l)
			res.Sessions = append(res.Sessions, ent)
			continue
		}
		run := proto.RunArgs{Name: l.Name, Cwd: l.Cwd, Cmd: cmd, EnvBase: a.EnvBase, Profile: l.Profile,
			Cols: l.Cols, Rows: l.Rows, Labels: l.Labels}
		if al.cmd != nil {
			run.Cmd, run.Cols, run.Rows = nil, 0, 0
		}
		if _, err := s.runWith(ctx, run, al); err != nil {
			ent.Resumed, ent.Error, ent.Code = false, err.Error(), proto.CodeOf(err)
			left = append(left, l)
		} else {
			ent.Started = true
			if l.Team != nil {
				if _, err := s.teamJoinOp(ctx, proto.TeamJoinArgs{Name: l.Name, TeamJoinSpec: *l.Team}); err != nil {
					if isRetryableJoin(err) {
						// The hub link is not up yet (a daemon that just
						// started): retry in the background.
						go s.teamJoinWhenOnline(l.Name, *l.Team, "rejoin after restore")
						ent.Warning = joinWarn(ent.Warning, "started; team "+l.Team.Team+" link is not online yet, rejoining in the background")
					} else {
						ent.Warning = joinWarn(ent.Warning, "started, but rejoining team "+l.Team.Team+" failed: "+err.Error())
					}
				}
			}
		}
		res.Sessions = append(res.Sessions, ent)
	}
	if a.DryRun {
		return res, nil
	}
	if len(left) == 0 {
		if err := os.Remove(s.LastSessionsFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			s.Log.Error("restore: remove saved list", "err", err)
		}
	} else if len(left) != len(file.Sessions) {
		file.Sessions = left
		if err := writeLastSessions(s.LastSessionsFile, file); err != nil {
			s.Log.Error("restore: rewrite saved list", "err", err)
		}
	}
	s.Log.Info("restore", "started", countStarted(res.Sessions), "total", len(res.Sessions))
	return res, nil
}

func countStarted(es []proto.RestoreEntry) int {
	n := 0
	for _, e := range es {
		if e.Started {
			n++
		}
	}
	return n
}

// argvPresent: every absolute path among the first two elements of a saved
// ACP command (program, script) still exists.
func argvPresent(argv []string) bool {
	for i, a := range argv {
		if i > 1 {
			break
		}
		if filepath.IsAbs(a) {
			if _, err := os.Stat(a); err != nil {
				return false
			}
		}
	}
	return true
}

func joinWarn(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
