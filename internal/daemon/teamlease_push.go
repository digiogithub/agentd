package daemon

// Push of team lease escalations (design team-channels §12, story
// team-lease-escalation): team_lease to this daemon's user when a request to
// give up a held lease is escalated (cause refused, unanswered, eta_passed or
// deadlock) and the user owns the lease or stewards its resource. Data {v,
// host, host_ref, reason, team, resource, lease, cause, user, by}: ids and
// closed words only, never free text of another person. Data-mode tokens get
// a resolved push when the escalated lease moves on (released, forced,
// expired). The tap keys debounce and open pushes by "team/<team>/lease/<id>"
// in the session slot.

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/push"
	"github.com/digiogithub/agentd/internal/team"
)

func teamLeasePushKey(teamName, lease string) string { return "team/" + teamName + "/lease/" + lease }

// teamLeasePushParse splits a key built by teamLeasePushKey.
func teamLeasePushParse(key string) (teamName, lease string, ok bool) {
	p := strings.Split(key, "/")
	if len(p) != 4 || p[0] != "team" || p[2] != "lease" {
		return "", "", false
	}
	return p[1], p[3], true
}

func teamLeaseEscalationCause(reason string) bool {
	switch reason {
	case team.LeaseReasonRefused, team.LeaseReasonUnanswered, team.LeaseReasonETAPassed, team.LeaseReasonDeadlock:
		return true
	}
	return false
}

// teamLeaseNotified reports whether this daemon's user is the holder's owner
// or a steward of resource in team teamName.
func (s *Server) teamLeaseNotified(teamName, resource, holderUser string) bool {
	l, err := s.teamPick(teamName)
	if err != nil {
		return false
	}
	b, m, err := s.teamRoster(l)
	if err != nil {
		return false
	}
	user := m.User
	if user == "" {
		return false
	}
	if user == holderUser {
		return true
	}
	r, ok := b.ResourceByID(resource)
	if !ok {
		return false
	}
	for _, st := range r.Stewards {
		if st == user {
			return true
		}
	}
	return false
}

func (s *Server) pushTeamLeaseJob(ev proto.Event) (pushJob, bool) {
	var d proto.TeamLeaseEventData
	if json.Unmarshal(ev.Data, &d) != nil || d.State != "requested" || d.Lease == "" || d.Resource == "" ||
		!teamLeaseEscalationCause(d.Reason) {
		return pushJob{}, false
	}
	if !s.teamLeaseNotified(d.Team, d.Resource, d.HolderUser) {
		return pushJob{}, false
	}
	return pushJob{session: teamLeasePushKey(d.Team, d.Lease), reason: proto.PushTeamLease, team: d.Team, lease: d.Lease,
		resource: d.Resource, cause: d.Reason, luser: d.HolderUser, guser: d.ByUser, at: time.Now()}, true
}

// pushTeamLeaseResolved withdraws the open escalation push of a lease that
// ended.
func (s *Server) pushTeamLeaseResolved(ev proto.Event) {
	var d proto.TeamLeaseEventData
	if json.Unmarshal(ev.Data, &d) != nil || d.Team == "" || d.Lease == "" {
		return
	}
	switch d.State {
	case "released", "expired", "forced", "cancelled":
		s.pushd.resolveTeamLease(d.Team, d.Lease, d.Resource)
	}
}

// resolveTeamLease queues the resolved push of an open lease escalation push.
func (d *daemonPush) resolveTeamLease(teamName, lease, resource string) {
	key := teamLeasePushKey(teamName, lease)
	d.qmu.Lock()
	defer d.qmu.Unlock()
	if d.open == nil {
		return
	}
	k := key + "\x00" + proto.PushTeamLease
	if !d.open[k][0] {
		return
	}
	delete(d.open, k)
	d.enqueueLocked(pushJob{session: key, reason: proto.PushResolved, resolves: proto.PushTeamLease, team: teamName, lease: lease,
		resource: resource, at: time.Now()})
}

// teamLeaseCauseText is the closed-vocabulary Spanish wording of a cause.
func teamLeaseCauseText(cause string) string {
	switch cause {
	case team.LeaseReasonRefused:
		return "el titular se negó"
	case team.LeaseReasonUnanswered:
		return "sin respuesta del titular"
	case team.LeaseReasonETAPassed:
		return "venció el plazo prometido"
	case team.LeaseReasonDeadlock:
		return "bloqueo mutuo"
	}
	return cause
}

// teamLeaseMessage builds the FCM message of a team lease job.
func (d *daemonPush) teamLeaseMessage(j pushJob, e push.Entry) push.Message {
	tag := d.host + "/" + j.session + "/"
	if j.reason == proto.PushResolved {
		data := map[string]string{"v": "1", "host": d.host, "host_ref": e.HostRef, "reason": proto.PushResolved,
			"resolves": j.resolves, "team": j.team, "resource": j.resource, "lease": j.lease}
		return push.Message{Token: e.Token, Data: data, CollapseKey: j.session, Tag: tag + j.resolves, DataOnly: true, Normal: true}
	}
	data := map[string]string{"v": "1", "host": d.host, "host_ref": e.HostRef, "reason": j.reason, "team": j.team,
		"resource": j.resource, "lease": j.lease, "cause": j.cause, "user": j.luser, "by": j.guser}
	body := d.host + " · " + teamLeaseCauseText(j.cause)
	if j.guser != "" {
		body += " · pide @" + j.guser
	}
	return push.Message{Token: e.Token, Title: j.resource + ": lease escalado", Body: body, Data: data,
		CollapseKey: j.session, ChannelID: pushChannel, Tag: tag + j.reason, DataOnly: d.tokenMode(e) == proto.PushModeData}
}
