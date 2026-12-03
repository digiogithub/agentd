package app

import (
	"strings"

	"github.com/digiogithub/agentd/internal/proto"
)

// Shared texts of the team groups UI (Panel > Equipo, Ajustes > Equipos,
// the session's Equipo sheet and the notifier), same wording as the mobile
// app.

// GroupLabel is the display name of a group, else its name.
func GroupLabel(g proto.TeamGroup) string {
	if g.Display != "" {
		return g.Display
	}
	return g.Name
}

// GroupLabelOf finds name among the groups and returns its label (the name
// itself when unknown).
func GroupLabelOf(groups []proto.TeamGroup, name string) string {
	for _, g := range groups {
		if g.Name == name {
			return GroupLabel(g)
		}
	}
	return name
}

// GroupJoinLabel names a join mode.
func GroupJoinLabel(join string) string {
	switch join {
	case proto.TeamGroupJoinApproval:
		return "con aprobación"
	case proto.TeamGroupJoinClosed:
		return "cerrado"
	}
	return "abierto"
}

// GroupResultText is the toast after a signed group statement: what state it
// produced for group label (user = the requester of an approve / deny).
func GroupResultText(state, label, user string) string {
	switch state {
	case proto.TeamGroupStateCreated:
		return "Grupo «" + label + "» creado: eres su propietario"
	case proto.TeamGroupStateMember:
		return "Ya eres miembro de «" + label + "»"
	case proto.TeamGroupStatePending:
		return "Solicitud enviada: falta que la aprueben en «" + label + "»"
	case proto.TeamGroupStateLeft:
		return "Has salido de «" + label + "»"
	case proto.TeamGroupStateWithdrawn:
		return "Solicitud para «" + label + "» retirada"
	case proto.TeamGroupStateDissolved:
		return "Has salido y «" + label + "» se ha disuelto"
	case proto.TeamGroupStateApproved:
		return "@" + user + " ya es miembro de «" + label + "»"
	case proto.TeamGroupStateDenied:
		return "Solicitud de @" + user + " rechazada"
	}
	return "Firmado y enviado"
}

// GroupErrText turns a group action error into the text shown to the user.
func GroupErrText(err error) string {
	msg := strings.TrimSpace(err.Error())
	switch proto.CodeOf(err) {
	case proto.CodeConflict:
		return "El grupo cambió o la acción ya no tiene efecto: " + msg
	case proto.CodeForbidden:
		return "No permitido: " + msg
	}
	return msg
}
