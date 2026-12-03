package team

// Shared resources (leases) helpers (design §5 force_release, §12, §14),
// story AGED-US-0062: lease modes and their compatibility, argument checks
// shared by the hub and the member daemons, and the check of an app-signed
// force_release statement. Leases are advisory: the fencing token makes them
// binding only for tools that check it.

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Lease states (LeaseStateResult.State, LeaseEvent.State). A request is
// queued until granted (held); a held lease ends released, expired or
// forced; a queued request withdrawn (or dropped) ends cancelled.
const (
	LeaseQueuedState    = "queued"
	LeaseHeldState      = "held"
	LeaseReleasedState  = "released"
	LeaseExpiredState   = "expired"
	LeaseForcedState    = "forced"
	LeaseCancelledState = "cancelled"
)

// Effective lease modes (LeaseInfo.Mode): exclusive and shared follow the
// resource mode; read and write are the two modes of an rw resource.
const (
	LeaseModeExclusive = "exclusive"
	LeaseModeShared    = "shared"
)

// Reasons of lease.requested beyond LeaseReasonDeadlock: escalations sent to
// the resource stewards and both owners (pinned by implementation).
const (
	LeaseReasonUnanswered = "unanswered" // no answer within LeaseRespondTimeout
	LeaseReasonRefused    = "refused"    // the holder answered refuse
	LeaseReasonETAPassed  = "eta_passed" // the holder's eta went by
)

// LeasePriorityNormal is the only priority of v1 (lease.requested.priority).
const LeasePriorityNormal = "normal"

// Lease limits (pinned by implementation).
const (
	MaxLeasePurposeRunes = 200
	MaxLeaseETAMinutes   = 24 * 60
	MaxLeaseAcquireAll   = MaxLeasesPerSession
	// LeaseForceMaxAge is how old a force_release statement's at may be.
	LeaseForceMaxAge = time.Hour
)

// ErrLeaseForce wraps every failed force_release check.
var ErrLeaseForce = errors.New("team: force_release verification failed")

var leaseIDRE = regexp.MustCompile(`^l[0-9a-f]{16}$`)

// ValidLeaseID reports whether s is a hub lease id ("l" + 16 hex).
func ValidLeaseID(s string) bool { return leaseIDRE.MatchString(s) }

// ResourceByID returns the roster's resource id.
func (b *RosterBody) ResourceByID(id string) (*Resource, bool) {
	for i := range b.Resources {
		if b.Resources[i].ID == id {
			return &b.Resources[i], true
		}
	}
	return nil, false
}

// IsSteward reports whether user is a steward of r.
func (r *Resource) IsSteward(user string) bool { return slices.Contains(r.Stewards, user) }

// EffectiveLeaseMode is the mode a request takes on resource r: exclusive and
// shared:<n> resources ignore the requested mode (it must be empty or the
// resource's own word); rw resources take read or write (empty = write, the
// safe choice).
func EffectiveLeaseMode(r *Resource, requested string) (string, error) {
	m, err := ParseMode(r.Mode)
	if err != nil {
		return "", err
	}
	switch m.Kind {
	case ModeExclusive:
		if requested != "" && requested != LeaseModeExclusive {
			return "", fmt.Errorf("resource %s is exclusive: mode must be empty or %q", r.ID, LeaseModeExclusive)
		}
		return LeaseModeExclusive, nil
	case ModeRW:
		switch requested {
		case "", LeaseWrite:
			return LeaseWrite, nil
		case LeaseRead:
			return LeaseRead, nil
		}
		return "", fmt.Errorf("resource %s is rw: mode must be %q or %q", r.ID, LeaseRead, LeaseWrite)
	}
	if requested != "" && requested != LeaseModeShared && requested != r.Mode {
		return "", fmt.Errorf("resource %s is %s: mode must be empty or %q", r.ID, r.Mode, LeaseModeShared)
	}
	return LeaseModeShared, nil
}

