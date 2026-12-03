package config

import (
	"fmt"
	"regexp"
	"time"
)

// TeamConfig is [team.<name>]: daemon-side settings of one team (design
// docs/design/team-channels.md section 15).
type TeamConfig struct {
	// Enabled defaults to true when the table exists (nil = unset before
	// defaults; after load it is always non-nil). Use IsEnabled.
	Enabled *bool `toml:"enabled"`
	// Delivery is the default delivery mode of joins: mentions (default),
	// digest or all.
	Delivery string `toml:"delivery"`
	// Outbound is the default outbound mode of joins: auto (default) or review.
	Outbound string `toml:"outbound"`
	// DigestInterval is the gap between digest notices (default 30m, min 1m).
	DigestInterval Duration `toml:"digest_interval"`
	// SecretPatterns are extra regexps for the outbound secret filter.
	SecretPatterns []string `toml:"secret_patterns"`
}

// Team delivery and outbound modes.
const (
	TeamDeliveryMentions = "mentions"
	TeamDeliveryDigest   = "digest"
	TeamDeliveryAll      = "all"
	TeamOutboundAuto     = "auto"
	TeamOutboundReview   = "review"
)

// Digest interval bounds.
const (
	DefaultTeamDigestInterval = 30 * time.Minute
	MinTeamDigestInterval     = time.Minute
)

var teamNameRe = regexp.MustCompile(`^[a-z0-9._-]{1,64}$`)

// ValidTeamName checks a team name against [a-z0-9._-]{1,64} ("." and ".."
// are refused: names are directory names).
func ValidTeamName(name string) error { return validTeamName(name) }

func validTeamName(name string) error {
	if !teamNameRe.MatchString(name) || name == "." || name == ".." {
		return fmt.Errorf("invalid team name %q: must match [a-z0-9._-]{1,64}", name)
	}
	return nil
}

// IsEnabled reports whether the team is enabled (true when unset).
func (t TeamConfig) IsEnabled() bool { return t.Enabled == nil || *t.Enabled }

func (t *TeamConfig) applyDefaults() {
	if t.Enabled == nil {
		v := true
		t.Enabled = &v
	}
	if t.Delivery == "" {
		t.Delivery = TeamDeliveryMentions
	}
	if t.Outbound == "" {
		t.Outbound = TeamOutboundAuto
	}
	if t.DigestInterval == 0 {
		t.DigestInterval = Duration(DefaultTeamDigestInterval)
	}
}

func (t TeamConfig) validate() error {
	switch t.Delivery {
	case TeamDeliveryMentions, TeamDeliveryDigest, TeamDeliveryAll:
	default:
		return fmt.Errorf("delivery: unknown mode %q (mentions, digest, all)", t.Delivery)
	}
	switch t.Outbound {
	case TeamOutboundAuto, TeamOutboundReview:
	default:
		return fmt.Errorf("outbound: unknown mode %q (auto, review)", t.Outbound)
	}
	if time.Duration(t.DigestInterval) < MinTeamDigestInterval {
		return fmt.Errorf("digest_interval must be >= %s", MinTeamDigestInterval)
	}
	for i, p := range t.SecretPatterns {
		if _, err := regexp.Compile(p); err != nil {
			return fmt.Errorf("secret_patterns[%d]: %w", i, err)
		}
	}
	return nil
}
