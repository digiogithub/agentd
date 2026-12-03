package team

import (
	"path"
	"regexp"
	"strings"
)

// Outbound secret filter (design §11): every message a joined session sends to
// a team is checked before it leaves the host. It blocks bodies that contain
// the session's AGENTD_TOKEN, the value of an environment variable longer than
// SecretEnvMinLen whose name matches *KEY*, *TOKEN*, *SECRET* or *PASSWORD*,
// or one of the built-in token shapes, plus the team's own secret_patterns.
// A match is never reported (callers must not log it): Check only says yes or
// no.

// SecretEnvMinLen is the minimum length of an environment value checked.
const SecretEnvMinLen = 13 // "longer than 12 chars"

// secretEnvNames are the globs (upper-cased names) of secret-bearing variables.
var secretEnvNames = []string{"*KEY*", "*TOKEN*", "*SECRET*", "*PASSWORD*"}

// builtinSecretPatterns are well-known credential shapes.
var builtinSecretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`), // PEM / OpenSSH / PGP private keys
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),                         // AWS access key ids
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,255}\b`),                     // GitHub tokens
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,255}\b`),                   // GitHub fine-grained tokens
	regexp.MustCompile(`\bxox[abpr]-[A-Za-z0-9-]{10,}`),                         // Slack tokens
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`),                           // Anthropic keys
	regexp.MustCompile(`\bsk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{20,}`),            // OpenAI keys
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}\b`),                             // Google API keys
}

// SecretFilter checks outbound bodies. Its zero value checks the built-in
// patterns only.
type SecretFilter struct {
	literals []string
	extra    []*regexp.Regexp
}

// NewSecretFilter builds the filter of one session: token is its AGENTD_TOKEN
// ("" = none), env its environment (KEY=VALUE entries), extra the team's
// secret_patterns (already compiled).
func NewSecretFilter(token string, env []string, extra []*regexp.Regexp) *SecretFilter {
	f := &SecretFilter{extra: extra}
	if token != "" {
		f.literals = append(f.literals, token)
	}
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || len(v) < SecretEnvMinLen || !secretEnvName(k) {
			continue
		}
		f.literals = append(f.literals, v)
	}
	return f
}

func secretEnvName(name string) bool {
	up := strings.ToUpper(name)
	for _, g := range secretEnvNames {
		if ok, _ := path.Match(g, up); ok {
			return true
		}
	}
	return false
}

// Blocked reports whether text contains a secret.
func (f *SecretFilter) Blocked(text string) bool {
	if f != nil {
		for _, l := range f.literals {
			if strings.Contains(text, l) {
				return true
			}
		}
		for _, re := range f.extra {
			if re.MatchString(text) {
				return true
			}
		}
	}
	for _, re := range builtinSecretPatterns {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}