// LeaseCompatible reports whether a request in mode want may be granted on a
// resource of mode resMode next to holders (the modes of the leases held).
func LeaseCompatible(resMode, want string, holders []string) bool {
	m, err := ParseMode(resMode)
	if err != nil {
		return false
	}
	switch m.Kind {
	case ModeExclusive:
		return len(holders) == 0
	case ModeRW:
		if want == LeaseRead {
			return !slices.Contains(holders, LeaseWrite)
		}
		return len(holders) == 0
	}
	return len(holders) < m.Shared
}

// LeaseDuration parses a requested duration against r's max_lease: empty =
// max_lease (pinned by implementation), otherwise in (0, max_lease].
func LeaseDuration(r *Resource, s string) (time.Duration, error) {
	max, err := ParseDuration(r.MaxLease)
	if err != nil || max <= 0 {
		return 0, fmt.Errorf("resource %s: bad max_lease %q", r.ID, r.MaxLease)
	}
	if s == "" {
		return max, nil
	}
	d, err := ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("duration %q", s)
	}
	if d > max {
		return 0, fmt.Errorf("duration %s is longer than the max_lease %s of %s", d, r.MaxLease, r.ID)
	}
	return d, nil
}

// CheckLeasePurpose validates a purpose: one line of at most
// MaxLeasePurposeRunes runes (may be empty).
func CheckLeasePurpose(p string) error {
	if strings.ContainsAny(p, "\n\r\x00") || utf8.RuneCountInString(p) > MaxLeasePurposeRunes || !utf8.ValidString(p) {
		return fmt.Errorf("purpose: one line of at most %d characters", MaxLeasePurposeRunes)
	}
	return nil
}

// ValidLeaseAnswer reports whether a is a closed answer of lease_respond.
func ValidLeaseAnswer(a string) bool {
	return a == LeaseAnswerRelease || a == LeaseAnswerETA || a == LeaseAnswerRefuse
}

func forceErr(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrLeaseForce}, args...)...)
}

// CheckForceRelease checks an app-signed force_release statement: team, a
// resource of the roster (or one already removed, then admins only), signed
// by user (the caller) who is an admin or a steward of the resource, with a
// device of that user in b (approvals_require_hw applies), at not more than
// AskClockSkew in the future nor older than LeaseForceMaxAge. lease and
// resource, when not empty, must match the statement (the hub's lease). now
// zero skips the clock check.
func CheckForceRelease(s SignedForceRelease, teamName, user, lease, resource string, b *RosterBody, now time.Time) error {
	if _, err := s.Bytes(); err != nil {
		return forceErr("%v", err)
	}
	switch {
	case s.Team != teamName:
		return forceErr("statement is for team %q", s.Team)
	case s.By != user:
		return forceErr("statement is signed for %q, not for %s", s.By, user)
	case lease != "" && s.Lease != lease:
		return forceErr("statement names another lease")
	case resource != "" && s.Resource != resource:
		return forceErr("statement names another resource")
	}
	m, ok := b.MemberByUser(user)
	if !ok {
		return forceErr("%s is not a member", user)
	}
	r, listed := b.ResourceByID(s.Resource)
	if !m.IsAdmin() && (!listed || !r.IsSteward(user)) {
		return forceErr("%s is neither an admin nor a steward of %s", user, s.Resource)
	}
	if !now.IsZero() {
		at, err := ParseTime(s.At)
		if err != nil {
			return forceErr("at: %v", err)
		}
		if at.After(now.Add(AskClockSkew)) {
			return forceErr("at is in the future")
		}
		if now.Sub(at) > LeaseForceMaxAge {
			return forceErr("statement is older than %s", LeaseForceMaxAge)
		}
	}
	if err := s.Verify(ApproverResolver(b, user)); err != nil {
		return fmt.Errorf("%w: %w", ErrLeaseForce, err)
	}
	return nil
}
