package app

import (
	"net/url"
	"sort"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// TeamPath is the route of the Equipo area (team administration).
const TeamPath = "/team"

// TeamPathFor is the Equipo area opened on one team of a host.
func TeamPathFor(hostID, team string) string {
	return TeamPath + "?team=" + url.QueryEscape(hostID+"/"+team)
}

// HasTeams reports whether some host has a linked team (the Equipo sidebar
// entry shows only then).
func (l *Live) HasTeams() bool { return len(l.Teams) > 0 }

// AccessRequest is a person (Member) or a device of a member (Device) that
// asks to join a team where this daemon's user is an admin: it waits for an
// admin-signed roster (HostTeam.Pending).
type AccessRequest struct {
	HostID string
	Team   string
	Member *proto.TeamPendingMember
	Device *proto.TeamPendingDevice
}

// Key identifies the request across hosts and teams.
func (r AccessRequest) Key() string {
	if r.Device != nil {
		return "acc:" + r.HostID + "/" + r.Team + "/d:" + r.Device.KID
	}
	return "acc:" + r.HostID + "/" + r.Team + "/m:" + r.User()
}

// User is who asks (the member, or the owner of the device).
func (r AccessRequest) User() string {
	if r.Device != nil {
		return r.Device.User
	}
	if r.Member != nil {
		return r.Member.User
	}
	return ""
}

// Text is the request in one line: "beto quiere entrar en acme" or "Nuevo
// dispositivo de ana en acme".
func (r AccessRequest) Text() string {
	if r.Device != nil {
		return "Nuevo dispositivo de " + r.Device.User + " en " + r.Team
	}
	return r.User() + " quiere entrar en " + r.Team
}

// RequestedAt is when the request was made (RFC 3339, "" when unknown).
func (r AccessRequest) RequestedAt() string {
	if r.Device != nil {
		return r.Device.RequestedAt
	}
	if r.Member != nil {
		return r.Member.RequestedAt
	}
	return ""
}

// AccessRequests lists the pending members and devices of the teams where
// this user is an admin (hostID "" = every host), oldest first. Teams whose
// pending lists were not loaded add nothing.
func AccessRequests(l *Live, hostID string) []AccessRequest {
	var out []AccessRequest
	for _, ht := range l.Teams {
		if hostID != "" && ht.HostID != hostID {
			continue
		}
		out = append(out, accessRequestsOf(ht)...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].RequestedAt() < out[j].RequestedAt() })
	return out
}

func accessRequestsOf(ht backend.HostTeam) []AccessRequest {
	p := ht.Pending
	if p == nil {
		return nil
	}
	var out []AccessRequest
	for i := range p.Members {
		out = append(out, AccessRequest{HostID: ht.HostID, Team: ht.Status.Team, Member: &p.Members[i]})
	}
	for i := range p.Devices {
		out = append(out, AccessRequest{HostID: ht.HostID, Team: ht.Status.Team, Device: &p.Devices[i]})
	}
	return out
}

// TeamAttention is the Equipo sidebar badge: access requests of the teams I
// administer plus the join requests of the groups I own.
func TeamAttention(l *Live) int {
	n := len(AccessRequests(l, ""))
	for _, ht := range l.Teams {
		n += len(ht.GroupRequests())
	}
	return n
}

// ConfigPath is the route of Ajustes > Configuración del host.
const ConfigPath = "/settings/config"
