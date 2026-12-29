package daemon

// Ops config_get / config_set (wire internal/proto/config.go): read and edit
// the [relay], [push], [delivery] and [team.<name>] tables of config.toml. The file is
// rewritten as text by config.EditFile (other tables and comments kept, backup
// config.toml.bak, the new file must load before it replaces the old one).
// Nothing changes in the running daemon: op upgrade applies the file.
// Secrets (join token, push credentials) are written to their own 0600 files
// and never returned or logged.

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/push"
)

// DefaultRelayJoinTokenFile is where config_set writes a join token when
// [relay] names no join_token_file.
const DefaultRelayJoinTokenFile = "~/.config/agentd/relay-join-token"

// maxJoinTokenBytes bounds a join token given to config_set.
const maxJoinTokenBytes = 4096

// configPath is the config.toml config_get / config_set work on.
func (s *Server) configPath() (string, error) {
	if s.ConfigFile != "" {
		return s.ConfigFile, nil
	}
	if s.Cfg != nil && s.Cfg.Path != "" {
		return s.Cfg.Path, nil
	}
	return config.ConfigPath()
}

// configAllowed: humans on the socket, and owner relay devices with the
// admin scope that are not limited to sessions (relayGate checks it first;
// repeated here so the rule does not depend on the gate alone).
func configAllowed(op string, who caller) error {
	if who.session {
		return proto.Errorf(proto.CodeForbidden, "%s: sessions may not read or change the daemon's config", op)
	}
	if d := who.dev; d != nil {
		if d.Kind != relayDeviceKindOwner || len(d.Sessions) > 0 || !d.atLeast(config.RelayScopeAdmin) {
			return proto.Errorf(proto.CodeForbidden, "%s: needs an owner device with the admin scope not limited to sessions", op)
		}
	}
	return nil
}

func (s *Server) configGetOp(who caller) (proto.ConfigView, error) {
	if err := configAllowed(proto.OpConfigGet, who); err != nil {
		return proto.ConfigView{}, err
	}
	path, err := s.configPath()
	if err != nil {
		return proto.ConfigView{}, proto.Errorf(proto.CodeInternal, "config_get: %v", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		return proto.ConfigView{}, proto.Errorf(proto.CodeInternal, "config_get: %v", err)
	}
	return s.configView(path, cfg, who), nil
}

// configView builds the answer of config_get from the file's config.
func (s *Server) configView(path string, cfg *config.Config, who caller) proto.ConfigView {
	v := proto.ConfigView{
		Path:     path,
		Teams:    map[string]proto.ConfigTeam{},
		CanApply: who.dev == nil,
		CanRelay: who.dev == nil,
		Options: proto.ConfigOptions{
			PushReasons:   config.PushReasons(),
			AndroidModes:  []string{config.PushModeNotification, config.PushModeData},
			RelayScopes:   []string{config.RelayScopeView, config.RelayScopeOperate, config.RelayScopeAdmin},
			Delivery:      []string{config.TeamDeliveryMentions, config.TeamDeliveryDigest, config.TeamDeliveryAll},
			Outbound:      []string{config.TeamOutboundAuto, config.TeamOutboundReview},
			DeliveryModes: config.DeliveryModes(),
			OnMessage:     config.OnMessageValues(),
		},
	}
	dv := cfg.Delivery.For("")
	v.Delivery = &proto.ConfigDelivery{Mode: dv.Mode, OnMessage: dv.OnMessage, SpawnMax: dv.SpawnMax,
		Sessions: slices.Clone(cfg.Delivery.Sessions)}
	r := cfg.Relay
	v.Relay = proto.ConfigRelay{
		Enabled: r.Enabled, URL: r.URL, Label: r.Label, JoinTokenEnv: r.JoinTokenEnv,
		JoinTokenFile: r.JoinTokenFile, MaxScope: r.MaxScope, MaxDevices: r.MaxDevices,
		JoinTokenSet: r.JoinToken != "",
	}
	if r.JoinTokenFile != "" {
		v.Relay.JoinTokenFileOK = config.CheckJoinTokenFile(r.JoinTokenFile) == nil
	}
	p := cfg.Push
	v.Push = proto.ConfigPush{
		Enabled: p.Enabled, CredentialsFile: p.CredentialsFile, On: slices.Clone(p.On),
		IncludePreview: p.IncludePreview, Debounce: durString(p.Debounce), HostLabel: p.HostLabel,
		AndroidMode: p.AndroidMode,
	}
	v.Push.CredentialsOK, v.Push.CredentialsProject, v.Push.CredentialsErr = checkPushCredentials(p)
	for name, t := range cfg.Team {
		v.Teams[name] = teamView(t)
	}
	for _, name := range s.teamLinkedNames() {
		if _, ok := v.Teams[name]; !ok {
			v.Teams[name] = teamView(config.TeamConfig{}.WithDefaults())
		}
	}
	v.ApplyNeeded = !config.SameRelay(cfg.Relay, s.Cfg.Relay) || !config.SamePush(cfg.Push, s.Cfg.Push) ||
		!config.SameTeams(cfg.Team, s.Cfg.Team) || !config.SameDelivery(cfg.Delivery, s.Cfg.Delivery)
	return v
}

func durString(d config.Duration) string {
	if d == 0 {
		return ""
	}
	return time.Duration(d).String()
}

func teamView(t config.TeamConfig) proto.ConfigTeam {
	t = t.WithDefaults()
	return proto.ConfigTeam{
		Enabled: t.IsEnabled(), Delivery: t.Delivery, Outbound: t.Outbound,
		DigestInterval: durString(t.DigestInterval), SecretPatterns: slices.Clone(t.SecretPatterns),
	}
}

// checkPushCredentials reports whether the credentials file is usable, its
// project id, or why not (never its content).
func checkPushCredentials(p config.PushConfig) (bool, string, string) {
	path, err := p.CredentialsPath()
	if err != nil {
		return false, "", err.Error()
	}
	if err := config.CheckCredentialsFile(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, "", "credentials file not found"
		}
		return false, "", err.Error()
	}
	creds, err := push.LoadCredentials(path)
	if err != nil {
		return false, "", err.Error()
	}
	return true, creds.ProjectID, ""
}

