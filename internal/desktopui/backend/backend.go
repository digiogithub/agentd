// Package backend is the contract between the agentd-desktop UI and the code
// that reaches hosts. The UI (internal/desktopui/app, kit, shell) imports only
// this package and proto types; implementations live in
// internal/desktopui/remote (SSH + local), internal/desktopui/mux (zellij,
// tmux) and internal/desktopui/provision (detect + installs). A fake for UI
// work and tests lives in internal/desktopui/backend/fake.
//
// Change this file only together with every implementation.
package backend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/team"
)

// AuthKind is how the app logs in to a host.
type AuthKind string

const (
	AuthAgent     AuthKind = "agent"     // ssh-agent ($SSH_AUTH_SOCK)
	AuthGenerated AuthKind = "generated" // the app's own ed25519 key
	AuthKeyFile   AuthKind = "keyfile"   // an existing private key file
	AuthPassword  AuthKind = "password"  // asked each time, never stored in hosts.json
)

// Host is a saved machine. ID "local" is this computer (no SSH). A host is
// reached over SSH (Addr, Port, User, Auth...) or, when Relay is set,
// through an agentd-relay tunnel (no SSH: agentd ops only).
type Host struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Addr    string   `json:"addr"` // hostname or IP; "" for local and relay hosts
	Port    int      `json:"port,omitempty"`
	User    string   `json:"user,omitempty"`
	Auth    AuthKind `json:"auth,omitempty"`
	KeyFile string   `json:"key_file,omitempty"`
	// HostKey is the accepted SHA256 fingerprint (trust on first use).
	HostKey string `json:"host_key,omitempty"`
	// SSHAlias is the ~/.ssh/config Host entry it was imported from.
	SSHAlias string `json:"ssh_alias,omitempty"`
	// Relay is set for a host paired through an invite link (PairRelay).
	Relay *RelayTarget `json:"relay,omitempty"`
}

// Local reports whether h is this computer.
func (h Host) Local() bool { return h.ID == LocalHostID }

// IsRelay reports whether h is reached through agentd-relay.
func (h Host) IsRelay() bool { return h.Relay != nil }

// Transport names how h is reached: "local", "ssh" or "relay".
func (h Host) Transport() Transport {
	switch {
	case h.Local():
		return TransportLocal
	case h.IsRelay():
		return TransportRelay
	}
	return TransportSSH
}

const LocalHostID = "local"

// Transport is how the app reaches a host.
type Transport string

const (
	TransportLocal Transport = "local"
	TransportSSH   Transport = "ssh"
	TransportRelay Transport = "relay"
)

// Relay device scopes (the host's [relay] permission table): view < operate
// < admin.
const (
	ScopeView    = "view"
	ScopeOperate = "operate"
	ScopeAdmin   = "admin"
)

// RelayTarget is a paired relay host. The device private key is not here:
// it lives in its own file of the desktop dir (one key per install).
type RelayTarget struct {
	URL   string `json:"relay_url"` // relay base URL (https/wss; http/ws on loopback)
	Route string `json:"route"`
	// HostKey is the host's pinned X25519 public key (base64url, no padding).
	HostKey  string   `json:"host_key"`
	DeviceID string   `json:"device_id"`
	Scope    string   `json:"scope"`              // view, operate or admin
	Sessions []string `json:"sessions,omitempty"` // session globs the device may see (empty = all)
	Kind     string   `json:"kind,omitempty"`     // owner or guest
}

// Capability is something the UI may offer for a host.
type Capability int

