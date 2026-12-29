package daemon

// [delivery] options in the daemon (config.DeliveryConfig): the policy the
// delivery loop asks for each recipient, the "busy" check of the immediate
// mode, and on_message = spawn | spawn_if_busy: a new agent is started in the
// recipient's project and the message is redirected to it.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/delivery"
	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/session"
)

// Labels set on an agent started for a message.
const (
	LabelSpawnedFrom = "agentd.spawned_from" // the session the message was sent to
	LabelSpawnMsg    = "agentd.spawn_msg"    // the message id
)

// deliveryPolicy is the [delivery] policy of session name.
func (s *Server) deliveryPolicy(name string) config.DeliveryPolicy {
	if s.Cfg == nil {
		return config.DeliveryConfig{}.For(name)
	}
	return s.Cfg.Delivery.For(name)
}

// deliveryBusy reports whether name shows a menu, a dialog or a permission
// request (typing would answer it) or is still starting: the immediate mode
// waits.
func (s *Server) deliveryBusy(name string) bool {
	e, err := s.lookup(name)
	if err != nil || e.view == nil {
		return true
	}
	e.view.mu.Lock()
	defer e.view.mu.Unlock()
	v := e.view.cur
	if e.view.rev == 0 {
		return true
	}
	switch v.Status {
	case "starting", "exited":
		return true
	case "waiting":
		return len(v.Options) > 0 || v.Dialog != nil
	}
	return len(v.Options) > 0
}

// spawnForMessage starts a new agent in the project of session name (same
// profile, directory, environment and command without resume flags; ACP
// sessions start a new ACP session) and redirects message m to it. It returns
// delivery.ErrSpawnSkipped when name takes the message itself: name is not a
// running agentd PTY/ACP session, was itself spawned, or spawn_max of its
// spawned agents are running.
func (s *Server) spawnForMessage(ctx context.Context, name string, m mailbox.Message) (string, error) {
	if !delivery.Spawnable(m) {
		return "", delivery.ErrSpawnSkipped
	}
	e, err := s.lookup(name)
	if err != nil || e.ext != nil || e.state() != session.StateRunning {
		return "", delivery.ErrSpawnSkipped
	}
	labels := e.labelsCopy()
	if labels[LabelSpawnedFrom] != "" {
		return "", delivery.ErrSpawnSkipped // spawned agents never spawn again
	}
	pol := s.deliveryPolicy(name)
	if s.countSpawned(name) >= pol.SpawnMax {
		return "", delivery.ErrSpawnSkipped
	}
	sp := e.spec()
	run := proto.RunArgs{
		Cwd: sp.Cwd, Profile: e.profile.Name, EnvBase: slices.Clone(sp.BaseEnv), Env: userEnv(sp.Env),
		Labels: map[string]string{LabelSpawnedFrom: name, LabelSpawnMsg: strconv.FormatInt(m.ID, 10)},
	}
	if e.isACP() {
		run.Mode = proto.RunModeACP
	} else {
		run.Mode = proto.RunModeTerminal
		run.Cmd = FreshCommand(sp.Cmd)
		if e.baseCols != uint16(e.profile.Cols) || e.baseRows != uint16(e.profile.Rows) {
			run.Cols, run.Rows = e.baseCols, e.baseRows
		}
	}
	base := spawnBase(name)
	var info proto.SessionInfo
	for range 3 {
		run.Name = s.freeName(base)
		info, err = s.run(ctx, run)
		if proto.CodeOf(err) != proto.CodeExists {
			break
		}
	}
	if err != nil {
		return "", err
	}
	if _, err := s.Store.Redirect(context.WithoutCancel(ctx), m.ID, name, info.Name); err != nil {
		// The message was taken meanwhile (delivered, read): the new agent
		// stays, without it.
		if errors.Is(err, mailbox.ErrNotAssignable) {
			return "", fmt.Errorf("%w: message #%d is no longer queued for %s (agent %s started)", delivery.ErrSpawnSkipped, m.ID, name, info.Name)
		}
		return "", fmt.Errorf("redirect message #%d to %s: %w", m.ID, info.Name, err)
	}
	s.publishMail(proto.EvMailQueued, m.ID, m.Sender, info.Name)
	s.kick(info.Name)
	return info.Name, nil
}

// countSpawned counts the running sessions spawned for messages sent to name
// (and the ones still starting, which carry no labels yet: counted through
// their name prefix).
func (s *Server) countSpawned(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.sessions {
		if e.state() == session.StateRunning && e.labelsCopy()[LabelSpawnedFrom] == name {
			n++
		}
	}
	for _, info := range s.starting {
		if info.Labels[LabelSpawnedFrom] == name {
			n++
		}
	}
	return n
}

// spawnBase is the name a spawned agent is numbered from: name without its
// trailing digits after the "@" (claude@webapp2 -> claude@webapp).
func spawnBase(name string) string {
	at := strings.LastIndexByte(name, '@')
	b := strings.TrimRight(name, "0123456789")
	if b == "" || len(b) <= at+1 {
		return name
	}
	return b
}

// userEnv is the per-session environment of a spec without what the daemon
// sets itself (AGENTD_*, TERM).
func userEnv(env map[string]string) map[string]string {
	out := maps.Clone(env)
	for k := range out {
		if strings.HasPrefix(k, "AGENTD_") || k == "TERM" {
			delete(out, k)
		}
	}
	return out
}

// FreshCommand is cmd without the flags that resume a conversation, so a
// spawned agent starts a new one. Claude: `--resume ID`, `--resume=ID`,
// `-r ID`, `--continue` and `-c` after the binary are dropped. Codex: a
// `resume [ID|--last]` subcommand right after the binary is dropped. Other
// commands are returned unchanged.
func FreshCommand(cmd []string) []string {
	idx, harness := -1, ""
	for i, a := range cmd {
		if b := filepath.Base(a); b == "claude" || b == "codex" {
			idx, harness = i, b
			break
		}
	}
	if idx < 0 {
		return slices.Clone(cmd)
	}
	out := slices.Clone(cmd[:idx+1])
	rest := cmd[idx+1:]
	if harness == "codex" {
		if len(rest) > 0 && rest[0] == "resume" {
			rest = rest[1:]
			if len(rest) > 0 && (rest[0] == "--last" || !strings.HasPrefix(rest[0], "-")) {
				rest = rest[1:]
			}
		}
		return append(out, rest...)
	}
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
	return out
}