func (s *Server) configSetOp(who caller, a proto.ConfigSetArgs) (proto.ConfigSetResult, error) {
	if err := configAllowed(proto.OpConfigSet, who); err != nil {
		return proto.ConfigSetResult{}, err
	}
	touchesRelay := a.Relay != nil || a.JoinToken != nil || a.ClearInlineJoinToken
	if who.dev != nil && touchesRelay {
		return proto.ConfigSetResult{}, proto.Errorf(proto.CodeForbidden,
			"config_set: [relay] and the join token can only be changed on the host (a wrong relay setting would cut this device off)")
	}
	if !touchesRelay && a.Push == nil && a.Delivery == nil && len(a.Teams) == 0 && len(a.PushCredentials) == 0 {
		return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: nothing to change")
	}
	path, err := s.configPath()
	if err != nil {
		return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInternal, "config_set: %v", err)
	}
	s.configMu.Lock()
	defer s.configMu.Unlock()
	cur, err := config.Load(path)
	if err != nil {
		return proto.ConfigSetResult{}, proto.Errorf(proto.CodeConflict, "config_set: the current file does not load, fix it by hand first: %v", err)
	}

	var edit config.TableEdit
	var sections []string

	// [relay] and the join token.
	if touchesRelay {
		r := cur.Relay
		if a.Relay != nil {
			r = config.RelayConfig{
				Enabled: a.Relay.Enabled, URL: strings.TrimSpace(a.Relay.URL), Label: a.Relay.Label,
				JoinToken: cur.Relay.JoinToken, JoinTokenEnv: a.Relay.JoinTokenEnv,
				JoinTokenFile: a.Relay.JoinTokenFile, MaxScope: a.Relay.MaxScope, MaxDevices: a.Relay.MaxDevices,
			}
			if r.MaxDevices < 0 {
				return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: relay.max_devices must be >= 0")
			}
			sections = append(sections, "relay")
		}
		if a.ClearInlineJoinToken {
			r.JoinToken = ""
			sections = append(sections, "clear_inline_join_token")
		}
		if a.JoinToken != nil {
			if err := checkJoinToken(*a.JoinToken); err != nil {
				return proto.ConfigSetResult{}, err
			}
			if r.JoinTokenFile == "" {
				r.JoinTokenFile = DefaultRelayJoinTokenFile
			}
			sections = append(sections, "join_token")
		}
		edit.Relay = &r
	}

	// [push] and its credentials file.
	if a.Push != nil {
		deb, err := parseConfigDuration("push.debounce", a.Push.Debounce)
		if err != nil {
			return proto.ConfigSetResult{}, err
		}
		edit.Push = &config.PushConfig{
			Enabled: a.Push.Enabled, CredentialsFile: strings.TrimSpace(a.Push.CredentialsFile), On: slices.Clone(a.Push.On),
			IncludePreview: a.Push.IncludePreview, Debounce: deb, HostLabel: a.Push.HostLabel, AndroidMode: a.Push.AndroidMode,
		}
		sections = append(sections, "push")
	}
	var credsPath string
	if len(a.PushCredentials) > 0 {
		if len(a.PushCredentials) > proto.MaxPushCredentialsBytes {
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: push credentials larger than %d bytes", proto.MaxPushCredentialsBytes)
		}
		if _, err := push.ParseCredentials(a.PushCredentials); err != nil {
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: %v", err)
		}
		pc := cur.Push
		if edit.Push != nil && edit.Push.CredentialsFile != "" {
			pc.CredentialsFile = edit.Push.CredentialsFile
		}
		if credsPath, err = pc.CredentialsPath(); err != nil {
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: %v", err)
		}
		if err := refuseNonRegular(credsPath); err != nil {
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: push.credentials_file: %v", err)
		}
		sections = append(sections, "push_credentials")
	}

	// [delivery].
	if a.Delivery != nil {
		var globs []string
		for _, g := range a.Delivery.Sessions {
			if g = strings.TrimSpace(g); g != "" {
				globs = append(globs, g)
			}
		}
		edit.Delivery = &config.DeliveryConfig{Mode: a.Delivery.Mode, OnMessage: a.Delivery.OnMessage,
			SpawnMax: a.Delivery.SpawnMax, Sessions: globs}
		sections = append(sections, "delivery")
	}

	// [team.<name>].
	if len(a.Teams) > 0 {
		edit.Teams = map[string]config.TeamConfig{}
		names := make([]string, 0, len(a.Teams))
		for name, t := range a.Teams {
			if err := config.ValidTeamName(name); err != nil {
				return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: %v", err)
			}
			di, err := parseConfigDuration("team."+name+".digest_interval", t.DigestInterval)
			if err != nil {
				return proto.ConfigSetResult{}, err
			}
			en := t.Enabled
			edit.Teams[name] = config.TeamConfig{Enabled: &en, Delivery: t.Delivery, Outbound: t.Outbound,
				DigestInterval: di, SecretPatterns: slices.Clone(t.SecretPatterns)}
			names = append(names, "team."+name)
		}
		slices.Sort(names)
		sections = append(sections, names...)
	}

	// Validate everything, and try the rewrite in memory, before any file
	// is written.
	if err := edit.Validate(); err != nil {
		return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: %v", err)
	}
	var tokenPath string
	if a.JoinToken != nil {
		if tokenPath, err = config.ExpandHome(edit.Relay.JoinTokenFile); err != nil || !filepath.IsAbs(tokenPath) {
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: relay.join_token_file must be absolute (or start with ~/)")
		}
		if err := refuseNonRegular(tokenPath); err != nil {
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: relay.join_token_file: %v", err)
		}
	}
	if !edit.Empty() {
		old, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInternal, "config_set: read config: %v", err)
		}
		if _, err := config.RewriteTables(old, edit); err != nil {
			return proto.ConfigSetResult{}, s.configEditError(err)
		}
	}

	// Secrets first (the config then points at files that exist).
	if tokenPath != "" {
		if err := config.WritePrivateFile(tokenPath, []byte(strings.TrimSpace(*a.JoinToken)+"\n")); err != nil {
			s.Log.Error("config_set: write join token file", "err", err)
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInternal, "config_set: cannot write the join token file")
		}
	}
	if credsPath != "" {
		if err := config.WritePrivateFile(credsPath, a.PushCredentials); err != nil {
			s.Log.Error("config_set: write push credentials", "err", err)
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInternal, "config_set: cannot write the push credentials file")
		}
	}

	res := proto.ConfigSetResult{}
	newCfg := cur
	if !edit.Empty() {
		backup, cfg, err := config.EditFile(path, edit)
		if err != nil {
			return proto.ConfigSetResult{}, s.configEditError(err)
		}
		res.Backup, newCfg = backup, cfg
	}
	via := "socket"
	if who.dev != nil {
		via = "relay:" + who.dev.ID
	}
	s.Log.Info("config_set", "sections", strings.Join(sections, ","), "caller", who.id, "via", via)
	res.View = s.configView(path, newCfg, who)
	return res, nil
}

