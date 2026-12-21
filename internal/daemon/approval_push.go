package daemon

// Push of typed approvals (approval.go, contract
// docs/design/api/approvals.md): reason "approval" when a record is
// submitted, "resolved" (data-mode tokens) when it closes. Never any content
// of the envelope, whatever include_preview says: ids, host and reason only.
// Open pushes are keyed by session + reason + approval id, so each record has
// its own push and is never debounced away by another one.

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/push"
)

func pushApprovalJob(ev proto.Event) (pushJob, bool) {
	var d proto.ApprovalChangedData
	if json.Unmarshal(ev.Data, &d) != nil || d.ID == "" || d.Requester == "" || d.State != proto.ApprovalPending {
		return pushJob{}, false
	}
	// The job's session slot holds the requester (a session or human:<user>).
	return pushJob{session: d.Requester, reason: proto.PushApproval, approval: d.ID, at: time.Now()}, true
}

// resolveApproval queues the resolved push of an approval's open push. No-op
// while push is off or when no push was sent for it.
func (d *daemonPush) resolveApproval(session, id string) {
	d.qmu.Lock()
	defer d.qmu.Unlock()
	if d.open == nil {
		return
	}
	key := session + "\x00" + proto.PushApproval + "\x00" + id
	if !d.open[key][0] {
		return
	}
	delete(d.open, key)
	d.enqueueLocked(pushJob{session: session, reason: proto.PushResolved, resolves: proto.PushApproval, approval: id, at: time.Now()})
}

// approvalMessage builds the FCM message of an approval job.
func (d *daemonPush) approvalMessage(j pushJob, e push.Entry) push.Message {
	human := strings.HasPrefix(j.session, "human:")
	link := "agentd://open?h=" + url.QueryEscape(d.host)
	if !human {
		link += "&s=" + url.QueryEscape(j.session)
	}
	link += "&approval=" + url.QueryEscape(j.approval)
	tag := d.host + "/" + j.session + "/" + proto.PushApproval + "/" + j.approval
	data := map[string]string{"v": "1", "host": d.host, "host_ref": e.HostRef, "requester": j.session,
		"reason": j.reason, "approval_id": j.approval, "link": link}
	if !human {
		data["session"] = j.session
	}
	title := j.session + " pide aprobación"
	if human {
		title = "Aprobación pendiente"
	}
	if j.reason == proto.PushResolved {
		data["resolves"] = j.resolves
		return push.Message{Token: e.Token, Data: data, CollapseKey: j.session, Tag: tag, DataOnly: true, Normal: true}
	}
	return push.Message{
		Token: e.Token, Title: title, Body: d.host, Data: data,
		CollapseKey: j.session, ChannelID: pushChannel, Tag: tag,
		DataOnly: d.tokenMode(e) == proto.PushModeData,
	}
}