const (
	// CapOperate: act (prompt, choose, keys, interrupt), view_ack and
	// typing into the terminal.
	CapOperate Capability = iota
	// CapLaunch: start agentd sessions (agents and, when the daemon has
	// proto.FeatureRunShell, Solo terminal), kill and Terminar. Relay: owner
	// devices with operate or admin (the daemon allows it since 0.19;
	// older daemons refuse below admin).
	CapLaunch
	// CapMailbox: inbox and send as the host's human user.
	CapMailbox
	// CapShell: what needs a shell on the host (zellij, tmux, plain
	// shells, Solo terminal, folder browser, provisioning): SSH and local
	// hosts only.
	CapShell
	// CapBacklog: the host's backlog notes (ops notes, note_add,
	// note_update, note_rm, note_assign): owner devices with operate that
	// are not limited to some sessions.
	CapBacklog
	// CapDevices: list and revoke the host's relay devices (op relay
	// devices / revoke): owner devices with admin, not session-limited.
	// Without it a relay device may still revoke itself.
	CapDevices
	// CapTeam: the team ops (team_status, team_members, ...): owner devices
	// with operate or admin that are not limited to some sessions (the
	// daemon also needs the team role admin for the admin-only ops).
	CapTeam
	// CapConfig: read and edit the daemon's config.toml (ops config_get /
	// config_set): owner devices with admin that are not limited to some
	// sessions (the daemon lets them change [push] and [team.*] only).
	CapConfig
	// CapWatch: sources and subscriptions of agentd-watch (op watch): owner
	// devices with operate that are not limited to some sessions. A new
	// source is only possible on local and SSH hosts (CapShell).
	CapWatch
)

// Allows reports whether the app may offer c on h. SSH and local hosts
// allow everything; a relay host follows its device scope (the daemon
// enforces it too: this only hides what it would refuse).
func (h Host) Allows(c Capability) bool {
	if h.Relay == nil {
		return true
	}
	switch c {
	case CapOperate:
		return h.Relay.Scope == ScopeOperate || h.Relay.Scope == ScopeAdmin
	case CapLaunch:
		return h.Relay.Kind != "guest" && (h.Relay.Scope == ScopeOperate || h.Relay.Scope == ScopeAdmin)
	case CapMailbox:
		return h.Relay.Kind != "guest" && (h.Relay.Scope == ScopeOperate || h.Relay.Scope == ScopeAdmin)
	case CapBacklog, CapTeam, CapWatch:
		return h.Relay.Kind != "guest" && len(h.Relay.Sessions) == 0 &&
			(h.Relay.Scope == ScopeOperate || h.Relay.Scope == ScopeAdmin)
	case CapDevices, CapConfig:
		return h.Relay.Kind != "guest" && len(h.Relay.Sessions) == 0 && h.Relay.Scope == ScopeAdmin
	}
	return false
}

// LaunchInfo is what New session needs from a host's daemon (op info).
type LaunchInfo struct {
	Aliases []proto.AliasInfo
	// Harnesses says which agent CLIs a run would find on the host (the
	// daemon resolves them like run does). nil: the daemon does not report
	// them (older than proto.FeatureHarnessBins, or no agentd).
	Harnesses []proto.HarnessBin
	Features  []string
}

// HasFeature reports whether the daemon serves feature f.
func (l LaunchInfo) HasFeature(f string) bool { return slices.Contains(l.Features, f) }

// Harness returns what the daemon reported for harness name; ok is false
// when it reported nothing about it.
func (l LaunchInfo) Harness(name string) (proto.HarnessBin, bool) {
	for _, h := range l.Harnesses {
		if h.Name == name {
			return h, true
		}
	}
	return proto.HarnessBin{}, false
}

// ExecResult is a finished non-interactive command.
type ExecResult struct {
	Exit   int
	Stdout string
	Stderr string
}

// PTY is an interactive program in a pseudo terminal (remote or local).
type PTY interface {
	io.ReadWriteCloser
	Resize(cols, rows int) error
	// Wait returns the exit code (-1 if unknown) once the program ends.
	Wait() (int, error)
}

// Shell runs things on one host. The SSH implementation runs commands through
// `sh -lc`; the local one through /bin/sh -lc.
type Shell interface {
	Exec(ctx context.Context, cmd string, stdin []byte) (ExecResult, error)
	PTY(ctx context.Context, cmd string, cols, rows int, env map[string]string) (PTY, error)
	// DialUnix opens a unix socket on the host (SSH direct-streamlocal).
	DialUnix(ctx context.Context, path string) (net.Conn, error)
	Close() error
}

// HostState is the connection state of a host.
type HostState string

