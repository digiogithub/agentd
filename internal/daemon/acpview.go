package daemon

import (
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/acp"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/screen"
)

// The view of an ACP session is built from its acp.State instead of a
// screen: status starting|working|waiting|idle|exited, lines = the chat
// flattened, options = the open permission request (kind "permission", ids
// hashed with the request), dialog question = the tool call title. Revision,
// epoch, attention and the bus events follow the same rules as a terminal
// session (publishChangesLocked); the menu instance is the request id.

// OptionKindPermission is ViewOption.Kind of an ACP permission option.
const OptionKindPermission = "permission"

// acpViewDebounce coalesces bursts of session/update chunks.
const acpViewDebounce = 50 * time.Millisecond

// watchACP is watch for an ACP session: refresh on every state change.
func (v *viewState) watchACP() {
	a := v.e.acp
	for {
		ch := a.Changed()
		v.refresh()
		select {
		case <-ch:
			select {
			case <-time.After(acpViewDebounce):
			case <-a.done:
			case <-v.stop:
				return
			}
		case <-a.done:
			v.refresh()
			return
		case <-v.stop:
			return
		case <-time.After(viewMaxWake):
		}
	}
}

// fpTail is the transcript tail and total line count fed to the fingerprint.
func (v *viewState) fpTail() ([]screen.Line, int) {
	if v.e.acp != nil {
		n := len(v.acpLines)
		return v.acpLines[max(0, n-fpTailLines):], n
	}
	tail, _ := v.tail(fpTailLines)
	return tail, v.hist.Len()
}

func (v *viewState) refreshACPLocked(now time.Time) {
	a := v.e.acp
	snap := a.snapshot()
	v.acpLines = snap.lines

	// A whole turn may have run between two refreshes: publish its working
	// phase first, so the turn is recorded and announced like any other.
	if snap.promptSeq != v.acpSeen {
		v.acpSeen = snap.promptSeq
		if snap.status != screen.StatusWorking && v.pubStatus != string(screen.StatusWorking) && v.pubInit {
			v.att = screen.Next(v.att, screen.StatusResult{Status: screen.StatusWorking, Now: now})
			v.applyACPView(v.acpView(snap, screen.StatusWorking, nil), "")
		}
	}
	v.att = screen.Next(v.att, screen.StatusResult{Status: snap.status, Now: now})
	// Agent text written outside a prompt (a background job reporting back)
	// asks for the user like a finished turn does, with reason notify; it is
	// not a turn. The first observation only baselines the count.
	if snap.outSeq != v.acpOutSeen {
		if v.pubInit && snap.status == screen.StatusIdle && !v.att.Set {
			v.att.Set, v.att.Reason, v.att.Since = true, screen.ReasonNotify, now
		}
		v.acpOutSeen = snap.outSeq
	}
	v.applyACPView(v.acpView(snap, snap.status, snap.perm), permInstance(snap.perm))
}

// acpView builds the published view (without lines) for status.
func (v *viewState) acpView(snap acpSnap, status screen.Status, perm *acp.Permission) proto.View {
	view := proto.View{
		Name: v.name, Epoch: v.srv.epoch, Status: string(status), StatusReason: "acp",
		Attention: proto.ViewAttention{Set: v.att.Set, Reason: v.att.Reason, Since: v.att.Since},
		Cwd:       v.e.acp.spec.Cwd,
		Input:     proto.ViewInput{State: screen.InputEmpty},
		Options:   []proto.ViewOption{},
		Hints:     []proto.ViewHint{},
		ExitCode:  snap.exitCode,
	}
	if snap.agent != nil {
		view.Title = snap.agent.Title
		if view.Title == "" {
			view.Title = snap.agent.Name
		}
	}
	if perm != nil {
		for i, o := range perm.Options {
			view.Options = append(view.Options, proto.ViewOption{
				ID: permOptionID(perm.RequestID, o.OptionID), Label: o.Name, Index: i + 1,
				Kind: OptionKindPermission, Selected: i == 0, Confidence: 1,
			})
		}
		q := perm.Title
		if q == "" {
			q = "Permission requested"
		}
		view.Dialog = &proto.ViewDialog{Question: q}
		view.Hints = append(view.Hints, proto.ViewHint{Key: "interrupt", Action: "cancel"})
	}
	last := snap.lastOutput
	if last.IsZero() {
		last = v.e.acp.startedAt
	}
	view.IdleMS = time.Since(last).Milliseconds()
	return view
}

// applyACPView publishes view as the current one (revision, menu tracking,
// bus events).
func (v *viewState) applyACPView(view proto.View, instance string) {
	tail, total := v.fpTail()
	v.preview = previewOf(tail)
	fp := fingerprint(view, tail, total, "")
	if v.rev == 0 || fp != v.fp {
		v.rev++
		v.fp = fp
	}
	view.Revision = v.rev
	v.cur = view
	v.instance = instance
	v.inter = interactionFP(view, instance)
	v.menu.note(v.rev, instance)
	v.menu.noteInter(v.rev, v.inter)
	v.publishChangesLocked()
	v.nextWake = viewMaxWake
}

// acpDump is op dump of an ACP session: the chat flattened as plain text
// (no screen: ansi and cells are refused).
func (s *Server) acpDump(e *entry, a proto.DumpArgs) (proto.DumpResult, error) {
	if a.ANSI || a.Cells {
		return proto.DumpResult{}, errNoTerminal("dump --ansi/--cells", a.Name)
	}
	lines := e.acp.snapshot().lines
	if !a.Scrollback && len(lines) > dumpACPLines {
		lines = lines[len(lines)-dumpACPLines:]
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l.Text)
		b.WriteByte('\n')
	}
	res := proto.DumpResult{Text: b.String()}
	if a.Plain || a.Compact {
		res.Text = screen.PlainText(res.Text)
	}
	if a.Compact {
		res.Text = screen.CompactTools(res.Text)
	}
	return res, nil
}

// dumpACPLines is how many flattened chat lines a dump without scrollback
// returns (a screenful's worth, like a terminal session's screen).
const dumpACPLines = 200
