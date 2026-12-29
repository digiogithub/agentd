package config

import (
	"fmt"
	"path"
	"slices"
)

// DeliveryConfig is [delivery]: how the daemon hands queued mailbox messages
// to running sessions. Every key is optional; the defaults keep the classic
// behaviour (wait until the agent is idle, the running agent takes the
// message).
//
//	[delivery]
//	mode = "idle"            # idle (default) | immediate
//	on_message = "deliver"   # deliver (default) | spawn | spawn_if_busy
//	spawn_max = 3            # running spawned agents per session (default 3)
//	sessions = ["claude@*"]  # session globs these options apply to (empty = all)
//
// mode = "immediate" types the notice into the agent's input even while it is
// working, like a human typing a prompt without waiting (most harnesses queue
// it for the end of the turn). A menu or dialog on screen, a human draft or a
// recent keystroke still hold it back.
//
// on_message = "spawn" starts a new agent in the recipient's project (same
// command without any resume flag, profile, directory and environment) for
// every new message (not replies, team, watch or work-queue messages) and
// hands the message to it; "spawn_if_busy" does so only when the recipient is
// not idle. Agents started this way never spawn again, and once spawn_max of
// them are running for a session the session takes the message itself.
type DeliveryConfig struct {
	Mode      string   `toml:"mode"`
	OnMessage string   `toml:"on_message"`
	SpawnMax  int      `toml:"spawn_max"`
	Sessions  []string `toml:"sessions"`
}

// Delivery modes and on_message values.
const (
	DeliveryModeIdle      = "idle"
	DeliveryModeImmediate = "immediate"

	OnMessageDeliver     = "deliver"
	OnMessageSpawn       = "spawn"
	OnMessageSpawnIfBusy = "spawn_if_busy"
)

// DefaultSpawnMax is the default spawn_max.
const DefaultSpawnMax = 3

// MaxSpawnMax bounds spawn_max.
const MaxSpawnMax = 32

// DeliveryModes and OnMessageValues list the accepted values.
func DeliveryModes() []string { return []string{DeliveryModeIdle, DeliveryModeImmediate} }
func OnMessageValues() []string {
	return []string{OnMessageDeliver, OnMessageSpawn, OnMessageSpawnIfBusy}
}

func (d *DeliveryConfig) applyDefaults() {
	if d.Mode == "" {
		d.Mode = DeliveryModeIdle
	}
	if d.OnMessage == "" {
		d.OnMessage = OnMessageDeliver
	}
	if d.SpawnMax == 0 {
		d.SpawnMax = DefaultSpawnMax
	}
}

func (d DeliveryConfig) validate() error {
	if d.Mode != "" && !slices.Contains(DeliveryModes(), d.Mode) {
		return fmt.Errorf("delivery.mode: unknown mode %q (idle, immediate)", d.Mode)
	}
	if d.OnMessage != "" && !slices.Contains(OnMessageValues(), d.OnMessage) {
		return fmt.Errorf("delivery.on_message: unknown value %q (deliver, spawn, spawn_if_busy)", d.OnMessage)
	}
	if d.SpawnMax < 0 || d.SpawnMax > MaxSpawnMax {
		return fmt.Errorf("delivery.spawn_max must be between 0 (default %d) and %d", DefaultSpawnMax, MaxSpawnMax)
	}
	for _, g := range d.Sessions {
		if _, err := path.Match(g, ""); err != nil || g == "" {
			return fmt.Errorf("delivery.sessions: bad glob %q", g)
		}
	}
	return nil
}

// DeliveryPolicy is what [delivery] says for one session.
type DeliveryPolicy struct {
	Mode      string // DeliveryModeIdle | DeliveryModeImmediate
	OnMessage string // OnMessageDeliver | OnMessageSpawn | OnMessageSpawnIfBusy
	SpawnMax  int
}

// Immediate reports whether messages are typed in without waiting for idle.
func (p DeliveryPolicy) Immediate() bool { return p.Mode == DeliveryModeImmediate }

// Spawns reports whether new messages may start a new agent.
func (p DeliveryPolicy) Spawns() bool {
	return p.OnMessage == OnMessageSpawn || p.OnMessage == OnMessageSpawnIfBusy
}

// For returns the policy of session name: the table's values when name matches
// one of Sessions (or Sessions is empty), the defaults otherwise.
func (d DeliveryConfig) For(name string) DeliveryPolicy {
	d.applyDefaults()
	def := DeliveryPolicy{Mode: DeliveryModeIdle, OnMessage: OnMessageDeliver, SpawnMax: d.SpawnMax}
	if len(d.Sessions) > 0 && !slices.ContainsFunc(d.Sessions, func(g string) bool {
		ok, _ := path.Match(g, name)
		return ok
	}) {
		return def
	}
	return DeliveryPolicy{Mode: d.Mode, OnMessage: d.OnMessage, SpawnMax: d.SpawnMax}
}

// SameDelivery compares two [delivery] tables after defaults.
func SameDelivery(a, b DeliveryConfig) bool {
	a.applyDefaults()
	b.applyDefaults()
	return a.Mode == b.Mode && a.OnMessage == b.OnMessage && a.SpawnMax == b.SpawnMax && slices.Equal(a.Sessions, b.Sessions)
}