const (
	HostOffline    HostState = "offline"
	HostConnecting HostState = "connecting"
	HostOnline     HostState = "online"
	HostError      HostState = "error"
)

// Tool is one program found on a host.
type Tool struct {
	Name      string // agentd zellij tmux node npm claude codex pando opencode gemini
	Installed bool
	Version   string
	Path      string
}

// Capabilities is what Detect found.
type Capabilities struct {
	OS, Arch, Distro string
	SystemdUser      bool
	RuntimeDir       string
	AgentdSocket     string // live daemon socket, "" when none
	Home             string
	LocalBinOnPath   bool
	Tools            map[string]Tool
}

// Has reports whether tool is installed.
func (c Capabilities) Has(tool string) bool { return c.Tools[tool].Installed }

// HostKeyError is returned by Connect (and ConnectWithPassword) when the
// host presents a key that was never accepted (trust on first use). Nothing
// blocks waiting for the user: the UI shows Fingerprint and, once the user
// accepts it, calls TrustHostKey and connects again.
type HostKeyError struct {
	HostID      string
	Fingerprint string // SHA256:...
	KeyType     string // ssh-ed25519, ecdsa-sha2-nistp256, ...
}

func (e *HostKeyError) Error() string {
	return fmt.Sprintf("unknown host key for %s: %s %s", e.HostID, e.KeyType, e.Fingerprint)
}

// HostKeyFingerprint is the fingerprint to confirm.
func (e *HostKeyError) HostKeyFingerprint() string { return e.Fingerprint }

// ErrHostKeyChanged matches (errors.Is) a host presenting a key other than
// the accepted one. It is a hard error: TrustHostKey never overrides it; the
// user removes the host (and its old key) on purpose.
var ErrHostKeyChanged = errors.New("host key changed")

// ErrPasswordRequired is returned by Connect for a host that needs a
// password (AuthPassword, or no key accepted): the UI asks for it and calls
// ConnectWithPassword.
var ErrPasswordRequired = errors.New("password required")

// Host error codes (HostStatus.ErrCode).
const (
	HostErrKeyUnknown = "host_key_unknown" // HostKeyError
	HostErrKeyChanged = "host_key_changed" // ErrHostKeyChanged
	HostErrPassword   = "password_required"
	// HostErrRelayOffline: the relay has no link from the host (daemon down
	// or [relay] off). ErrRelayHostOffline.
	HostErrRelayOffline = "relay_host_offline"
	// HostErrDeviceRevoked: the host refused this device (revoked, unknown
	// or expired). ErrDeviceRevoked.
	HostErrDeviceRevoked = "device_revoked"
)

// Relay errors (errors.Is).
var (
	// ErrRelayHostOffline: the host is not connected to its relay.
	ErrRelayHostOffline = errors.New("the host is not connected to the relay")
	// ErrDeviceRevoked: the host refused this device's key.
	ErrDeviceRevoked = errors.New("the host refused this device (revoked or unknown)")
	// ErrPairDenied: the host owner refused the pairing.
	ErrPairDenied = errors.New("the host refused the pairing")
	// ErrBadInvite: the text is not a valid agentd relay invite link.
	ErrBadInvite = errors.New("not a valid agentd relay invite link")
	// ErrNeedsSSH: the operation needs a shell on the host (relay hosts
	// have none).
	ErrNeedsSSH = errors.New("this needs SSH access to the host")
	// ErrConfigUnsupported: the host's daemon has no config_get /
	// config_set (agentd older than 0.18).
	ErrConfigUnsupported = errors.New("the host's agentd cannot edit its configuration (needs 0.18 or later)")
)

// HostStatus is a host plus its live state.
type HostStatus struct {
	Host  Host
	State HostState
	Err   string
	// ErrCode classifies Err (HostErr*; "" = other).
	ErrCode      string
	Capabilities *Capabilities
	Sessions     int
	AgentdVer    string
	// AsSession is set when the host's daemon resolves this app as one of
	// its sessions (whoami: process ancestry), not as the human: the app was
	// started from inside an agent's terminal. Team ops, view_ack and other
	// human-only ops are refused then. "" = human (or unknown).
	AsSession string
}

