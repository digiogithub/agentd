package daemon

// Push of @user team messages (story AGED-US-0080): reason team_direct to
// the human when a team member wrote to them (team:<t>/@user, stored queued in
// the human mailbox by teamInbound). Title "<from_user> te escribe", body
// "<host_label> · equipo <team>" (+ the message text only with
// include_preview), data {v, host, host_ref, reason, team, message_id, link}.
// Data-mode tokens get a resolved push when the message is assigned or
// dismissed. The tap keys debounce and open pushes by "team/<team>/direct/<user>"
// in the session slot (per sender: a second message from the same person
// within the debounce window does not push again).

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/notify"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/push"
)

func teamDirectPushKey(teamName, user string) string {
	return "team/" + teamName + "/direct/" + user
}

// pushTeamDirectJob maps a mail.queued event onto a team_direct job: the
// message is addressed to a human and its sender is a team session address.
func (s *Server) pushTeamDirectJob(ev proto.Event) (pushJob, bool) {
	var m proto.MailEventData
	if json.Unmarshal(ev.Data, &m) != nil || m.Kind != "" || !strings.HasPrefix(m.To, "human:") {
		return pushJob{}, false
	}
	from, ok := teamDirectSender(m.From)
	if !ok {
		return pushJob{}, false
	}
	j := pushJob{session: teamDirectPushKey(from.Team, from.User), reason: proto.PushTeamDirect, team: from.Team,
		guser: from.User, messageID: m.ID, at: time.Now()}
	if s.pushd.cfg.IncludePreview && s.Store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if msg, err := s.Store.Get(ctx, m.ID); err == nil {
			j.text = msg.Body
		}
		cancel()
	}
	return j, true
}

// teamDirectFCM builds the FCM message of a team_direct job (or its
// resolved push).
func (d *daemonPush) teamDirectFCM(j pushJob, e push.Entry) push.Message {
	tag := d.host + "/" + j.session + "/"
	link := "agentd://open?h=" + url.QueryEscape(d.host)
	if j.reason == proto.PushResolved {
		teamName := j.team
		if p := strings.Split(j.session, "/"); teamName == "" && len(p) > 1 {
			teamName = p[1] // the key of the push it withdraws
		}
		data := map[string]string{"v": "1", "host": d.host, "host_ref": e.HostRef, "reason": proto.PushResolved,
			"resolves": j.resolves, "team": teamName, "message_id": itoa(j.messageID), "link": link}
		return push.Message{Token: e.Token, Data: data, CollapseKey: j.session, Tag: tag + j.resolves, DataOnly: true, Normal: true}
	}
	body := d.host + " · equipo " + j.team
	if d.cfg.IncludePreview {
		if t := notify.CleanText(j.text); t != "" {
			body += " · " + t
		}
	}
	data := map[string]string{"v": "1", "host": d.host, "host_ref": e.HostRef, "reason": j.reason, "team": j.team,
		"message_id": itoa(j.messageID), "link": link}
	return push.Message{Token: e.Token, Title: j.guser + " te escribe", Body: body, Data: data,
		CollapseKey: j.session, ChannelID: pushChannel, Tag: tag + j.reason, DataOnly: d.tokenMode(e) == proto.PushModeData}
}
