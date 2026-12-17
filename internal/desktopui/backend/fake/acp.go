package fake

import (
	"slices"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// ACPSession is the ACP session SeedACPSession adds on estudio: an agent
// launched over the Agent Client Protocol (no terminal), waiting on a
// permission request.
const ACPSession = "claude@agentd"

// ACP launch support of the fake: estudio's daemon serves proto.FeatureACP;
// claude and codex have an ACP adapter there, pando does not (installed, PTY
// only), opencode, gemini and grok are not installed. Other hosts report no
// ACP. An ACP session's view carries its chat as op chat would (source acp):
// changeLocked mirrors new view lines into it (acpMirrorLocked).

// seedACP makes estudio ACP-capable.
func (f *Fake) seedACP() {
	h := f.hostLocked("estudio")
	if h == nil {
		return
	}
	h.features = []string{proto.FeatureACP}
	h.harnesses = []proto.HarnessBin{
		{Name: "claude", Available: true, Path: "/usr/bin/claude", ACPAvailable: true, ACPPath: "/usr/bin/claude-code-acp"},
		{Name: "codex", Available: true, Path: "/usr/bin/codex", ACPAvailable: true, ACPPath: "/usr/bin/codex-acp"},
		{Name: "pando", Available: true, Path: "/usr/bin/pando"},
		{Name: "opencode"}, {Name: "gemini"}, {Name: "grok"},
	}
}

// SeedACPSession adds ACPSession (chat items, an open permission request) on
// estudio. Not part of New, whose session counts the tests pin; the fake
// desktop (AGENTD_DESKTOP_FAKE=1) and the ACP tests call it.
func (f *Fake) SeedACPSession() {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.hostLocked("estudio")
	if h == nil {
		return
	}
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	ok := true
	view := &proto.View{Name: ACPSession, Epoch: Epoch, Revision: 9, Status: "waiting", StatusReason: "permission",
		Attention: proto.ViewAttention{Set: true, Reason: "waiting", Since: ago(2 * time.Minute)}, Cwd: "~/src/agentd",
		Title:  "Revisar el plan ACP",
		Dialog: &proto.ViewDialog{Question: "Permitir Edit internal/acp/client.go"},
		Options: []proto.ViewOption{
			{ID: "allow_once", Label: "Permitir una vez", Index: 1, Kind: "permission", Confidence: 1},
			{ID: "allow_always", Label: "Permitir siempre", Index: 2, Kind: "permission", Confidence: 1},
			{ID: "reject_once", Label: "Rechazar", Index: 3, Kind: "permission", Confidence: 1},
		},
		Input: proto.ViewInput{State: "empty"},
		Chat: &proto.ChatResult{Name: ACPSession, Source: proto.ChatSourceACP, Status: "waiting", Epoch: Epoch, Revision: 9,
			Items: []proto.ChatItem{
				{ID: "u1", Kind: proto.ChatUser, Text: "Añade el cliente ACP con un agente falso para los tests."},
				{ID: "r1", Kind: proto.ChatReasoning, Title: "Pensando", Text: "Primero leo el plan y el contrato de proto."},
				{ID: "t1", Kind: proto.ChatTool, Title: "Read docs/plans/agentd/plans/acp-sessions_plan.md", Tool: "read", OK: &ok,
					Text: "# ACP sessions plan\n…"},
				{ID: "a1", Kind: proto.ChatAgent, Text: "He leído el plan. Voy a crear `internal/acp/client.go` con el cliente JSON-RPC."},
				{ID: "t2", Kind: proto.ChatTool, Title: "Edit internal/acp/client.go", Tool: "edit", Running: true},
			}},
	}
	inf := &proto.SessionInfo{Name: ACPSession, State: "running", Cwd: view.Cwd, Profile: "claude", Status: "waiting",
		Attention: true, Turn: 2, Revision: view.Revision, Preview: view.Dialog.Question, StartedAt: ago(time.Hour),
		Mode: proto.RunModeACP, ACP: &proto.ACPInfo{Agent: &proto.ACPAgent{Name: "claude-code-acp", Version: "0.9.0"}, SessionID: "sess-acp-1"}}
	r := &sessRec{s: backend.Session{HostID: "estudio", Source: backend.SourceAgentd, Name: ACPSession, Harness: "claude",
		Project: "agentd", Status: "waiting", Attention: true, Preview: inf.Preview, Updated: ago(2 * time.Minute), Info: inf,
		Mode: proto.RunModeACP}, view: view, reply: "● Edit aplicado: internal/acp/client.go (+120)"}
	f.sessions = append(f.sessions, r)
	h.st.Sessions++
	f.publishLocked()
}

// acpLaunchLocked turns a new agentd session into an ACP one, refusing what
// the daemon would refuse: a host without proto.FeatureACP or a harness
// without an ACP adapter.
func (f *Fake) acpLaunchLocked(h *hostRec, harness string, s *backend.Session, r *sessRec) error {
	if !slices.Contains(h.features, proto.FeatureACP) {
		return proto.Errorf(proto.CodeInvalid, "unknown field \"mode\"")
	}
	ok := false
	for _, b := range h.harnesses {
		if b.Name == harness {
			ok = b.ACPAvailable
		}
	}
	if !ok {
		return proto.Errorf(proto.CodeInvalid, "profile %s has no acp_cmd on this host", harness)
	}
	s.Mode = proto.RunModeACP
	s.Info.Mode = proto.RunModeACP
	s.Info.Cols, s.Info.Rows = 0, 0
	r.view.Chat = &proto.ChatResult{Name: s.Name, Source: proto.ChatSourceACP, Status: r.view.Status, Epoch: Epoch, Revision: r.view.Revision}
	return nil
}

// acpMirrorLocked appends an ACP session's new view lines to its chat (the
// fake's prompts, answers and choices write view lines).
func (f *Fake) acpMirrorLocked(r *sessRec) {
	v := r.view
	if !r.s.ACP() || v == nil || v.Chat == nil {
		return
	}
	for ; r.acpSeen < len(v.Lines); r.acpSeen++ {
		l := v.Lines[r.acpSeen]
		text := strings.TrimSpace(l.Text)
		if text == "" || l.Role == "dialog" {
			continue
		}
		it := proto.ChatItem{Kind: proto.ChatAgent, Text: strings.TrimPrefix(text, "● ")}
		switch {
		case strings.HasPrefix(text, "❯ "):
			it = proto.ChatItem{Kind: proto.ChatUser, Text: strings.TrimPrefix(text, "❯ ")}
		case l.Role == "status":
			it = proto.ChatItem{Kind: proto.ChatSystem, Text: text}
		}
		v.Chat.Items = append(v.Chat.Items, it)
	}
	if v.Status != "waiting" {
		for i := range v.Chat.Items {
			v.Chat.Items[i].Running = false
		}
	}
	v.Chat.Status, v.Chat.Revision = v.Status, v.Revision
}

// SetACP sets whether a host's daemon serves proto.FeatureACP (tests).
func (f *Fake) SetACP(hostID string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.hostLocked(hostID)
	if h == nil {
		return
	}
	h.features = slices.DeleteFunc(h.features, func(s string) bool { return s == proto.FeatureACP })
	if on {
		h.features = append(h.features, proto.FeatureACP)
	}
}