// Source says where a session runs.
type Source string

const (
	SourceAgentd Source = "agentd"
	SourceZellij Source = "zellij"
	SourceTmux   Source = "tmux"
	// SourceShell is a plain login shell over SSH (or locally), no multiplexer.
	SourceShell Source = "shell"
)

// Session is one entry of the agents list.
type Session struct {
	HostID  string
	Source  Source
	Name    string // agentd session name, zellij session, tmux session
	Harness string // claude codex pando ... ("" unknown)
	Project string
	Status  string // working waiting idle starting exited unknown (agentd view statuses)
	// Attention is set when the agent waits for the user.
	Attention bool
	Preview   string
	Detail    string // "3 panes", title, ...
	Updated   time.Time
	// Info is the agentd SessionInfo (nil for zellij/tmux).
	Info *proto.SessionInfo
	// Mode is proto.RunModeACP for an agentd session launched over the Agent
	// Client Protocol (SessionInfo.Mode): it has no terminal, only the chat.
	// "" for every other session (PTY, zellij, tmux, shell).
	Mode string
}

// ACP reports whether s is an ACP session (no terminal, chat only).
func (s Session) ACP() bool { return s.Mode == proto.RunModeACP }

// Key identifies a session across hosts.
func (s Session) Key() string { return s.HostID + "/" + string(s.Source) + "/" + s.Name }

// LaunchSpec is a new session request.
type LaunchSpec struct {
	HostID      string
	Where       Source // agentd, zellij, tmux or shell
	Project     string // agentd alias or directory
	Harness     string // claude codex pando opencode gemini bash
	FirstPrompt string
	// TerminalOnly opens the user's login shell in Project instead of an
	// agent (Harness and FirstPrompt are ignored): agentd runs harness
	// "shell" (`sh -c 'exec "${SHELL:-/bin/sh}" -l'`), zellij/tmux open their
	// default shell, SSH cds to Project first. Sessions are named
	// `shell@<project label>` (agentd, zellij, tmux).
	TerminalOnly bool
	// Mode is the agentd launch mode: "" or proto.RunModeTerminal (a PTY
	// session read from the screen) or proto.RunModeACP (the agent over the
	// Agent Client Protocol; needs the daemon's proto.FeatureACP and the
	// harness's acp_available). Sent as run's mode for agentd agents only
	// (set it only when the daemon lists proto.FeatureACP: older daemons
	// reject the field); ignored for TerminalOnly, zellij, tmux and SSH.
	Mode string
}

// DirEntry is one directory of a ListDir answer.
type DirEntry struct {
	Name string
	// Enterable is false for a directory the user cannot read or traverse.
	Enterable bool
}

// DirListing is the folder browser's view of one directory on a host.
type DirListing struct {
	Path      string // absolute path of the directory
	Home      string // the host's $HOME
	Entries   []DirEntry
	Truncated bool // more directories than MaxDirEntries
}

// MaxDirEntries caps a DirListing.
const MaxDirEntries = 2000

// ListDir failures (errors.Is).
var (
	ErrDirNotFound = errors.New("directory does not exist")
	ErrDirDenied   = errors.New("directory not accessible")
)

// HostBoard is the work board of one host whose agentd daemon is up (op
// board): every session's status, task list and the open questions it asked
// the human.
type HostBoard struct {
	HostID string
	// Board is the daemon's last answer (Digest kept for since_digest).
	Board proto.BoardResult
	// Updated is when Board was fetched.
	Updated time.Time
	// Err is the last refresh error ("" = fresh). Board keeps the last good
	// answer; a daemon without op board (before AGED-US-0041) has an empty
	// Board and Err set, and the UI falls back to the session list.
	Err string
	// Notes is the host's backlog (op notes: open first, then assigned,
	// then done), refreshed with the board and on note.* events. NotesErr is
	// the last error ("" = fresh): a daemon without the op, or a relay device
	// without CapBacklog, has no Notes and NotesErr set.
	Notes    []proto.Note
	NotesErr string
	// Watch are the sources and subscriptions of agentd-watch, refreshed on
	// watch.* events and by Watch and WatchRefresh. nil: the daemon does not
	// serve them, or this device may not see them (CapWatch).
	Watch *HostWatch
}

