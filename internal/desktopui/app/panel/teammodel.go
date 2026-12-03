package panel

import (
	"sort"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/app"
	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// Sub-views of the Equipo view.
const (
	TeamByPerson = iota
	TeamByChannel
	TeamBoardTab
	TeamBottlenecks
	TeamResources
)

// TeamSubLabels are the segments of the sub-view toggle, in order.
var TeamSubLabels = []string{"Por persona", "Por canal", "Tablero", "Cuellos de botella", "Recursos"}

// Teams returns the linked teams of a host filter ("" = every host) in host
// then team order.
func Teams(l *app.Live, hostID string) []backend.HostTeam { return l.TeamsOf(hostID) }

// CurrentTask is the task a session is on: the first in progress, else the
// first blocked, else the next pending one (ok false when there is none).
func CurrentTask(ts []proto.Task) (proto.Task, bool) {
	for _, st := range []string{proto.TaskInProgress, proto.TaskBlocked, proto.TaskPending} {
		for _, t := range ts {
			if t.Status == st {
				return t, true
			}
		}
	}
	return proto.Task{}, false
}

// ChannelGroup is the sessions of the team published to one channel.
type ChannelGroup struct {
	Channel  string
	Sessions []TeamSession
}

// TeamSession is a published session with its owner.
type TeamSession struct {
	User    string
	Display string
	proto.TeamBoardSession
}

// Who is the owner's display name, else the user.
func (s TeamSession) Who() string {
	if s.Display != "" {
		return s.Display
	}
	return s.User
}

// NoChannel names the group of sessions that publish no channel.
const NoChannel = "Sin canal"

// ByChannel groups the sessions of a board by channel (a session in two
// channels is in both), channels sorted, NoChannel last.
func ByChannel(b *proto.TeamBoardResult) []ChannelGroup {
	if b == nil {
		return nil
	}
	idx := map[string]*ChannelGroup{}
	var names []string
	for _, m := range b.Members {
		for _, s := range m.Sessions {
			chs := s.Channels
			if len(chs) == 0 {
				chs = []string{NoChannel}
			}
			for _, ch := range chs {
				g := idx[ch]
				if g == nil {
					g = &ChannelGroup{Channel: ch}
					idx[ch] = g
					names = append(names, ch)
				}
				g.Sessions = append(g.Sessions, TeamSession{User: m.User, Display: m.Display, TeamBoardSession: s})
			}
		}
	}
	sort.Slice(names, func(i, j int) bool {
		if (names[i] == NoChannel) != (names[j] == NoChannel) {
			return names[j] == NoChannel
		}
		return names[i] < names[j]
	})
	out := make([]ChannelGroup, 0, len(names))
	for _, n := range names {
		out = append(out, *idx[n])
	}
	return out
}

// TeamCard is one task of the team Tablero.
type TeamCard struct {
	Session TeamSession
	Task    proto.Task
}

// TeamColumn is one column of the team Tablero.
type TeamColumn struct {
	Status string
	Title  string
	Cards  []TeamCard
}

// TeamColumns builds Pendiente / En curso / Bloqueada / Hecha hoy from the
// task lists of every published session (done: updated on now's local day).
func TeamColumns(b *proto.TeamBoardResult, now time.Time) []TeamColumn {
	cols := []TeamColumn{
		{Status: proto.TaskPending, Title: "Pendiente"},
		{Status: proto.TaskInProgress, Title: "En curso"},
		{Status: proto.TaskBlocked, Title: "Bloqueada"},
		{Status: proto.TaskDone, Title: "Hecha hoy"},
	}
	if b == nil {
		return cols
	}
	for _, m := range b.Members {
		for _, s := range m.Sessions {
			ts := TeamSession{User: m.User, Display: m.Display, TeamBoardSession: s}
			for _, t := range s.Tasks {
				for i := range cols {
					if cols[i].Status != t.Status || t.Status == proto.TaskDone && !SameDay(t.UpdatedAt, now) {
						continue
					}
					cols[i].Cards = append(cols[i].Cards, TeamCard{Session: ts, Task: t})
				}
			}
		}
	}
	for i := 1; i < len(cols); i++ {
		cs := cols[i].Cards
		sort.SliceStable(cs, func(a, b int) bool { return cs[a].Task.UpdatedAt.After(cs[b].Task.UpdatedAt) })
	}
	return cols
}

// Asks returns the open asks, the oldest first.
func Asks(b *proto.TeamBoardResult) []proto.TeamBoardAsk {
	if b == nil {
		return nil
	}
	out := append([]proto.TeamBoardAsk(nil), b.Asks...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Age > out[j].Age })
	return out
}

// AskAge formats an ask's age in seconds ("9 min", "2 h").
func AskAge(sec int64) string {
	d := time.Duration(sec) * time.Second
	return ShortAge(d)
}

// ShortAge is "40 s", "9 min", "3 h", "2 d".
func ShortAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return itoa64(int64(d/time.Second)) + " s"
	case d < time.Hour:
		return itoa64(int64(d/time.Minute)) + " min"
	case d < 48*time.Hour:
		return itoa64(int64(d/time.Hour)) + " h"
	}
	return itoa64(int64(d/(24*time.Hour))) + " d"
}

// MyBlocked counts the blocked tasks of this daemon's own sessions on the team
// boards that the host boards do not already list among items (a blocked task
// of someone else never counts). Boards exist only while the Equipo view is
// open, so the host board is the main source of the badge.
func MyBlocked(l *app.Live, items []Item) int {
	seen := map[string]bool{}
	for _, it := range items {
		if it.Kind == ItemBlocked {
			seen[it.Agent.Session.HostID+"/"+it.Agent.Session.Name+"/"+it.Task.ID] = true
		}
	}
	n := 0
	for _, ht := range l.Teams {
		if ht.Board == nil {
			continue
		}
		for _, m := range ht.Board.Members {
			if m.User != ht.Status.User {
				continue
			}
			for _, s := range m.Sessions {
				for _, t := range s.Tasks {
					if t.Status == proto.TaskBlocked && !seen[ht.HostID+"/"+s.Name+"/"+t.ID] {
						n++
					}
				}
			}
		}
	}
	return n
}
