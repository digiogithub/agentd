package fake

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"github.com/digiogithub/agentd/internal/desktopui/backend"
	"github.com/digiogithub/agentd/internal/proto"
)

// ConfigCall is one recorded ConfigSet or ApplyConfig ("apply", Args zero).
type ConfigCall struct {
	HostID string
	Op     string // "set" or "apply"
	Args   proto.ConfigSetArgs
}

// configState is the fake's config.toml per host (guarded by Fake.mu).
type configState struct {
	byHost      map[string]*proto.ConfigView
	unsupported map[string]bool
	calls       []ConfigCall
}

// configOptions are the accepted values a daemon reports.
var configOptions = proto.ConfigOptions{
	PushReasons:   []string{"question", "permission", "waiting", "blocked", "exited", "turn_done", "team_ask", "team_confirm", "team_group_request", "team_lease", "team_direct", "approval"},
	AndroidModes:  []string{"notification", "data"},
	RelayScopes:   []string{backend.ScopeView, backend.ScopeOperate, backend.ScopeAdmin},
	Delivery:      []string{"mentions", "digest", "all"},
	Outbound:      []string{"auto", "review"},
	DeliveryModes: []string{"idle", "immediate"},
	OnMessage:     []string{"deliver", "spawn", "spawn_if_busy"},
}

// configLocked returns the host's config view, seeding it on first use.
func (f *Fake) configLocked(hostID string) (*proto.ConfigView, error) {
	h := f.hostLocked(hostID)
	if h == nil {
		return nil, proto.Errorf(proto.CodeNotFound, "no such host %q", hostID)
	}
	if h.st.State != backend.HostOnline || h.st.AgentdVer == "" && (h.st.Capabilities == nil || !h.st.Capabilities.Has("agentd")) {
		return nil, proto.Errorf(proto.CodeNotReady, "agentd is not reachable on %s", hostID)
	}
	if f.cfg.unsupported[hostID] {
		return nil, backend.ErrConfigUnsupported
	}
	if h.st.Host.Relay != nil && !h.st.Host.Allows(backend.CapConfig) {
		return nil, proto.Errorf(proto.CodeForbidden, "config_get: needs the admin scope (this device has %s)", h.st.Host.Relay.Scope)
	}
	if f.cfg.byHost == nil {
		f.cfg.byHost = map[string]*proto.ConfigView{}
	}
	if v, ok := f.cfg.byHost[hostID]; ok {
		return v, nil
	}
	v := &proto.ConfigView{
		Path: "/home/jose/.config/agentd/config.toml",
		Relay: proto.ConfigRelay{Enabled: true, URL: "wss://relay.example.net", Label: hostID, MaxScope: backend.ScopeOperate,
			MaxDevices: 16, JoinTokenFile: "~/.config/agentd/relay-join-token", JoinTokenFileOK: true},
		Push: proto.ConfigPush{Enabled: false, CredentialsFile: "~/.config/agentd/fcm-service-account.json",
			On: []string{"question", "permission", "team_direct", "approval"}, Debounce: "30s", AndroidMode: "notification",
			CredentialsErr: "credentials file not found"},
		Teams:    map[string]proto.ConfigTeam{},
		Delivery: &proto.ConfigDelivery{Mode: "idle", OnMessage: "deliver", SpawnMax: 3},
		CanApply: h.st.Host.Relay == nil,
		CanRelay: h.st.Host.Relay == nil,
		Options:  configOptions,
	}
	for _, t := range f.teams.teams {
		if t.host == hostID {
			v.Teams[t.st.Team] = proto.ConfigTeam{Enabled: true, Delivery: "mentions", Outbound: "auto", DigestInterval: "15m"}
		}
	}
	f.cfg.byHost[hostID] = v
	return v, nil
}

func cloneConfig(v *proto.ConfigView) proto.ConfigView {
	c := *v
	c.Push.On = slices.Clone(v.Push.On)
	c.Teams = maps.Clone(v.Teams)
	if v.Delivery != nil {
		d := *v.Delivery
		d.Sessions = slices.Clone(v.Delivery.Sessions)
		c.Delivery = &d
	}
	for k, t := range c.Teams {
		t.SecretPatterns = slices.Clone(t.SecretPatterns)
		c.Teams[k] = t
	}
	return c
}

// ConfigGet implements backend.Backend.
func (f *Fake) ConfigGet(ctx context.Context, hostID string) (proto.ConfigView, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, err := f.configLocked(hostID)
	if err != nil {
		return proto.ConfigView{}, err
	}
	return cloneConfig(v), nil
}

