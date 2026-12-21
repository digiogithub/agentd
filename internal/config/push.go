package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PushConfig is [push]: push notifications through Firebase Cloud Messaging
// (plan docs/plans/agentd/push-fcm_plan.md). Off by default.
type PushConfig struct {
	Enabled bool `toml:"enabled"`
	// CredentialsFile is the Google service account JSON (~ expanded).
	CredentialsFile string `toml:"credentials_file"`
	// On lists the reasons that push: question, permission, team_direct (default), waiting,
	// blocked, exited, turn_done, team_ask (a team ask to review), team_confirm
	// (a team ask answer to confirm), team_group_request (a group join request
	// waiting for this user's approval), team_lease (a request to give up a
	// lease was escalated and this user owns the lease or stewards its resource), team_direct (a team member wrote to this
	// user, `team:<t>/@user`).
	On []string `toml:"on"`
	// IncludePreview adds the question / dialog text to the payload (it goes
	// through Google; default false).
	IncludePreview bool `toml:"include_preview"`
	// Debounce is the minimum gap per session and reason.
	Debounce Duration `toml:"debounce"`
	// HostLabel names the host in payloads (default: hostname).
	HostLabel string `toml:"host_label"`
	// AndroidMode is how Android tokens that did not choose a mode at
	// registration get pushes: "notification" (default, drawn by the system)
	// or "data" (data-only, the app draws its own notification).
	AndroidMode string `toml:"android_mode"`
}

// Push Android modes (same values as proto.PushModes).
const (
	PushModeNotification = "notification"
	PushModeData         = "data"
)

// DefaultPushCredentials is the default credentials_file.
const DefaultPushCredentials = "~/.config/agentd/fcm-service-account.json"

// DefaultPushOn is the default `on` of [push].
var DefaultPushOn = []string{"question", "permission", "team_direct", "approval"}

var pushReasons = map[string]bool{"question": true, "permission": true, "waiting": true, "blocked": true, "exited": true, "turn_done": true,
	"team_ask": true, "team_confirm": true, "team_group_request": true, "team_lease": true, "team_direct": true, "approval": true}

func (p *PushConfig) applyDefaults() {
	if p.CredentialsFile == "" {
		p.CredentialsFile = DefaultPushCredentials
	}
	if len(p.On) == 0 {
		p.On = append([]string(nil), DefaultPushOn...)
	}
	if p.Debounce == 0 {
		p.Debounce = Duration(DefaultNotifyDebounce)
	}
	if p.AndroidMode == "" {
		p.AndroidMode = PushModeNotification
	}
}

func (p PushConfig) validate() error {
	for _, r := range p.On {
		if !pushReasons[r] {
			return fmt.Errorf("push.on: unknown reason %q (question, permission, waiting, blocked, exited, turn_done, team_ask, team_confirm, team_group_request, team_lease, team_direct)", r)
		}
	}
	if time.Duration(p.Debounce) < 0 {
		return fmt.Errorf("push.debounce must be >= 0")
	}
	if m := p.AndroidMode; m != "" && m != PushModeNotification && m != PushModeData {
		return fmt.Errorf("push.android_mode: unknown mode %q (notification, data)", m)
	}
	return nil
}

// CredentialsPath returns credentials_file with ~ expanded; it must be absolute.
func (p PushConfig) CredentialsPath() (string, error) {
	path := p.CredentialsFile
	if path == "" {
		path = DefaultPushCredentials
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("push.credentials_file: %w", err)
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("push.credentials_file must be an absolute path (or start with ~/)")
	}
	return filepath.Clean(path), nil
}

// CheckCredentialsFile verifies that path is a regular file owned by the user
// with no group/other permission bits. The content is never part of an error.
func CheckCredentialsFile(path string) error { return checkPrivateFile(path) }
