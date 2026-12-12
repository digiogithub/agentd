package daemon

// Push of team asks (design team-channels §16.1, story AGED-US-0058):
// team_ask when this user reviews a new ask, team_confirm when an answer (or
// an owner_first ask) waits for this user's confirmation. Data {v, host,
// host_ref, reason, team, ask} only: never the question or any answer text,
// whatever include_preview says. A data-mode token gets a resolved push when
// the ask leaves that state. The tap keys debounce and open pushes by
// "team/<team>/<ask>" in the session slot.

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/push"
	"github.com/digiogithub/agentd/internal/team"
)

func teamPushKey(teamName, ask string) string { return "team/" + teamName + "/" + ask }

// teamPushReason is the push reason a team.ask event raises ("" = none).
func teamPushReason(d proto.TeamAskEventData) string {
	switch {
	case d.Role == team.AskRoleReviewer && d.State == team.AskPendingReviewer:
		return proto.PushTeamAsk
	case d.Role == team.AskRoleOwner && (d.State == team.AskPendingOwner || d.State == team.AskPendingOwnerPre):
		return proto.PushTeamConfirm
	}
	return ""
}

func pushTeamAskJob(ev proto.Event) (pushJob, bool) {
	var d proto.TeamAskEventData
	if json.Unmarshal(ev.Data, &d) != nil || d.Ask == "" {
		return pushJob{}, false
	}
	r := teamPushReason(d)
	if r == "" {
		return pushJob{}, false
	}
	return pushJob{session: teamPushKey(d.Team, d.Ask), reason: r, team: d.Team, ask: d.Ask, at: time.Now()}, true
}

// pushTeamAskResolved withdraws the open team pushes of an ask whose state
// no longer needs this user.
func (s *Server) pushTeamAskResolved(ev proto.Event) {
	var d proto.TeamAskEventData
	if json.Unmarshal(ev.Data, &d) != nil || d.Ask == "" {
		return
	}
	key := teamPushKey(d.Team, d.Ask)
	var gone []string
	if d.State != team.AskPendingReviewer {
		gone = append(gone, proto.PushTeamAsk)
	}
	if d.State != team.AskPendingOwner && d.State != team.AskPendingOwnerPre {
		gone = append(gone, proto.PushTeamConfirm)
	}
	s.pushd.resolveTeam(key, d.Team, d.Ask, gone...)
}

// resolveTeam is resolve for team keys (the job carries team and ask).
func (d *daemonPush) resolveTeam(key, teamName, ask string, reasons ...string) {
	d.qmu.Lock()
	defer d.qmu.Unlock()
	if d.open == nil {
		return
	}
	for _, r := range reasons {
		k := key + "\x00" + r
		if !d.open[k][0] {
			continue
		}
		delete(d.open, k)
		d.enqueueLocked(pushJob{session: key, reason: proto.PushResolved, resolves: r, team: teamName, ask: ask, at: time.Now()})
	}
}

// pushTeamUnlinked withdraws every open push of a team this daemon was
// unlinked from: nobody will resolve them any more.
func (s *Server) pushTeamUnlinked(ev proto.Event) {
	var st proto.TeamEventData
	if json.Unmarshal(ev.Data, &st) != nil || st.State != proto.TeamUnlinked {
		return
	}
	d := &s.pushd
	prefix := teamPushKey(st.Team, "")
	d.qmu.Lock()
	defer d.qmu.Unlock()
	for k := range d.open {
		key, reason, _ := strings.Cut(k, "\x00")
		rest, ok := strings.CutPrefix(key, prefix)
		if !ok {
			continue
		}
		delete(d.open, k)
		j := pushJob{session: key, reason: proto.PushResolved, resolves: reason, team: st.Team, at: time.Now()}
		if _, lease, ok := teamLeasePushParse(key); ok {
			j.lease = lease
		} else if _, group, user, ok := teamGroupPushParse(key); ok {
			j.group, j.guser = group, user
		} else {
			j.ask = rest
		}
		d.enqueueLocked(j)
	}
}

func teamPushTitle(reason string) string {
	if reason == proto.PushTeamAsk {
		return "Tu equipo te pide una revisión"
	}
	return "Una respuesta de tu equipo espera tu confirmación"
}

// teamAskMessage builds the FCM message of a team ask job.
func (d *daemonPush) teamAskMessage(j pushJob, e push.Entry) push.Message {
	tag := d.host + "/" + j.session + "/"
	if j.reason == proto.PushResolved {
		data := map[string]string{"v": "1", "host": d.host, "host_ref": e.HostRef, "reason": proto.PushResolved,
			"resolves": j.resolves, "team": j.team, "ask": j.ask}
		return push.Message{Token: e.Token, Data: data, CollapseKey: j.session, Tag: tag + j.resolves, DataOnly: true, Normal: true}
	}
	data := map[string]string{"v": "1", "host": d.host, "host_ref": e.HostRef, "reason": j.reason, "team": j.team, "ask": j.ask}
	return push.Message{Token: e.Token, Title: teamPushTitle(j.reason), Body: d.host + " · " + j.team, Data: data,
		CollapseKey: j.session, ChannelID: pushChannel, Tag: tag + j.reason, DataOnly: d.tokenMode(e) == proto.PushModeData}
}
