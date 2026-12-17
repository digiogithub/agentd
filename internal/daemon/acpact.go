package daemon

import (
	"context"
	"encoding/base64"
	"errors"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/acp"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/screen"
)

// acpForceWait bounds the wait for a cancelled turn to end before a forced
// prompt is sent.
const acpForceWait = 10 * time.Second

// actACP is op act on an ACP session (arguments already validated by actOp):
// prompt = session/prompt, choose = answer the permission request,
// interrupt/cancel = session/cancel (an open permission request is answered
// cancelled), keys = invalid.
func (s *Server) actACP(ctx context.Context, e *entry, who caller, a proto.ActArgs) (any, error) {
	as := e.acp
	if a.Action == proto.ActKeys {
		return nil, errNoTerminal("act keys", a.Name)
	}
	if as.State() != "running" {
		return nil, proto.Errorf(proto.CodeExited, "session %q has exited", a.Name)
	}
	switch a.Action {
	case proto.ActPrompt:
		if err := s.checkInteraction(e, who, a); err != nil {
			return nil, err
		}
		st := e.current().status
		switch st {
		case string(screen.StatusStarting):
			return nil, proto.Errorf(proto.CodeNotReady, "session %q is still starting (ACP setup)", a.Name)
		case string(screen.StatusWaiting), string(screen.StatusWorking):
			if !a.Force {
				if st == string(screen.StatusWaiting) {
					return nil, proto.Errorf(proto.CodeNotReady, "session %q waits for a permission answer (choose an option, or force cancels the turn)", a.Name)
				}
				return nil, busyErr(proto.BusyWorking, "session %q is working on a prompt; wait for the turn to end (force cancels it)", a.Name)
			}
			as.cancel()
			if !as.waitTurnEnd(ctx, acpForceWait) {
				return nil, busyErr(proto.BusyWorking, "session %q: the cancelled turn did not end within %s", a.Name, acpForceWait)
			}
		}
		if err := as.prompt(s.acpPromptBlocks(as, a.Text), OriginAct); err != nil {
			return nil, err
		}
		return s.acpActResult(e, "submitted", true), nil
	case proto.ActChoose:
		v := e.view
		v.mu.Lock()
		v.refreshLocked(time.Now())
		rev, curInst := v.rev, v.instance
		revInst, revKnown := v.menu.instanceAt(a.Revision)
		var label string
		found := false
		for _, o := range v.cur.Options {
			if o.ID == a.OptionID {
				label, found = o.Label, true
			}
		}
		v.mu.Unlock()
		if !found {
			return nil, s.conflict(e, who, "act choose: option %s is gone (the permission request was answered or replaced)", a.OptionID)
		}
		if a.Label != "" && strings.TrimSpace(a.Label) != strings.TrimSpace(label) {
			return nil, s.conflict(e, who, "act choose: option %s is now labelled %q, not %q", a.OptionID, label, a.Label)
		}
		if a.Revision != rev && (!revKnown || revInst == "" || revInst != curInst) {
			return nil, s.conflict(e, who, "act choose: revision %d is stale and the permission request was replaced since (current %d)", a.Revision, rev)
		}
		if _, err := as.answer(a.OptionID, curInst); err != nil {
			if errors.Is(err, errPermGone) {
				return nil, s.conflict(e, who, "act choose: the permission request is no longer open")
			}
			return nil, err
		}
		return s.acpActResult(e, "selected", false), nil
	default: // interrupt, cancel
		if err := s.checkInteraction(e, who, a); err != nil {
			return nil, err
		}
		st := e.current().status
		if !a.Force && st != string(screen.StatusWorking) && st != string(screen.StatusWaiting) {
			return nil, proto.Errorf(proto.CodeNotReady, "session %q is %s: nothing to %s (force overrides)", a.Name, st, a.Action)
		}
		as.cancel()
		result := "interrupted"
		if a.Action == proto.ActCancel {
			result = "cancelled"
		}
		return s.acpActResult(e, result, false), nil
	}
}

func (s *Server) acpActResult(e *entry, result string, submitted bool) proto.ActResult {
	st := e.current()
	return proto.ActResult{Revision: st.rev, Status: st.status, Result: result, Submitted: submitted}
}

// acpPromptBlocks is the prompt of an act: the text, plus an image block for
// every line that names an image this session uploaded (op upload) when the
// agent takes images (the path stays in the text either way).
func (s *Server) acpPromptBlocks(as *acpSession, text string) []acp.ContentBlock {
	blocks := []acp.ContentBlock{acp.TextBlock(text)}
	if !as.imageCapable() {
		return blocks
	}
	root, err := s.uploadsDir()
	if err != nil {
		return blocks
	}
	dir := filepath.Join(root, as.spec.Name)
	for _, l := range strings.Split(text, "\n") {
		p := strings.TrimSpace(l)
		if !filepath.IsAbs(p) || filepath.Dir(filepath.Clean(p)) != dir {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil || len(data) > proto.MaxUploadBytes {
			continue
		}
		mt := mime.TypeByExtension(filepath.Ext(p))
		if !strings.HasPrefix(mt, "image/") {
			continue
		}
		blocks = append(blocks, acp.ImageBlock(mt, base64.StdEncoding.EncodeToString(data)))
	}
	return blocks
}
