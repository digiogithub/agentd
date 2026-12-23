// Package teamadmin builds and signs team roster updates for the desktop
// (design docs/design/team-channels.md §5-§7): the pure, MyGo-free part of the
// Ajustes > Equipos page. It turns a daemon's team_members answer into a
// verified roster, derives roster N+1 (add a member, add a device) or the
// genesis roster, and signs the statement with this computer's device key.
// The exact body bytes (compact json.Marshal) are kept for hashing and
// sending. Nothing here logs; keys and signatures never leave the results.
package teamadmin

import (
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/digiogithub/agentd/internal/desktopui/devicekey"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// Errors with a message fit for the UI (Spanish: the page shows them).
var (
	ErrNoRoster = errors.New("el equipo aún no tiene roster")
	ErrNoHost   = errors.New("actualiza el daemon: no informa de su clave de host (host_key), necesaria para el roster inicial")
)

// NotAdminError explains why this device cannot sign the next roster.
type NotAdminError struct {
	KID    string
	Reason string
}

func (e *NotAdminError) Error() string { return e.Reason }

// ParseHead rebuilds the verified head roster from a team_members answer:
// the body hash must match the statement and the body must validate. The
// signature chain is the daemon's job (it only stores verified heads).
func ParseHead(r *proto.TeamMembersResult) (*team.Roster, error) {
	raw, err := team.DecodeB64(r.Body)
	if err != nil {
		return nil, fmt.Errorf("roster: cuerpo no es base64url: %w", err)
	}
	st := team.SignedRoster{
		RosterStatement: team.RosterStatement{Team: r.Statement.Team, Version: r.Statement.Version, Prev: r.Statement.Prev,
			Body: r.Statement.Body, IssuedAt: r.Statement.IssuedAt},
		Signature: team.Signature{KID: r.Statement.KID, Sig: r.Statement.Sig},
	}
	if _, err := st.Bytes(); err != nil {
		return nil, err
	}
	if team.HashHex(raw) != st.Body {
		return nil, team.ErrBodyMismatch
	}
	b, err := team.ParseRosterBody(raw)
	if err != nil {
		return nil, err
	}
	if b.Team != st.Team || b.Version != st.Version {
		return nil, team.ErrBodyMismatch
	}
	return &team.Roster{Statement: st, Raw: raw, Body: b}, nil
}

// CheckAdmin reports why the device kid cannot sign the next version of head
// (nil when it is an admin device of the current roster).
func CheckAdmin(head *team.Roster, kid string) error {
	return CheckAdminPending(head, kid, nil)
}

// Key states of this computer's device key in a team (KeyState).
const (
	KeyNone     = "none"     // no device key on this computer yet
	KeyUnlisted = "unlisted" // a key, neither in the roster nor pending
	KeyPending  = "pending"  // registered with team_device_add, waiting for an admin
	KeyMember   = "member"   // in the roster, not an admin device
	KeyAdmin    = "admin"    // an admin device: signs roster updates
)

// KeyState says where the device kid stands in head (nil = no roster yet)
// and pending (nil = unknown). kid "" = no key on this computer.
func KeyState(head *team.Roster, kid string, pending *proto.TeamPendingResult) string {
	if kid == "" {
		return KeyNone
	}
	if head != nil {
		if m, d, ok := head.Body.DeviceByKID(kid); ok {
			if d.Admin && m.Role == team.RoleAdmin {
				return KeyAdmin
			}
			return KeyMember
		}
	}
	if pending != nil {
		for _, d := range pending.Devices {
			if d.KID == kid {
				return KeyPending
			}
		}
	}
	return KeyUnlisted
}

// CheckAdminPending is CheckAdmin with the pending lists, so a key that is
// registered but not approved yet gets its own explanation. Every reason
// says what to do.
func CheckAdminPending(head *team.Roster, kid string, pending *proto.TeamPendingResult) error {
	name := "el equipo"
	if head != nil {
		name = head.Body.Team
	}
	switch KeyState(head, kid, pending) {
	case KeyAdmin:
		return nil
	case KeyNone:
		return &NotAdminError{Reason: "Este ordenador aún no tiene clave de dispositivo: pulsa «Registrar este equipo» y pide a un administrador " +
			"que apruebe el dispositivo como administrador antes de firmar cambios."}
	case KeyPending:
		return &NotAdminError{KID: kid, Reason: "La clave de este ordenador (" + kid + ") está registrada en " + name +
			" pero pendiente: un administrador tiene que aprobar el dispositivo (por ejemplo desde la app móvil, en Equipo > Pendientes). " +
			"Hasta entonces, aprueba desde ese otro dispositivo."}
	case KeyMember:
		m, _, _ := head.Body.DeviceByKID(kid)
		if m.Role != team.RoleAdmin {
			return &NotAdminError{KID: kid, Reason: "Tu usuario (" + m.User + ") no es administrador de " + name +
				": solo los administradores firman cambios del equipo. Pídeselo a un administrador."}
		}
		return &NotAdminError{KID: kid, Reason: "La clave de este ordenador (" + kid + ") está en el roster de " + name +
			" sin permiso de administrador (la app móvil aprueba los dispositivos así). Aprueba desde un dispositivo administrador " +
			"(la app móvil), o que un dispositivo administrador de escritorio la marque con «Hacer administrador»."}
	}
	return &NotAdminError{KID: kid, Reason: "La clave de este ordenador (" + kid + ") no está en el roster de " + name +
		": pulsa «Registrar este equipo» y pide a un administrador que apruebe el dispositivo antes de firmar cambios."}
}

// Next is a signed roster ready for team_roster_propose.
type Next struct {
	Statement proto.TeamRosterStatement
	Body      string // base64url of Raw
	Raw       []byte // the exact body bytes the statement hashes
	Version   uint64
}

// Update is the body of the next roster: the parsed form for checks and the
// exact bytes to hash and send. Raw is nil for a body built from scratch
// (Sign marshals Body then).
type Update struct {
	Body team.RosterBody
	Raw  []byte
}

// FromBody wraps a body built from scratch (the genesis roster).
func FromBody(b team.RosterBody) Update { return Update{Body: b} }

func deviceFromPending(d proto.TeamPendingDevice, admin bool) (team.Device, error) {
	// The kid is derived from the key, never taken on trust (as the mobile app).
	spki, err := team.DecodeB64(d.Pub)
	if err != nil || team.KeyID(spki) != d.KID {
		return team.Device{}, fmt.Errorf("el dispositivo pendiente %s no corresponde a su clave pública: no se firma", d.KID)
	}
	return team.Device{KID: d.KID, Pub: d.Pub, Name: d.Name, HW: d.HW, Level: d.Level, Admin: admin}, nil
}

type rawObj = map[string]json.RawMessage

func decodeObj(raw []byte) (rawObj, error) {
	var o rawObj
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil, fmt.Errorf("roster: %w", err)
	}
	if o == nil {
		return nil, errors.New("roster: cuerpo vacío")
	}
	return o, nil
}

