package panel

import (
	"fmt"
	"sort"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/desktopui/kit"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/egoist/mygo/ui"
)

// Typed approvals (docs/design/api/approvals.md): the daemon lists the pending
// ones in its board (BoardResult.Approvals, no content). The desktop only
// shows them: they are answered on the phone with a biometric-bound key, so
// there is no approve/deny here and no approval op is ever called.

// ApprovalItem is one pending approval with where it lives.
type ApprovalItem struct {
	HostID string
	Appr   proto.BoardApproval
}

// Key identifies the approval across hosts (card state).
func (a ApprovalItem) Key() string { return fmt.Sprintf("appr:%s/%s", a.HostID, a.Appr.ID) }

// Expires is the expiry as a time (zero when missing or malformed).
func (a ApprovalItem) Expires() time.Time {
	t, _ := time.Parse(time.RFC3339, a.Appr.ExpiresAt)
	return t
}

// ApprovalItems lists the pending approvals of the host boards, oldest first
// (hostID "" = every host).
func ApprovalItems(l *app.Live, hostID string) []ApprovalItem {
	var out []ApprovalItem
	for _, hb := range l.Boards {
		if hostID != "" && hb.HostID != hostID {
			continue
		}
		for _, a := range hb.Board.Approvals {
			out = append(out, ApprovalItem{HostID: hb.HostID, Appr: a})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Appr.CreatedAt < out[j].Appr.CreatedAt })
	return out
}

// approvalExpiry words the expiry as local time: "caduca a las HH:MM" today,
// else with the date.
func approvalExpiry(exp, now time.Time) string {
	if exp.IsZero() {
		return ""
	}
	exp = exp.In(now.Location())
	if SameDay(exp, now) {
		return "caduca a las " + exp.Format("15:04")
	}
	return "caduca el " + exp.Format("02/01/2006 15:04")
}

// approvalCard is the read-only card of one pending approval.
func (v *View) approvalCard(c *ui.Context, t *kit.Tokens, it ApprovalItem, now time.Time) {
	session := it.Appr.Session
	who, text := session, session+" pide una aprobación. Apruébala o recházala en tu móvil."
	if session == "" { // a local human requester (a terminal outside agentd)
		who, text = "tu usuario", "Pedida desde tu usuario, fuera de un agente. Apruébala o recházala en tu móvil."
	}
	questionBox(c, t, "Aprobación pendiente de "+who, func() {
		ui.Text(c, "Aprobación pendiente").FontSize(13.5).FontWeight(600)
		ui.Text(c, text).FontSize(13).LineHeight(1.4).Selectable()
		if exp := approvalExpiry(it.Expires(), now); exp != "" {
			ui.Text(c, exp).FontSize(12).TextColor(t.Muted)
		}
		for _, s := range v.a.Live.Sessions {
			if s.HostID == it.HostID && s.Source == backend.SourceAgentd && s.Name == session {
				if kit.Button(c.Key("open"), kit.ButtonOpts{Variant: kit.Ghost, Label: "Abrir agente", Height: 32, FontSize: 13,
					Aria: "Abrir " + session}).Clicked() {
					v.open(s)
				}
				break
			}
		}
	})
}
