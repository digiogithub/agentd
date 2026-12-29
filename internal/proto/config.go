package proto

// Ops config_get / config_set: read and edit the [relay], [push],
// [delivery] and [team.<name>] tables of the daemon's config.toml from a client (the desktop
// app's Ajustes > Configuración del host). The daemon edits only the values
// of those tables' keys in place (every comment, blank line, unknown key and
// other table is kept), keeps a backup (config.toml.bak) and
// checks that the new file loads before replacing the old one. Changes take
// effect when the daemon reloads its config: op upgrade (`agentd daemon
// upgrade`, systemd reload), which keeps the sessions running.
//
// Secrets are never returned: an inline join_token is reported as
// JoinTokenSet only, and the push credentials file as its project id and
// state. A join token given in ConfigSetArgs.JoinToken is written to the
// join_token_file (0600), never inline into config.toml.
//
// Callers: humans on the socket; owner relay devices with scope admin that are
// not limited to sessions may change [push], [delivery] and [team.*] (not [relay] nor the
// join token: a wrong relay setting would cut the device off). Sessions are
// forbidden.

const (
	OpConfigGet = "config_get" // ConfigGetArgs → ConfigView
	OpConfigSet = "config_set" // ConfigSetArgs → ConfigSetResult
)

// FeatureConfigEdit is listed in InfoResult.Features by daemons that serve
// config_get / config_set.
const FeatureConfigEdit = "config_edit"

// MaxPushCredentialsBytes caps ConfigSetArgs.PushCredentials.
const MaxPushCredentialsBytes = 64 << 10

// ConfigGetArgs has no fields today.
type ConfigGetArgs struct{}

// ConfigRelay mirrors [relay]. JoinTokenSet and JoinTokenFileOK are read-only
// (ignored by config_set): an inline join_token exists / the join_token_file
// is a regular file owned by the user with no group/other bits.
type ConfigRelay struct {
	Enabled         bool   `json:"enabled"`
	URL             string `json:"url,omitempty"`
	Label           string `json:"label,omitempty"`
	JoinTokenEnv    string `json:"join_token_env,omitempty"`
	JoinTokenFile   string `json:"join_token_file,omitempty"`
	MaxScope        string `json:"max_scope,omitempty"`
	MaxDevices      int    `json:"max_devices,omitempty"`
	JoinTokenSet    bool   `json:"join_token_set,omitempty"`
	JoinTokenFileOK bool   `json:"join_token_file_ok,omitempty"`
}

// ConfigPush mirrors [push]. Debounce is a Go duration ("30s"). The
// Credentials* fields are read-only: CredentialsOK = the file passes the
// owner/mode check and parses as a service account, CredentialsProject its
// project_id, CredentialsErr why it does not (never file content).
type ConfigPush struct {
	Enabled            bool     `json:"enabled"`
	CredentialsFile    string   `json:"credentials_file,omitempty"`
	On                 []string `json:"on,omitempty"`
	IncludePreview     bool     `json:"include_preview,omitempty"`
	Debounce           string   `json:"debounce,omitempty"`
	HostLabel          string   `json:"host_label,omitempty"`
	AndroidMode        string   `json:"android_mode,omitempty"`
	CredentialsOK      bool     `json:"credentials_ok,omitempty"`
	CredentialsProject string   `json:"credentials_project,omitempty"`
	CredentialsErr     string   `json:"credentials_err,omitempty"`
}

// ConfigDelivery mirrors [delivery] (config.DeliveryConfig). Empty values
// are the defaults: mode "idle", on_message "deliver", spawn_max 3, sessions
// = all.
type ConfigDelivery struct {
	Mode      string   `json:"mode,omitempty"`
	OnMessage string   `json:"on_message,omitempty"`
	SpawnMax  int      `json:"spawn_max,omitempty"`
	Sessions  []string `json:"sessions,omitempty"`
}

// ConfigTeam mirrors [team.<name>]. DigestInterval is a Go duration.
type ConfigTeam struct {
	Enabled        bool     `json:"enabled"`
	Delivery       string   `json:"delivery,omitempty"`
	Outbound       string   `json:"outbound,omitempty"`
	DigestInterval string   `json:"digest_interval,omitempty"`
	SecretPatterns []string `json:"secret_patterns,omitempty"`
}

// ConfigView is the answer of config_get: the values in config.toml now
// (defaults applied). Teams holds every [team.<name>] table plus every linked
// team (defaults when it has no table). ApplyNeeded says the file differs from
// what the running daemon loaded in these tables (op upgrade applies it).
// CanApply says this caller may call op upgrade (humans on the socket).
// Options lists the accepted values for the UI.
type ConfigView struct {
	Path  string                `json:"path"`
	Relay ConfigRelay           `json:"relay"`
	Push  ConfigPush            `json:"push"`
	Teams map[string]ConfigTeam `json:"teams"`
	// Delivery is [delivery] with defaults applied (nil from daemons older
	// than the delivery options).
	Delivery    *ConfigDelivery `json:"delivery,omitempty"`
	ApplyNeeded bool            `json:"apply_needed,omitempty"`
	CanApply    bool            `json:"can_apply,omitempty"`
	CanRelay    bool            `json:"can_relay,omitempty"` // may change [relay] and the join token
	Options     ConfigOptions   `json:"options"`
}

// ConfigOptions are the accepted values of enumerated keys.
type ConfigOptions struct {
	PushReasons  []string `json:"push_reasons"`
	AndroidModes []string `json:"android_modes"`
	RelayScopes  []string `json:"relay_scopes"`
	Delivery     []string `json:"delivery"`
	Outbound     []string `json:"outbound"`
	// DeliveryModes and OnMessage are the values of [delivery] mode and
	// on_message.
	DeliveryModes []string `json:"delivery_modes,omitempty"`
	OnMessage     []string `json:"on_message,omitempty"`
}

// ConfigSetArgs: nil sections are left untouched; a section given replaces
// the whole table (read-only fields ignored). Teams entries replace their
// [team.<name>] table (team names checked like config.ValidTeamName).
// JoinToken (non-nil) writes the token to Relay.JoinTokenFile (or the default
// ~/.config/agentd/relay-join-token when empty, then set in [relay]) with mode
// 0600; "" removes nothing and is invalid. ClearInlineJoinToken drops an
// inline join_token from [relay]. PushCredentials is the service account JSON
// (<= MaxPushCredentialsBytes), validated, then written 0600 to
// Push.CredentialsFile (or the current/default credentials_file).
type ConfigSetArgs struct {
	Relay                *ConfigRelay          `json:"relay,omitempty"`
	Push                 *ConfigPush           `json:"push,omitempty"`
	Teams                map[string]ConfigTeam `json:"teams,omitempty"`
	Delivery             *ConfigDelivery       `json:"delivery,omitempty"`
	JoinToken            *string               `json:"join_token,omitempty"`
	ClearInlineJoinToken bool                  `json:"clear_inline_join_token,omitempty"`
	PushCredentials      []byte                `json:"push_credentials,omitempty"`
}

// ConfigSetResult: View is config_get after the write; Backup is the path of
// the previous file's copy ("" when there was no file).
type ConfigSetResult struct {
	View   ConfigView `json:"view"`
	Backup string     `json:"backup,omitempty"`
}