// patch applies fn to the head body as a raw JSON object, so fields this
// build does not know (a newer roster format) survive into version+1, bumps
// the version and checks the result.
func patch(head *team.Roster, fn func(o rawObj) error) (Update, error) {
	o, err := decodeObj(head.Raw)
	if err != nil {
		return Update{}, err
	}
	v, _ := json.Marshal(head.Body.Version + 1)
	o["version"] = v
	if err := fn(o); err != nil {
		return Update{}, err
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return Update{}, err
	}
	b, err := team.ParseRosterBody(raw)
	if err != nil {
		return Update{}, err
	}
	return Update{Body: b, Raw: raw}, nil
}

// AddMember returns head's body + the pending member as version+1: its host
// (key and label from the pending request), its pending devices (admin
// devices only for the admin role), role, areas and since = version+1 (as
// the mobile app: group statements signed before an earlier removal cannot
// be replayed, design §18.4). Display defaults to the user. Unknown fields
// of the head body are kept.
func AddMember(head *team.Roster, p proto.TeamPendingMember, devices []proto.TeamPendingDevice, role string, areas ...string) (Update, error) {
	if !team.ValidUser(p.User) {
		return Update{}, fmt.Errorf("usuario %q no válido", p.User)
	}
	if _, ok := head.Body.MemberByUser(p.User); ok {
		return Update{}, fmt.Errorf("%s ya está en el roster", p.User)
	}
	switch role {
	case team.RoleAdmin, team.RoleMember, team.RoleObserver, team.RoleGuest:
	default:
		return Update{}, fmt.Errorf("rol %q no válido", role)
	}
	display := p.Display
	if display == "" {
		display = p.User
	}
	m := team.Member{User: p.User, Display: display, Role: role, Areas: areas, Since: head.Body.Version + 1,
		Hosts: []team.Host{{Key: p.HostKey, Label: p.HostLabel}}}
	for _, d := range devices {
		if d.User == p.User {
			dev, err := deviceFromPending(d, role == team.RoleAdmin)
			if err != nil {
				return Update{}, err
			}
			m.Devices = append(m.Devices, dev)
		}
	}
	return patch(head, func(o rawObj) error {
		var members []json.RawMessage
		if raw, ok := o["members"]; ok {
			if err := json.Unmarshal(raw, &members); err != nil {
				return err
			}
		}
		mr, err := json.Marshal(m)
		if err != nil {
			return err
		}
		o["members"], err = json.Marshal(append(members, mr))
		return err
	})
}

