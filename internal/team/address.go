package team

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// AddressPrefix starts every team address.
const AddressPrefix = "team:"

// AddressKind is the kind of a team address.
type AddressKind int

// Address kinds.
const (
	AddrChannel AddressKind = iota + 1 // team:<team>/#<channel>
	AddrUser                           // team:<team>/@<user>
	AddrSession                        // team:<team>/<user>/<session>
	AddrArea                           // team:<team>/area:<area>
)

// String names the kind.
func (k AddressKind) String() string {
	switch k {
	case AddrChannel:
		return "channel"
	case AddrUser:
		return "user"
	case AddrSession:
		return "session"
	case AddrArea:
		return "area"
	}
	return "invalid"
}

// ErrBadAddress is returned for anything that is not a team address.
var ErrBadAddress = errors.New("team: bad address")

var sessionRE = regexp.MustCompile(`^[a-zA-Z0-9._@-]+$`)

// ValidSession reports whether s is a session name (same charset as agentd sessions).
func ValidSession(s string) bool { return len(s) <= 128 && sessionRE.MatchString(s) }

// Address is a parsed team address; only the fields of its kind are set.
type Address struct {
	Kind    AddressKind
	Team    string
	Channel string
	User    string
	Session string
	Area    string
}

// IsAddress reports whether s starts with the team address prefix.
func IsAddress(s string) bool { return strings.HasPrefix(s, AddressPrefix) }

// ParseAddress parses team:<team>/#<channel>, team:<team>/@<user>,
// team:<team>/<user>/<session> or team:<team>/area:<area>.
func ParseAddress(s string) (Address, error) {
	bad := func(why string) (Address, error) {
		return Address{}, fmt.Errorf("%w %q: %s", ErrBadAddress, s, why)
	}
	rest, ok := strings.CutPrefix(s, AddressPrefix)
	if !ok {
		return bad("missing team: prefix")
	}
	teamName, target, ok := strings.Cut(rest, "/")
	if !ok || !ValidName(teamName) {
		return bad("team name")
	}
	a := Address{Team: teamName}
	switch {
	case strings.HasPrefix(target, "#"):
		a.Kind, a.Channel = AddrChannel, target[1:]
		if !ValidName(a.Channel) {
			return bad("channel name")
		}
	case strings.HasPrefix(target, "@"):
		a.Kind, a.User = AddrUser, target[1:]
		if !ValidUser(a.User) {
			return bad("user name")
		}
	case strings.HasPrefix(target, "area:"):
		a.Kind, a.Area = AddrArea, target[len("area:"):]
		if !ValidArea(a.Area) {
			return bad("area")
		}
	default:
		user, session, ok := strings.Cut(target, "/")
		if !ok || !ValidUser(user) || !ValidSession(session) {
			return bad("expected #channel, @user, area:<area> or <user>/<session>")
		}
		a.Kind, a.User, a.Session = AddrSession, user, session
	}
	return a, nil
}

// String formats the address (ParseAddress round trip).
func (a Address) String() string {
	p := AddressPrefix + a.Team + "/"
	switch a.Kind {
	case AddrChannel:
		return p + "#" + a.Channel
	case AddrUser:
		return p + "@" + a.User
	case AddrSession:
		return p + a.User + "/" + a.Session
	case AddrArea:
		return p + "area:" + a.Area
	}
	return ""
}

// ChannelAddress builds team:<team>/#<channel>.
func ChannelAddress(team, channel string) Address {
	return Address{Kind: AddrChannel, Team: team, Channel: channel}
}

// UserAddress builds team:<team>/@<user>.
func UserAddress(team, user string) Address { return Address{Kind: AddrUser, Team: team, User: user} }

// SessionAddress builds team:<team>/<user>/<session>.
func SessionAddress(team, user, session string) Address {
	return Address{Kind: AddrSession, Team: team, User: user, Session: session}
}

// AreaAddress builds team:<team>/area:<area>.
func AreaAddress(team, area string) Address { return Address{Kind: AddrArea, Team: team, Area: area} }

// Target is the team-relative part of the address ("#backend", "@beto",
// "beto/claude@api", "area:db"): the form hub ops carry in their to field.
func (a Address) Target() string {
	return strings.TrimPrefix(a.String(), AddressPrefix+a.Team+"/")
}

// ParseTarget parses a team-relative target of team.
func ParseTarget(team, target string) (Address, error) {
	return ParseAddress(AddressPrefix + team + "/" + target)
}