// HostWatch is what agentd-watch has on a host.
type HostWatch struct {
	// Linked is false while the agentd-watch service is not running.
	Linked  bool
	Sources []proto.WatchSourceInfo
	Subs    []proto.WatchSubInfo
	Err     string // last refresh error ("" = fresh)
}

// Pending are the sources waiting for the user's decision.
func (w *HostWatch) Pending() []proto.WatchSourceInfo {
	var out []proto.WatchSourceInfo
	if w != nil {
		for _, s := range w.Sources {
			if s.State == "pending" || s.Update {
				out = append(out, s)
			}
		}
	}
	return out
}

// PlannedStep is one provisioning step, shown before it runs.
type PlannedStep struct {
	Step    string // download verify install service hc_listener mcp cli:<name>
	Title   string
	Command string
}

// ProvisionOptions selects what Install does.
type ProvisionOptions struct {
	Agentd     bool
	HCListener bool
	MCP        bool
	CLIs       []string // claude codex pando opencode gemini
}

// ProvisionEvent reports install progress. Skipped steps carry Skipped.
type ProvisionEvent struct {
	Step    string
	Message string
	Done    bool
	Skipped bool
	Err     string
}

// Backend is everything the UI needs. Channels returned by Watch* stay open
// until ctx ends; each value is a full replacement snapshot.
type Backend interface {
	// Hosts
	WatchHosts(ctx context.Context) <-chan []HostStatus
	SaveHost(ctx context.Context, h Host) error
	RemoveHost(ctx context.Context, id string) error
	Connect(ctx context.Context, id string) error
	// TrustHostKey accepts fingerprint (from a HostKeyError) as the key of
	// host id, so the next Connect succeeds. It refuses to replace a
	// different key already accepted (ErrHostKeyChanged).
	TrustHostKey(ctx context.Context, id, fingerprint string) error
	// ConnectWithPassword connects once with password (never stored). With
	// installKey it then appends the app's public key to the host's
	// ~/.ssh/authorized_keys (idempotent) and switches the host to
	// AuthGenerated.
	ConnectWithPassword(ctx context.Context, id, password string, installKey bool) error
	PublicKey(ctx context.Context) (string, error) // the app key, OpenSSH line
	ImportSSHConfig(ctx context.Context) ([]Host, error)
	// Projects lists the agentd aliases of a host (op info), for New session.
	Projects(ctx context.Context, hostID string) ([]proto.AliasInfo, error)
	// LaunchInfo is the host daemon's op info as New session uses it:
	// aliases, which harness binaries a run would find, features. A host
	// without agentd gives the zero value and no error.
	LaunchInfo(ctx context.Context, hostID string) (LaunchInfo, error)
	// PairRelay redeems an agentd relay invite link (`agentd relay invite`)
	// with this install's device key and saves the host. It blocks until
	// the host owner approves (or denies: ErrPairDenied) or ctx ends. name
	// is the device name the owner sees ("" = this computer's hostname).
	// A malformed link is ErrBadInvite. Never log the link: it carries the
	// one-time code.
	PairRelay(ctx context.Context, link, name string) (Host, error)

	// Sessions
	WatchSessions(ctx context.Context) <-chan []Session
	// WatchView streams the agentd semantic view of s (agentd sessions only).
	WatchView(ctx context.Context, s Session) (<-chan *proto.View, error)
	Act(ctx context.Context, s Session, args proto.ActArgs) (*proto.ActResult, error)
	ViewAck(ctx context.Context, s Session) error
	// Upload stores an image (png, jpg, jpeg, webp or gif, at most
	// proto.MaxUploadBytes) for agentd session s on its host (op upload) and
	// returns the absolute path there, which the caller puts in its prompt.
	// Works on local, SSH and relay hosts (relay devices need CapOperate).
	Upload(ctx context.Context, s Session, ext string, data []byte) (*proto.UploadResult, error)
	Terminal(ctx context.Context, s Session, cols, rows int, observe bool) (PTY, error)
	Launch(ctx context.Context, spec LaunchSpec) (Session, error)
	Kill(ctx context.Context, s Session) error
	// Terminate force-closes and deletes s: agentd kill KILL, wait until it
	// has exited (<= 5 s), rm (an exited session is only rm'ed); zellij kills
	// and deletes the session; tmux kill-session; an SSH shell is closed.
	Terminate(ctx context.Context, s Session) error
	// ListDir lists the directories under path on a host (the folder
	// browser). path "" = the host's $HOME; hidden includes dot folders.
	// Errors match ErrDirNotFound / ErrDirDenied.
	ListDir(ctx context.Context, hostID, path string, hidden bool) (DirListing, error)

	// Mailbox (agentd hosts)
	Inbox(ctx context.Context, hostID string) ([]proto.Message, error)
	Queues(ctx context.Context, hostID string) ([]proto.QueueCount, error)
	Send(ctx context.Context, hostID string, args proto.SendArgs) (*proto.Message, error)
	// Reply answers message id (an agent's question) as the host's human
	// user (op reply): the reply goes to the asking session and closes the
	// question. notify false stores the reply as delivered (never injected
	// into the session: the answer is on record only). Relay devices need
	// CapMailbox.
	Reply(ctx context.Context, hostID string, id int64, body string, notify bool) (*proto.Message, error)

	// Board (agentd hosts)
	// WatchBoard streams the boards of every host whose daemon is up
	// (offline hosts and hosts without agentd are left out), ordered by host
	// ID. A host's board is refreshed with board {since_digest} on its
	// task.*, mail.*, status.*, attention.* and session.* events (debounced)
	// and when its event stream reconnects.
	WatchBoard(ctx context.Context) <-chan []HostBoard

	// Backlog notes (agentd hosts; relay devices need CapBacklog). The
	// result reaches the UI through WatchBoard (HostBoard.Notes) as well.
	NoteAdd(ctx context.Context, hostID, title, body string) (*proto.Note, error)
	NoteUpdate(ctx context.Context, hostID string, args proto.NoteUpdateArgs) (*proto.Note, error)
	NoteRemove(ctx context.Context, hostID string, id int64) error
	// NoteAssign turns a note into a task of a running session of the host
	// (op note_assign) and, unless args.Notify is false, tells the agent.
	NoteAssign(ctx context.Context, hostID string, args proto.NoteAssignArgs) (*proto.NoteAssignResult, error)

	// Watch calls op watch on a host (sources and subscriptions of
	// agentd-watch; relay devices need CapWatch) and, unless the action only
	// reads, refreshes HostBoard.Watch. WatchRefresh only refreshes it: the
	// counters change without an event.
	Watch(ctx context.Context, hostID string, args proto.WatchArgs) (proto.WatchResult, error)
	WatchRefresh(hostID string)

	// Relay devices of a host (op relay devices / revoke). SSH and local
	// hosts: every device. Relay hosts: CapDevices for the list and for
	// revoking another device; any relay device may revoke itself (then the
	// host is unreachable until paired again).
	RelayDevices(ctx context.Context, hostID string) ([]proto.RelayDeviceInfo, error)
	RevokeRelayDevice(ctx context.Context, hostID, device string) error

	// Team channels (agentd hosts; relay devices need CapTeam; design
	// docs/design/team-channels.md §16.1). team "" = the only linked team.
	TeamStatus(ctx context.Context, hostID string) ([]TeamStatus, error)
	TeamMembers(ctx context.Context, hostID, team string) (*proto.TeamMembersResult, error)
	TeamPending(ctx context.Context, hostID, team string) (*proto.TeamPendingResult, error)
	TeamInvite(ctx context.Context, hostID, team, role, ttl string) (*proto.TeamInviteResult, error)
	// TeamRosterPropose sends an app-signed roster version; body is the
	// base64url of the exact body bytes the statement's hash covers.
	TeamRosterPropose(ctx context.Context, hostID, team string, st proto.TeamRosterStatement, body string) (uint64, error)
	// TeamDeviceAdd registers this app's device key (SPKI DER, base64url).
	TeamDeviceAdd(ctx context.Context, hostID, team, pub, name string, hw bool, level string) (*proto.TeamDeviceAddResult, error)
	TeamPause(ctx context.Context, hostID, team string) (*proto.TeamStatus, error)
	TeamResume(ctx context.Context, hostID, team string) (*proto.TeamStatus, error)
	// TeamUnlink removes the host's link to a team (op team_unlink). A
	// conflict means it is the team's only admin host: force unlinks anyway.
	TeamUnlink(ctx context.Context, hostID, team string, force bool) (*proto.TeamUnlinkResult, error)
	TeamJoinLink(ctx context.Context, hostID, link, user, display string) (*proto.TeamJoinLinkResult, error)
	// TeamBoard asks the hub board of a team (op team_board); a matching
	// sinceDigest answers NotModified with empty lists. scope is
	// proto.TeamBoardScopeGroups ("" = default: the viewer's groups) or
	// proto.TeamBoardScopeTeam (team admins only); group narrows the rows to
	// one group the viewer belongs to (design §18.8).
	TeamBoard(ctx context.Context, hostID, team, scope, group, sinceDigest string) (*proto.TeamBoardResult, error)
	// TeamBoardView chooses the board WatchTeams keeps fresh for a team
	// (scope and group as in TeamBoard; both "" = the default view). The
	// next HostTeam.Board is the board of that view.
	TeamBoardView(ctx context.Context, hostID, team, scope, group string) error
	// TeamGroups is the daemon's fold of the team's groups and this user's
	// part of it (op team_groups).
	TeamGroups(ctx context.Context, hostID, team string) (*proto.TeamGroupsResult, error)
	// TeamGroupCreate / Join / Leave / Approve BUILD and SIGN a group
	// statement with this computer's device key (seq/prev from the hub's
	// ledger, checked against the head roster and that ledger first: a
	// statement the daemon would refuse is refused here before any op) and
	// send it (op team_group_statement). join is proto.TeamGroupJoin*; Leave
	// also withdraws a pending request; Approve decides the open request of
	// user (approve = false denies it). The result's State says what
	// happened (proto.TeamGroupState*).
	TeamGroupCreate(ctx context.Context, hostID, team, group, display, join string) (*proto.TeamGroupStatementResult, error)
	TeamGroupJoin(ctx context.Context, hostID, team, group string) (*proto.TeamGroupStatementResult, error)
	TeamGroupLeave(ctx context.Context, hostID, team, group string) (*proto.TeamGroupStatementResult, error)
	TeamGroupApprove(ctx context.Context, hostID, team, group, user string, approve bool) (*proto.TeamGroupStatementResult, error)
	// TeamJoin joins session name to channels of a team (op team_join:
	// channels are added, caps / delivery / outbound replace the old ones when
	// given); TeamLeave removes it from channels (none = all). The result's
	// Channels is empty once the session left.
	TeamJoin(ctx context.Context, hostID string, args proto.TeamJoinArgs) (*proto.TeamJoinResult, error)
	TeamLeave(ctx context.Context, hostID, name, team string, channels []string) (*proto.TeamJoinResult, error)
	// TeamJoin with args.Group joins the session to that group (its channels
	// plus the team-wide ones); TeamLeaveGroup takes the session out of its
	// group only (team-wide channels stay; the group must be the session's
	// current one, else conflict).
	TeamLeaveGroup(ctx context.Context, hostID, name, team, group string) (*proto.TeamJoinResult, error)
	// TeamRoster is what the session sees of its team (op team_roster):
	// current join, members and every channel of the roster.
	TeamRoster(ctx context.Context, hostID, name string) (*proto.TeamRosterResult, error)
	// TeamOutbox lists the outbound team messages held for review;
	// TeamOutboxReview approves (proto.TeamReviewApprove) or drops one.
	TeamOutbox(ctx context.Context, hostID, team string) (*proto.TeamOutboxResult, error)
	TeamOutboxReview(ctx context.Context, hostID string, id int64, action string) (*proto.TeamOutboxReviewResult, error)
	// TeamAsks lists the cross asks of a role (backend.AskRoleReviewer |
	// AskRoleOwner) in the given states (none = all), as the hub stored them.
	TeamAsks(ctx context.Context, hostID, teamName, role string, states []string) ([]team.AskInfo, error)
	// TeamAskAnswer is the reviewer's answer to an ask pending_reviewer;
	// TeamAskConfirm the owner's confirmation of a pending_owner ask or the
	// owner_first pre-approval of a pending_owner_pre one. decision is a
	// backend.Review* / backend.Confirm* value; text the reviewer's answer or
	// the owner's instruction. The backend BUILDS and SIGNS the statement with
	// this computer's device key (from the ask as stored on the daemon) and
	// refuses before any op when the key is not a device of that user in the
	// team roster. A stale ask is a proto.CodeConflict error.
	TeamAskAnswer(ctx context.Context, hostID, teamName, ask, decision, text string) (*proto.TeamAskStateResult, error)
	TeamAskConfirm(ctx context.Context, hostID, teamName, ask, decision, text string) (*proto.TeamAskStateResult, error)
	// TeamAskForward re-opens an ask (as its owner) to another reviewer: to is
	// "@user" or "area:<area>".
	TeamAskForward(ctx context.Context, hostID, teamName, ask, to string) (*proto.TeamAskResult, error)
	// TeamMessageAssign assigns an unread team message of the host's human
	// mailbox (HostBoard.Board.TeamMessages) to a running agentd session
	// (op team_message_assign): the daemon joins the session to the message's
	// team when it is not (channels = the ones to join; empty = the project
	// memory's) and types the message into it. TeamMessageDismiss marks it
	// read without assigning it. Relay devices need CapOperate and CapTeam; a
	// daemon without the ops answers an error with proto.CodeInvalid or
	// CodeForbidden (hide the feature, never toast).
	TeamMessageAssign(ctx context.Context, hostID string, id int64, session string, channels []string) (*proto.TeamMessageAssignResult, error)
	TeamMessageDismiss(ctx context.Context, hostID string, id int64) error
	// Project team memory (ops team_projects, team_project_set,
	// team_project_forget; team "" = every team): the project directories
	// whose new agents are offered the team they had.
	TeamProjects(ctx context.Context, hostID, team string) ([]proto.TeamProject, error)
	TeamProjectSet(ctx context.Context, hostID, dir string, remember bool) (*proto.TeamProject, error)
	TeamProjectForget(ctx context.Context, hostID, dir string) error
	// TeamAgents lists the agents joined to a team (op team_agents).
	TeamAgents(ctx context.Context, hostID, team string) (*proto.TeamAgentsResult, error)
	// WatchTeams streams the teams linked on every host whose daemon is up,
	// refreshed on team.status / team.roster events. With boards the team
	// boards are fetched too (debounced, with since_digest, on team.board /
	// team.outbox / team.status events) for as long as ctx lives; without it
	// only statuses are kept fresh (a stream already carrying boards for
	// another watcher delivers them to every consumer).
	WatchTeams(ctx context.Context, boards bool) <-chan []HostTeam

	// Host configuration (ops config_get / config_set; relay devices need
	// CapConfig and may change [push] and [team.*] only). A daemon without
	// the ops answers ErrConfigUnsupported. ConfigSet writes config.toml on
	// the host; the running daemon applies it on ApplyConfig (op upgrade:
	// in-place reload, sessions kept), which needs the socket (local and SSH
	// hosts; relay hosts get ErrNeedsSSH).
	ConfigGet(ctx context.Context, hostID string) (proto.ConfigView, error)
	ConfigSet(ctx context.Context, hostID string, args proto.ConfigSetArgs) (proto.ConfigSetResult, error)
	ApplyConfig(ctx context.Context, hostID string) error

	// Provisioning
	Detect(ctx context.Context, hostID string) (*Capabilities, error)
	Plan(caps *Capabilities, opts ProvisionOptions) []PlannedStep
	Install(ctx context.Context, hostID string, opts ProvisionOptions) (<-chan ProvisionEvent, error)
}