// ConfigSet implements backend.Backend and records the call: the sections
// given replace the stored ones (read-only fields kept), push credentials are
// checked like the daemon does (a service account JSON), and the change waits
// for ApplyConfig.
func (f *Fake) ConfigSet(ctx context.Context, hostID string, args proto.ConfigSetArgs) (proto.ConfigSetResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg.calls = append(f.cfg.calls, ConfigCall{HostID: hostID, Op: "set", Args: args})
	v, err := f.configLocked(hostID)
	if err != nil {
		return proto.ConfigSetResult{}, err
	}
	if (args.Relay != nil || args.JoinToken != nil || args.ClearInlineJoinToken) && !v.CanRelay {
		return proto.ConfigSetResult{}, proto.Errorf(proto.CodeForbidden, "config_set: a relay device may not change [relay]")
	}
	if args.JoinToken != nil && *args.JoinToken == "" {
		return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: empty join token")
	}
	var project string
	if args.PushCredentials != nil {
		var sa struct {
			Type      string `json:"type"`
			ProjectID string `json:"project_id"`
		}
		if len(args.PushCredentials) > proto.MaxPushCredentialsBytes || json.Unmarshal(args.PushCredentials, &sa) != nil ||
			sa.Type != "service_account" || sa.ProjectID == "" {
			return proto.ConfigSetResult{}, proto.Errorf(proto.CodeInvalid, "config_set: push credentials are not a service account JSON")
		}
		project = sa.ProjectID
	}
	if r := args.Relay; r != nil {
		set, ok := v.Relay.JoinTokenSet, v.Relay.JoinTokenFileOK
		v.Relay = *r
		v.Relay.JoinTokenSet, v.Relay.JoinTokenFileOK = set, ok
	}
	if d := args.Delivery; d != nil {
		nd := proto.ConfigDelivery{Mode: d.Mode, OnMessage: d.OnMessage, SpawnMax: d.SpawnMax, Sessions: slices.Clone(d.Sessions)}
		if nd.Mode == "" {
			nd.Mode = "idle"
		}
		if nd.OnMessage == "" {
			nd.OnMessage = "deliver"
		}
		if nd.SpawnMax == 0 {
			nd.SpawnMax = 3
		}
		v.Delivery = &nd
		v.ApplyNeeded = true
	}
	if args.JoinToken != nil {
		if v.Relay.JoinTokenFile == "" {
			v.Relay.JoinTokenFile = "~/.config/agentd/relay-join-token"
		}
		v.Relay.JoinTokenFileOK = true
	}
	if args.ClearInlineJoinToken {
		v.Relay.JoinTokenSet = false
	}
	if p := args.Push; p != nil {
		ok, proj, perr := v.Push.CredentialsOK, v.Push.CredentialsProject, v.Push.CredentialsErr
		v.Push = *p
		v.Push.On = slices.Clone(p.On)
		v.Push.CredentialsOK, v.Push.CredentialsProject, v.Push.CredentialsErr = ok, proj, perr
	}
	if project != "" {
		v.Push.CredentialsOK, v.Push.CredentialsProject, v.Push.CredentialsErr = true, project, ""
	}
	for name, t := range args.Teams {
		t.SecretPatterns = slices.Clone(t.SecretPatterns)
		v.Teams[name] = t
	}
	v.ApplyNeeded = true
	return proto.ConfigSetResult{View: cloneConfig(v), Backup: v.Path + ".bak"}, nil
}

// ApplyConfig implements backend.Backend and records the call: relay hosts
// get ErrNeedsSSH, others clear ApplyNeeded.
func (f *Fake) ApplyConfig(ctx context.Context, hostID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cfg.calls = append(f.cfg.calls, ConfigCall{HostID: hostID, Op: "apply"})
	h := f.hostLocked(hostID)
	if h == nil {
		return proto.Errorf(proto.CodeNotFound, "no such host %q", hostID)
	}
	if h.st.Host.Relay != nil {
		return backend.ErrNeedsSSH
	}
	v, err := f.configLocked(hostID)
	if err != nil {
		return err
	}
	v.ApplyNeeded = false
	return nil
}

// ConfigCalls returns the recorded ConfigSet / ApplyConfig calls.
func (f *Fake) ConfigCalls() []ConfigCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.cfg.calls)
}

// SetConfigUnsupported makes a host answer like a daemon without the config
// ops (older than 0.18).
func (f *Fake) SetConfigUnsupported(hostID string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cfg.unsupported == nil {
		f.cfg.unsupported = map[string]bool{}
	}
	f.cfg.unsupported[hostID] = on
}

// ClearTeams unlinks every team (a user in no team yet) and publishes it.
func (f *Fake) ClearTeams() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.teams.teams = nil
	f.publishLocked()
}