// AddDevice returns head's body + a pending device of an existing member as
// version+1 (an admin device when the member is an admin). Unknown fields of
// the head body, of the member and of its devices are kept.
func AddDevice(head *team.Roster, d proto.TeamPendingDevice) (Update, error) {
	m, ok := head.Body.MemberByUser(d.User)
	if !ok {
		return Update{}, fmt.Errorf("%s no está en el roster: aprueba primero al miembro", d.User)
	}
	if _, _, dup := head.Body.DeviceByKID(d.KID); dup {
		return Update{}, fmt.Errorf("el dispositivo %s ya está en el roster", d.KID)
	}
	dev, err := deviceFromPending(d, m.Role == team.RoleAdmin)
	if err != nil {
		return Update{}, err
	}
	dr, err := json.Marshal(dev)
	if err != nil {
		return Update{}, err
	}
	return patch(head, func(o rawObj) error {
		var members []json.RawMessage
		if err := json.Unmarshal(o["members"], &members); err != nil {
			return err
		}
		for i, mr := range members {
			mo, err := decodeObj(mr)
			if err != nil {
				return err
			}
			var user string
			_ = json.Unmarshal(mo["user"], &user)
			if user != d.User {
				continue
			}
			var devs []json.RawMessage
			if raw, ok := mo["devices"]; ok {
				if err := json.Unmarshal(raw, &devs); err != nil {
					return err
				}
			}
			if mo["devices"], err = json.Marshal(append(devs, dr)); err != nil {
				return err
			}
			if members[i], err = json.Marshal(mo); err != nil {
				return err
			}
			o["members"], err = json.Marshal(members)
			return err
		}
		return fmt.Errorf("%s no está en el roster", d.User)
	})
}

// AddHost returns head's body with one more host key under member user as
// version+1: a host key rotation (agentd relay rekey) adds the prepared key
// while the current one still links. A key listed under any member is
// refused. Unknown fields of the head body, the member and its hosts are
// kept.
func AddHost(head *team.Roster, user, key, label string) (Update, error) {
	m, ok := head.Body.MemberByUser(user)
	if !ok {
		return Update{}, fmt.Errorf("%s no está en el roster", user)
	}
	if raw, err := team.DecodeB64(key); err != nil || len(raw) != 32 {
		return Update{}, fmt.Errorf("la clave de host no es válida")
	}
	if owner, dup := head.Body.MemberByHostKey(key); dup {
		return Update{}, fmt.Errorf("la clave ya está en el roster (host de %s)", owner.User)
	}
	if len(m.Hosts) >= team.MaxHosts {
		return Update{}, fmt.Errorf("%s ya tiene %d hosts", user, team.MaxHosts)
	}
	hr, err := json.Marshal(team.Host{Key: key, Label: label})
	if err != nil {
		return Update{}, err
	}
	return patchHosts(head, user, func(hosts []json.RawMessage) ([]json.RawMessage, error) {
		return append(hosts, hr), nil
	})
}