func (s *Server) configEditError(err error) error {
	if errors.Is(err, config.ErrUnmanageable) {
		return proto.Errorf(proto.CodeConflict, "config_set: %v", err)
	}
	s.Log.Error("config_set: write config", "err", err)
	return proto.Errorf(proto.CodeInternal, "config_set: cannot write config.toml: %v", err)
}

func parseConfigDuration(key, v string) (config.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, nil
	}
	d, err := config.ParseDuration(v)
	if err != nil {
		return 0, proto.Errorf(proto.CodeInvalid, "config_set: %s: invalid duration %q", key, v)
	}
	return config.Duration(d), nil
}

// checkJoinToken validates a join token without ever quoting it.
func checkJoinToken(tok string) error {
	t := strings.TrimSpace(tok)
	switch {
	case t == "":
		return proto.Errorf(proto.CodeInvalid, "config_set: join_token is empty")
	case len(t) > maxJoinTokenBytes:
		return proto.Errorf(proto.CodeInvalid, "config_set: join_token is longer than %d bytes", maxJoinTokenBytes)
	case strings.IndexFunc(t, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0:
		return proto.Errorf(proto.CodeInvalid, "config_set: join_token must not contain spaces or control characters")
	}
	return nil
}

// refuseNonRegular refuses a secret destination that exists and is not a
// regular file (a symlink, a directory).
func refuseNonRegular(p string) error {
	fi, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !fi.Mode().IsRegular() {
		return errors.New("exists and is not a regular file")
	}
	return nil
}
