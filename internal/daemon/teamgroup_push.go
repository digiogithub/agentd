package daemon

// Push of team group join requests (design team-channels §18.11, story
// AGED-US-0071): team_group_request to this daemon's user when it is an
// approver (GroupState.Approvers: the group's owners, else every team admin)
// of a group a join request entered pending in. Data {v, host, host_ref,
// reason, team, group, user}: ids only. Data-mode tokens get a resolved push
// when the request leaves pending (approved, denied, withdrawn, or a roster
// change). The tap keys debounce and open pushes by
// "team/<team>/group/<group>/<user>" in the session slot.

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/push"
	"github.com/digiogithub/agentd/internal/team"
)

func teamGroupPushKey(teamName, group, user string) string {
	return "team/" + teamName + "/group/" + group + "/" + user
}

// teamGroupPushParse splits a key built by teamGroupPushKey.
func teamGroupPushParse(key string) (teamName, group, user string, ok bool) {
	p := strings.Split(key, "/")
	if len(p) != 5 || p[0] != "team" || p[2] != "group" {
		return "", "", "", false
	}
	return p[1], p[3], p[4], true
}

// teamGroupApprover reports whether this daemon's user approves group's
// requests in team teamName, and whether requester's request is still open.
func (s *Server) teamGroupApprover(teamName, group, requester string) (approver, pending bool) {
	l, err := s.teamPick(teamName)
	if err != nil {
		return false, false
	}
	m, ok := l.member(s.teamHostKey())
	if !ok {
		return false, false
	}
	l.withGroups(func(gs *team.GroupState, _ bool) {
		if gs == nil {
			return
		}
		for _, a := range gs.Approvers(group) {
			if a == m.User && a != requester {
				approver = true
			}
		}
		if g, ok := gs.Group(group); ok {
			for _, r := range g.Pending {
				if r.User == requester {
					pending = true
				}
			}
		}
	})
	return approver, pending
}

func (s *Server) pushTeamGroupJob(ev proto.Event) (pushJob, bool) {
	var d proto.TeamGroupEventData
	if json.Unmarshal(ev.Data, &d) != nil || d.Type != proto.TeamGroupJoin || d.State != proto.TeamGroupStatePending ||
		d.Group == "" || d.User == "" {
		return pushJob{}, false
	}
	if approver, pending := s.teamGroupApprover(d.Team, d.Group, d.User); !approver || !pending {
		return pushJob{}, false
	}
	return pushJob{session: teamGroupPushKey(d.Team, d.Group, d.User), reason: proto.PushTeamGroupRequest, team: d.Team,
		group: d.Group, guser: d.User, at: time.Now()}, true
}

// pushTeamGroupResolved withdraws open group request pushes: the request
// was approved, denied or withdrawn (team.group), or a roster change left it
// no longer pending (team.group roster, team.roster).
func (s *Server) pushTeamGroupResolved(ev proto.Event) {
	var d proto.TeamGroupEventData
	if json.Unmarshal(ev.Data, &d) != nil || d.Team == "" {
		return
	}
	dp := &s.pushd
	switch {
	case ev.Kind == proto.EvTeamGroup && d.Type == proto.TeamGroupApprove && d.Member != "":
		dp.resolveTeamGroup(d.Team, d.Group, d.Member)
	case ev.Kind == proto.EvTeamGroup && d.Type == proto.TeamGroupLeave && d.State == proto.TeamGroupStateWithdrawn:
		dp.resolveTeamGroup(d.Team, d.Group, d.User)
	case ev.Kind == proto.EvTeamRoster || d.Type == team.GroupEventRoster:
		for _, k := range dp.openTeamGroupKeys(d.Team) {
			t, g, u, _ := teamGroupPushParse(k)
			if _, pending := s.teamGroupApprover(t, g, u); !pending {
				dp.resolveTeamGroup(t, g, u)
			}
		}
	}
}

// openTeamGroupKeys lists the keys of open group request pushes of a team.
func (d *daemonPush) openTeamGroupKeys(teamName string) []string {
	d.qmu.Lock()
	defer d.qmu.Unlock()
	var out []string
	suffix := "\x00" + proto.PushTeamGroupRequest
	for k, ids := range d.open {
		key, ok := strings.CutSuffix(k, suffix)
		if !ok || !ids[0] {
			continue
		}
		if t, _, _, ok := teamGroupPushParse(key); ok && t == teamName {
			out = append(out, key)
		}
	}
	return out
}

// resolveTeamGroup queues the resolved push of an open group request push.
func (d *daemonPush) resolveTeamGroup(teamName, group, user string) {
	key := teamGroupPushKey(teamName, group, user)
	d.qmu.Lock()
	defer d.qmu.Unlock()
	if d.open == nil {
		return
	}
	k := key + "\x00" + proto.PushTeamGroupRequest
	if !d.open[k][0] {
		return
	}
	delete(d.open, k)
	d.enqueueLocked(pushJob{session: key, reason: proto.PushResolved, resolves: proto.PushTeamGroupRequest, team: teamName,
		group: group, guser: user, at: time.Now()})
}

// teamGroupMessage builds the FCM message of a team group job.
func (d *daemonPush) teamGroupMessage(j pushJob, e push.Entry) push.Message {
	tag := d.host + "/" + j.session + "/"
	if j.reason == proto.PushResolved {
		data := map[string]string{"v": "1", "host": d.host, "host_ref": e.HostRef, "reason": proto.PushResolved,
			"resolves": j.resolves, "team": j.team, "group": j.group, "user": j.guser}
		return push.Message{Token: e.Token, Data: data, CollapseKey: j.session, Tag: tag + j.resolves, DataOnly: true, Normal: true}
	}
	data := map[string]string{"v": "1", "host": d.host, "host_ref": e.HostRef, "reason": j.reason, "team": j.team,
		"group": j.group, "user": j.guser}
	return push.Message{Token: e.Token, Title: "Solicitud para unirse a un grupo", Body: d.host + " · " + j.team, Data: data,
		CollapseKey: j.session, ChannelID: pushChannel, Tag: tag + j.reason, DataOnly: d.tokenMode(e) == proto.PushModeData}
}