// RemoveHost returns head's body without host key under member user as
// version+1 (the previous key after a rotation, or a host that is gone). A
// member's last host is refused: remove the member instead.
func RemoveHost(head *team.Roster, user, key string) (Update, error) {
	m, ok := head.Body.MemberByUser(user)
	if !ok {
		return Update{}, fmt.Errorf("%s no está en el roster", user)
	}
	found := false
	for _, h := range m.Hosts {
		found = found || h.Key == key
	}
	if !found {
		return Update{}, fmt.Errorf("ese host no es de %s", user)
	}
	if len(m.Hosts) == 1 {
		return Update{}, fmt.Errorf("es el único host de %s: no se puede quitar", user)
	}
	return patchHosts(head, user, func(hosts []json.RawMessage) ([]json.RawMessage, error) {
		out := hosts[:0:0]
		for _, hr := range hosts {
			ho, err := decodeObj(hr)
			if err != nil {
				return nil, err
			}
			var k string
			_ = json.Unmarshal(ho["key"], &k)
			if k != key {
				out = append(out, hr)
			}
		}
		return out, nil
	})
}

// patchHosts applies fn to the raw hosts list of member user.
func patchHosts(head *team.Roster, user string, fn func([]json.RawMessage) ([]json.RawMessage, error)) (Update, error) {
	return patch(head, func(o rawObj) error {
		var members []json.RawMessage
		if err := json.Unmarshal(o["members"], &members); err != nil {
			return err
		}
		for i, mr := range members {
			mo, err := decodeObj(mr)
			if err != nil {
				return err
			}
			var u string
			_ = json.Unmarshal(mo["user"], &u)
			if u != user {
				continue
			}
			var hosts []json.RawMessage
			if raw, ok := mo["hosts"]; ok {
				if err := json.Unmarshal(raw, &hosts); err != nil {
					return err
				}
			}
			if hosts, err = fn(hosts); err != nil {
				return err
			}
			if mo["hosts"], err = json.Marshal(hosts); err != nil {
				return err
			}
			if members[i], err = json.Marshal(mo); err != nil {
				return err
			}
			o["members"], err = json.Marshal(members)
			return err
		}
		return fmt.Errorf("%s no está en el roster", user)
	})
}

// PromoteDevice returns head's body with device kid of an admin member
// marked admin as version+1 (a device approved by the mobile app is never an
// admin one). Unknown fields of the head body, the member and its devices
// are kept.
func PromoteDevice(head *team.Roster, kid string) (Update, error) {
	m, d, ok := head.Body.DeviceByKID(kid)
	switch {
	case !ok:
		return Update{}, fmt.Errorf("el dispositivo %s no está en el roster", kid)
	case m.Role != team.RoleAdmin:
		return Update{}, fmt.Errorf("%s no es administrador: sus dispositivos no pueden firmar cambios", m.User)
	case d.Admin:
		return Update{}, fmt.Errorf("el dispositivo %s ya es de administrador", kid)
	}
	return patch(head, func(o rawObj) error {
		var members []json.RawMessage
		if err := json.Unmarshal(o["members"], &members); err != nil {
			return err
		}
		for i, mr := range members {
			mo, err := decodeObj(mr)
			if err != nil {
				return err
			}
			var devs []json.RawMessage
			if raw, ok := mo["devices"]; ok {
				if err := json.Unmarshal(raw, &devs); err != nil {
					return err
				}
			}
			for j, dr := range devs {
				do, err := decodeObj(dr)
				if err != nil {
					return err
				}
				var k string
				_ = json.Unmarshal(do["kid"], &k)
				if k != kid {
					continue
				}
				do["admin"] = json.RawMessage("true")
				if devs[j], err = json.Marshal(do); err != nil {
					return err
				}
				if mo["devices"], err = json.Marshal(devs); err != nil {
					return err
				}
				if members[i], err = json.Marshal(mo); err != nil {
					return err
				}
				o["members"], err = json.Marshal(members)
				return err
			}
		}
		return fmt.Errorf("el dispositivo %s no está en el roster", kid)
	})
}

// GeneralChannel is the channel every genesis roster declares.
const GeneralChannel = "general"

// ChannelOption adjusts the channel AddChannel creates.
type ChannelOption func(*team.Channel)

// WithMembers restricts the channel to these users ("*" = everyone).
func WithMembers(users ...string) ChannelOption {
	return func(c *team.Channel) { c.Members = users }
}

