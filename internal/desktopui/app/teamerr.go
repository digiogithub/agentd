package app

import (
	"errors"
	"strings"

	"github.com/digiogithub/agentd/internal/proto"
)

// Team error texts (Spanish, shown in Ajustes > Equipos, the Equipo sheet of
// a session and the Panel): what went wrong and what to do. ErrorText is
// worded for acts on a terminal ("El menú cambió", "Hay texto a medio
// escribir"), which is wrong for team ops.

// SessionIdentityText explains why every team op is refused when the daemon
// resolves this app as one of its sessions: it was started from an agent's
// terminal (process ancestry), so it is that agent and not the person.
func SessionIdentityText(session string) string {
	who := "una sesión de agente"
	if session != "" {
		who = "la sesión «" + session + "»"
	}
	return "agentd te identifica como " + who + ", no como persona: esta app se abrió desde la terminal de un agente. " +
		"Las operaciones de equipo, las aprobaciones y las firmas solo las puede hacer una persona. " +
		"Cierra la app y ábrela desde el menú de aplicaciones o desde una terminal normal (fuera de agentd)."
}

// sessionRefusal reports whether a daemon error is a "humans only" refusal
// of a session caller (the daemon's wording: "only a human may use team
// ops", "only a human answers or confirms team asks", ...).
func sessionRefusal(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "only a human") || strings.Contains(low, "humans only") || strings.Contains(low, "only humans")
}

// remoteMsg is the daemon's own message (English, never secrets), or the
// error text.
func remoteMsg(err error) string {
	var re *proto.RemoteError
	if errors.As(err, &re) && re.Msg != "" {
		return re.Msg
	}
	var ce *proto.CodedError
	if errors.As(err, &ce) {
		return ce.Error()
	}
	return err.Error()
}

// TeamErrorText turns the error of a team op into a sentence that says what
// went wrong and what to do, with the daemon's detail at the end.
func TeamErrorText(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.TrimSpace(remoteMsg(err))
	detail := ""
	if msg != "" {
		detail = " (detalle: " + msg + ")"
	}
	low := strings.ToLower(msg)
	switch proto.CodeOf(err) {
	case proto.CodeForbidden:
		switch {
		case sessionRefusal(msg):
			return SessionIdentityText("")
		case strings.Contains(low, "reviewer"):
			return "No eres revisor de esta consulta: solo las personas a las que va dirigida pueden responderla." + detail
		case strings.Contains(low, "owner"):
			return "Solo el dueño del agente que preguntó puede confirmar o aprobar esto." + detail
		case strings.Contains(low, "not joined"):
			return "La sesión no está unida a ningún equipo todavía: elige canales y pulsa «Unirse»." + detail
		case strings.Contains(low, "admin"):
			return "Hace falta ser administrador del equipo para esto: pídeselo a un administrador o que lo haga él." + detail
		case strings.Contains(low, "relay") || strings.Contains(low, "device") || strings.Contains(low, "scope"):
			return "Este dispositivo no tiene permiso para gestionar equipos en este host (hace falta un dispositivo propio con permiso de operar)." + detail
		case strings.Contains(low, "secret"):
			return "El mensaje parece llevar un secreto y no se envió." + detail
		case strings.Contains(low, "frozen"):
			return "El canal está congelado: no admite mensajes nuevos." + detail
		}
		return "El daemon o el hub no lo permiten." + detail
	case proto.CodeConflict:
		return "El equipo cambió mientras tanto (otra versión del roster, un grupo o una solicitud ya decidida): pulsa «Actualizar» y vuelve a intentarlo." + detail
	case proto.CodeNotReady:
		if strings.Contains(low, "not in the roster") || strings.Contains(low, "no roster") {
			return "El daemon de este host aún no está en el roster del equipo: un administrador tiene que aprobarlo (o crea el equipo si eres quien lo inició)." + detail
		}
		return "El equipo no está listo en este host (sin conexión con el hub o cargando): espera a que el estado sea «en línea» y vuelve a intentarlo." + detail
	case proto.CodeNotFound:
		return "No existe (quizá se resolvió o se quitó desde otro dispositivo): pulsa «Actualizar»." + detail
	case proto.CodeInvalid:
		if strings.Contains(low, "unknown op") {
			return "El agentd de este host es antiguo y no tiene esta operación de equipo: actualízalo." + detail
		}
		return "El daemon rechazó la petición por no ser válida." + detail
	case proto.CodeExists:
		return "Ya existe: no hace falta repetirlo." + detail
	case proto.CodeBusy:
		return "Demasiadas solicitudes seguidas: prueba dentro de un rato." + detail
	case proto.CodeVerifyFailed:
		return "La verificación de firmas falló: no se ha firmado ni enviado nada." + detail
	case proto.CodeTimeout:
		return "El host o el hub no respondieron a tiempo: comprueba la conexión y vuelve a intentarlo." + detail
	case proto.CodeExited:
		return "La sesión ha terminado: no puede unirse a un equipo." + detail
	}
	// No code: the desktop's own explanations (device key, roster checks,
	// already in Spanish) or a transport error.
	if t := ErrorText(err); t != err.Error() {
		return t
	}
	return msg
}