// AddChannel returns head's body + a channel as version+1. The default is a
// team-wide channel the whole team reads and posts to (members and post
// "*", as the genesis #general). Unknown fields of the head body are kept.
func AddChannel(head *team.Roster, name string, opts ...ChannelOption) (Update, error) {
	if !team.ValidName(name) {
		return Update{}, fmt.Errorf("nombre de canal %q no válido: usa a-z, 0-9, punto, guion o guion bajo (máx. 64)", name)
	}
	for _, c := range head.Body.Channels {
		if c.Name == name {
			return Update{}, fmt.Errorf("el canal #%s ya existe", name)
		}
	}
	ch := team.Channel{Name: name, Members: []string{"*"}, Post: []string{"*"}}
	for _, o := range opts {
		o(&ch)
	}
	cr, err := json.Marshal(ch)
	if err != nil {
		return Update{}, err
	}
	return patch(head, func(o rawObj) error {
		var chans []json.RawMessage
		if raw, ok := o["channels"]; ok {
			if err := json.Unmarshal(raw, &chans); err != nil {
				return err
			}
		}
		var err error
		o["channels"], err = json.Marshal(append(chans, cr))
		return err
	})
}

// RemoveChannel returns head's body without the channel as version+1.
// Unknown fields of the head body and of the other channels are kept.
func RemoveChannel(head *team.Roster, name string) (Update, error) {
	return patch(head, func(o rawObj) error {
		var chans []json.RawMessage
		if raw, ok := o["channels"]; ok {
			if err := json.Unmarshal(raw, &chans); err != nil {
				return err
			}
		}
		var kept []json.RawMessage
		for _, cr := range chans {
			co, err := decodeObj(cr)
			if err != nil {
				return err
			}
			var n string
			_ = json.Unmarshal(co["name"], &n)
			if n != name {
				kept = append(kept, cr)
			}
		}
		if len(kept) == len(chans) {
			return fmt.Errorf("el canal #%s no existe", name)
		}
		if len(kept) == 0 {
			delete(o, "channels")
			return nil
		}
		var err error
		o["channels"], err = json.Marshal(kept)
		return err
	})
}

// GenesisBody is roster version 1: this user as admin with this daemon's host
// key and this computer as admin device, plus a team-wide #general channel.
func GenesisBody(teamName, user, display, hostKey, hostLabel string, dev devicekey.Info, devName string) (team.RosterBody, error) {
	if hostKey == "" {
		return team.RosterBody{}, ErrNoHost
	}
	b := team.RosterBody{Team: teamName, Version: 1, Name: teamName, Members: []team.Member{{
		User: user, Display: display, Role: team.RoleAdmin,
		Hosts:   []team.Host{{Key: hostKey, Label: hostLabel}},
		Devices: []team.Device{{KID: dev.KID, Pub: dev.Pub(), Name: devName, HW: dev.HW, Level: dev.Level, Admin: true}},
	}},
		// Same as the mobile app's genesis: a team-wide #general, so agents can
		// join a channel right away.
		Channels: []team.Channel{{Name: GeneralChannel, Members: []string{"*"}, Post: []string{"*"}}}}
	return b, b.Validate()
}

// Sign signs body as the next version after prev (nil = genesis) with priv.
// For a non-genesis version priv must be an admin device of prev (CheckAdmin).
func Sign(priv *ecdsa.PrivateKey, prev *team.Roster, u Update, now time.Time) (*Next, error) {
	body, raw := u.Body, u.Raw
	if raw == nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	st := team.RosterStatement{Team: body.Team, Version: body.Version, Prev: team.GenesisPrev, Body: team.HashHex(raw),
		IssuedAt: team.FormatTime(now)}
	if prev != nil {
		if body.Version != prev.Body.Version+1 {
			return nil, fmt.Errorf("versión %d tras %d", body.Version, prev.Body.Version)
		}
		st.Prev = prev.Hash()
	} else if body.Version != 1 {
		return nil, errors.New("el roster inicial es la versión 1")
	}
	sig, err := team.SignStatement(priv, st)
	if err != nil {
		return nil, err
	}
	return &Next{
		Statement: proto.TeamRosterStatement{Team: st.Team, Version: st.Version, Prev: st.Prev, Body: st.Body,
			IssuedAt: st.IssuedAt, KID: sig.KID, Sig: sig.Sig},
		Body: team.EncodeB64(raw), Raw: raw, Version: st.Version,
	}, nil
}

// PendingDevicesOf returns the pending devices of one user.
func PendingDevicesOf(res *proto.TeamPendingResult, user string) []proto.TeamPendingDevice {
	var out []proto.TeamPendingDevice
	for _, d := range res.Devices {
		if d.User == user {
			out = append(out, d)
		}
	}
	return out
}
