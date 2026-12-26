// Package client is the Go client for the agentd socket API, used by the CLI
// and the MCP server. Dial connects to a running daemon; DialAuto also starts
// one if needed.
package client

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

// AutostartTimeout is how long DialAuto waits for an auto-started daemon.
const AutostartTimeout = 3 * time.Second

// Client is one connection to the daemon. Calls are serialized. After Attach
// the client must not be used for other calls.
type Client struct {
	conn  net.Conn
	codec *proto.Codec
	mu    sync.Mutex

	// Auth is sent with every request (nil = none). Dial fills it from
	// $AGENTD_ID / $AGENTD_TOKEN when set (see AuthFromEnv).
	Auth *proto.Auth
}

// Environment variables carrying the session identity hint and token.
const (
	EnvID    = "AGENTD_ID"
	EnvToken = "AGENTD_TOKEN"
)

// AuthFromEnv returns the identity hint and token from the environment, or
// nil when neither is set.
func AuthFromEnv() *proto.Auth {
	a := proto.Auth{ID: os.Getenv(EnvID), Token: os.Getenv(EnvToken)}
	if a.ID == "" && a.Token == "" {
		return nil
	}
	return &a
}

// Dial connects to the daemon listening on path.
func Dial(path string) (*Client, error) {
	conn, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, codec: proto.NewCodec(conn), Auth: AuthFromEnv()}, nil
}

// NewConn wraps an already open connection to the daemon socket, for
// transports Dial does not cover (a unix socket reached through an SSH
// direct-streamlocal channel, used by agentd-desktop). auth is sent with
// every request; nil = none, which a remote daemon resolves to the SSH
// user's human identity.
func NewConn(conn net.Conn, auth *proto.Auth) *Client {
	return &Client{conn: conn, codec: proto.NewCodec(conn), Auth: auth}
}

// NoAutostartEnv turns DialAuto's autostart off (CLI flag --no-autostart).
const NoAutostartEnv = "AGENTD_NO_AUTOSTART"

// NoAutostart reports whether NoAutostartEnv holds a true value.
func NoAutostart() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(NoAutostartEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// AutoOptions configures DialAuto.
type AutoOptions struct {
	// Exe is the agentd binary to start; "" means os.Executable().
	Exe string
	// Args are the daemon arguments; nil means ["daemon"].
	Args []string
	// Timeout overrides AutostartTimeout.
	Timeout time.Duration
	// SocketPath, if set, is passed to the daemon as AGENTD_SOCKET (DialAuto
	// sets it to the path it dials).
	SocketPath string
}

// DialAuto connects to the daemon on path, starting it if the socket is
// missing or nobody answers a ping: the daemon is exec'ed detached (new
// session, stdio on /dev/null) and DialAuto waits for it to answer.
//
// Concurrent starters are fine: the daemon takes an exclusive lock before
// binding, so extra daemons exit with "already running" and every caller just
// waits for the winner to answer.
//
// With NoAutostartEnv set to a true value (1, true, yes) nothing is started:
// DialAuto only dials (container supervisors that start the daemon themselves).
func DialAuto(path string, opts AutoOptions) (*Client, error) {
	c, err := dialAndPing(path)
	if err == nil {
		return c, nil
	}
	if NoAutostart() {
		return nil, fmt.Errorf("agentd daemon is not running and autostart is off (%s): %v", NoAutostartEnv, err)
	}
	opts.SocketPath = path
	if err := StartDaemon(opts); err != nil {
		return nil, err
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = AutostartTimeout
	}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		c, err := dialAndPing(path)
		if err == nil {
			return c, nil
		}
		lastErr = err
		time.Sleep(50 * time.Millisecond)
	}
	return nil, fmt.Errorf("agentd daemon did not start within %s: %v", timeout, lastErr)
}

func dialAndPing(path string) (*Client, error) {
	c, err := Dial(path)
	if err != nil {
		return nil, err
	}
	_ = c.conn.SetDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Ping(); err != nil {
		_ = c.Close()
		return nil, err
	}
	_ = c.conn.SetDeadline(time.Time{})
	return c, nil
}

// StartDaemon execs the daemon detached from the caller's terminal.
func StartDaemon(opts AutoOptions) error {
	exe := opts.Exe
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return fmt.Errorf("find agentd binary: %w", err)
		}
	}
	args := opts.Args
	if args == nil {
		args = []string{"daemon"}
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer func() { _ = devnull.Close() }()
	cmd := exec.Command(exe, args...)
	cmd.Dir = "/"
	cmd.Env = DaemonEnv(os.Environ(), opts.SocketPath)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = devnull, devnull, devnull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start agentd daemon: %w", err)
	}
	return cmd.Process.Release()
}

// daemonPathEnv are the AGENTD_* variables that configure the daemon itself
// (paths) and therefore survive DaemonEnv.
var daemonPathEnv = map[string]bool{
	"AGENTD_SOCKET":       true,
	"AGENTD_STATE_DIR":    true,
	"AGENTD_CONFIG":       true,
	"AGENTD_ALIASES_FILE": true,
	"AGENTD_ALIASES":      true,
}

// DaemonEnv returns the environment for an auto-started daemon: env without
// session-scoped AGENTD_* variables (AGENTD_ID, AGENTD_TOKEN...; path
// overrides are kept) and without Claude Code markers (CLAUDECODE*,
// CLAUDE_CODE_ENTRYPOINT), which would otherwise leak into every session the
// daemon starts. A non-empty socket is set as AGENTD_SOCKET. Relative path
// overrides are made absolute (the daemon runs from "/").
func DaemonEnv(env []string, socket string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, val, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasPrefix(name, "CLAUDECODE"), name == "CLAUDE_CODE_ENTRYPOINT":
			continue
		case strings.HasPrefix(name, "AGENTD_"):
			if !daemonPathEnv[name] || (name == "AGENTD_SOCKET" && socket != "") {
				continue
			}
			if name != "AGENTD_ALIASES" && val != "" && !filepath.IsAbs(val) {
				if abs, err := filepath.Abs(val); err == nil {
					kv = name + "=" + abs
				}
			}
		}
		out = append(out, kv)
	}
	if socket != "" {
		if abs, err := filepath.Abs(socket); err == nil {
			socket = abs
		}
		out = append(out, "AGENTD_SOCKET="+socket)
	}
	return out
}

// Close closes the connection.
func (c *Client) Close() error { return c.conn.Close() }

// Call sends op with args and decodes the response data into out (if non-nil).
// Daemon-side failures are returned as *proto.RemoteError.
func (c *Client) Call(op string, args, out any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.callLocked(op, args, out)
}

func (c *Client) callLocked(op string, args, out any) error {
	req, err := proto.NewRequest(op, args)
	if err != nil {
		return err
	}
	req.Auth = c.Auth
	if err := c.codec.WriteRequest(req); err != nil {
		return fmt.Errorf("send %s: %w", op, err)
	}
	resp, err := c.codec.ReadResponse()
	if err != nil {
		return fmt.Errorf("read %s response: %w", op, err)
	}
	return resp.Decode(out)
}

// Ping checks the daemon.
func (c *Client) Ping() (proto.PingResult, error) {
	var r proto.PingResult
	err := c.Call(proto.OpPing, nil, &r)
	return r, err
}

// Info returns the daemon's host info: version, epoch, profiles, aliases
// (with source) and harnesses.
func (c *Client) Info() (proto.InfoResult, error) { return c.InfoFor(nil) }

// InfoFor is Info with the caller's environment ("KEY=VALUE", e.g.
// os.Environ()): the daemon then lists the aliases a run from that
// environment would resolve (AGENTD_ALIASES, AGENTD_ALIASES_FILE,
// XDG_CONFIG_HOME, HOME).
func (c *Client) InfoFor(envBase []string) (proto.InfoResult, error) {
	var r proto.InfoResult
	var args any
	if len(envBase) > 0 {
		args = proto.InfoArgs{EnvBase: envBase}
	}
	err := c.Call(proto.OpInfo, args, &r)
	return r, err
}

// Run starts a session.
func (c *Client) Run(a proto.RunArgs) (proto.SessionInfo, error) {
	var r proto.SessionInfo
	err := c.Call(proto.OpRun, a, &r)
	return r, err
}

// Ls lists sessions.
func (c *Client) Ls() ([]proto.SessionInfo, error) {
	var r proto.LsResult
	err := c.Call(proto.OpLs, nil, &r)
	return r.Sessions, err
}

// Kill signals a session (signal "" = TERM).
func (c *Client) Kill(name, signal string) error {
	return c.Call(proto.OpKill, proto.KillArgs{Name: name, Signal: signal}, nil)
}

// Rm removes an exited session.
func (c *Client) Rm(name string) error {
	return c.Call(proto.OpRm, proto.NameArgs{Name: name}, nil)
}

// Dump returns a session's screen (or scrollback).
func (c *Client) Dump(a proto.DumpArgs) (string, error) {
	r, err := c.DumpResult(a)
	return r.Text, err
}

// DumpResult is Dump returning the full result (with the ghost text found).
func (c *Client) DumpResult(a proto.DumpArgs) (proto.DumpResult, error) {
	var r proto.DumpResult
	err := c.Call(proto.OpDump, a, &r)
	return r, err
}

// View returns the semantic view of a session. With a current SinceRevision
// the result has NotModified set and only Name/Epoch/Revision filled.
// Chat asks op chat: a session's conversation as chat entries.
func (c *Client) Chat(a proto.ChatArgs) (proto.ChatResult, error) {
	var r proto.ChatResult
	err := c.Call(proto.OpChat, a, &r)
	return r, err
}

func (c *Client) View(a proto.ViewArgs) (proto.View, error) {
	var v proto.View
	err := c.Call(proto.OpView, a, &v)
	if v.NotModified {
		v.Name = a.Name
	}
	return v, err
}

// ViewAck clears a session's attention flag (humans only) and returns the
// resulting view revision.
func (c *Client) ViewAck(name string) (uint64, error) {
	var r proto.ViewAckResult
	err := c.Call(proto.OpViewAck, proto.NameArgs{Name: name}, &r)
	return r.Revision, err
}

// Type writes raw text into a session, optionally followed by the submit key.
func (c *Client) Type(a proto.TypeArgs) error { return c.Call(proto.OpType, a, nil) }

// Send queues a message.
func (c *Client) Send(a proto.SendArgs) (proto.Message, error) {
	var r proto.Message
	err := c.Call(proto.OpSend, a, &r)
	return r, err
}

// Inbox lists the caller's messages (unread only unless all). A non-empty
// as lists another mailbox (humans only, without changing message states).
func (c *Client) Inbox(as string, all bool) ([]proto.Message, error) {
	var r proto.InboxResult
	err := c.Call(proto.OpInbox, proto.InboxArgs{As: as, All: all}, &r)
	return r.Messages, err
}

// InboxWith is Inbox with every option (as, all, since_digest) and the full
// answer (digest, not_modified).
func (c *Client) InboxWith(a proto.InboxArgs) (proto.InboxResult, error) {
	var r proto.InboxResult
	err := c.Call(proto.OpInbox, a, &r)
	return r, err
}

// Claim takes an unclaimed item of a work queue for the calling session.
func (c *Client) Claim(a proto.ClaimArgs) (proto.Message, error) {
	var r proto.Message
	err := c.Call(proto.OpClaim, a, &r)
	return r, err
}

// Queue lists a work queue's unclaimed items, or every non-empty queue when
// a.Name is empty.
func (c *Client) Queue(a proto.QueueArgs) (proto.QueueResult, error) {
	var r proto.QueueResult
	err := c.Call(proto.OpQueue, a, &r)
	return r, err
}

// Read returns message id (addressed to the caller) and marks it read. A
// non-empty as reads from another mailbox (humans only, without marking).
func (c *Client) Read(as string, id int64) (proto.Message, error) {
	var r proto.Message
	err := c.Call(proto.OpRead, proto.ReadArgs{As: as, ID: id}, &r)
	return r, err
}

// Reply replies to message id as the caller.
func (c *Client) Reply(id int64, body string) (proto.Message, error) {
	var r proto.Message
	err := c.Call(proto.OpReply, proto.ReplyArgs{ID: id, Body: body}, &r)
	return r, err
}

// ReplyQuiet replies like Reply but with notify=false: the reply is stored as
// delivered and never injected into the recipient session.
func (c *Client) ReplyQuiet(id int64, body string) (proto.Message, error) {
	var r proto.Message
	f := false
	err := c.Call(proto.OpReply, proto.ReplyArgs{ID: id, Body: body, Notify: &f}, &r)
	return r, err
}

// Whoami returns the caller's identity as resolved by the daemon.
func (c *Client) Whoami() (proto.WhoamiResult, error) {
	var r proto.WhoamiResult
	err := c.Call(proto.OpWhoami, nil, &r)
	return r, err
}

// Purge deletes mailbox messages (see proto.PurgeArgs).
func (c *Client) Purge(a proto.PurgeArgs) (proto.PurgeResult, error) {
	var r proto.PurgeResult
	err := c.Call(proto.OpPurge, a, &r)
	return r, err
}

// Peers lists addressable sessions.
func (c *Client) Peers() ([]proto.Peer, error) {
	var r proto.PeersResult
	err := c.Call(proto.OpPeers, nil, &r)
	return r.Peers, err
}

// Shutdown asks the daemon to stop.
func (c *Client) Shutdown() error { return c.Call(proto.OpShutdown, nil, nil) }

// Upgrade asks the daemon to exec binary ("" = its own path) in place,
// handing its sessions over. The answer comes before the handoff starts: wait
// for Ping to report another epoch.
func (c *Client) Upgrade(binary string) (proto.UpgradeResult, error) {
	var r proto.UpgradeResult
	err := c.Call(proto.OpUpgrade, proto.UpgradeArgs{Binary: binary}, &r)
	return r, err
}

// Restore relaunches the sessions the last daemon stop ended (op restore).
func (c *Client) Restore(a proto.RestoreArgs) (proto.RestoreResult, error) {
	var r proto.RestoreResult
	err := c.Call(proto.OpRestore, a, &r)
	return r, err
}

// ConfigGet returns the editable tables of the daemon's config.toml.
func (c *Client) ConfigGet() (proto.ConfigView, error) {
	var r proto.ConfigView
	err := c.Call(proto.OpConfigGet, proto.ConfigGetArgs{}, &r)
	return r, err
}

// ConfigSet rewrites the given tables of the daemon's config.toml.
func (c *Client) ConfigSet(a proto.ConfigSetArgs) (proto.ConfigSetResult, error) {
	var r proto.ConfigSetResult
	err := c.Call(proto.OpConfigSet, a, &r)
	return r, err
}

// Attach attaches to a session and returns the connection, already switched
// to binary frames (see proto.ReadFrame / proto.FrameWriter). The first frame
// received is the full redraw. The Client must not be used afterwards; close
// the returned connection when done.
func (c *Client) Attach(name string, cols, rows uint16) (net.Conn, error) {
	return c.AttachWith(proto.AttachArgs{Name: name, Cols: cols, Rows: rows})
}

// AttachWith is Attach with every attach option (observe, passive, history).
func (c *Client) AttachWith(a proto.AttachArgs) (net.Conn, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.callLocked(proto.OpAttach, a, nil); err != nil {
		return nil, err
	}
	return &frameConn{Conn: c.conn, r: c.codec.Reader()}, nil
}

// frameConn reads through the codec's buffer so that frames already buffered
// together with the attach response are not lost.
type frameConn struct {
	net.Conn
	r *bufio.Reader
}

func (f *frameConn) Read(p []byte) (int, error) { return f.r.Read(p) }

// IsRemote reports whether err is a daemon-side error.
func IsRemote(err error) bool {
	var re *proto.RemoteError
	return errors.As(err, &re)
}

// ErrorCode returns the structured error code of a daemon-side error (see
// proto.Code*), or "" when err is not a daemon error, the daemon is old, or
// the error is unclassified. Treat "" as unclassified/internal.
func ErrorCode(err error) string { return proto.CodeOf(err) }

// IsCode reports whether err is a daemon error with the given code.
func IsCode(err error, code string) bool { return code != "" && proto.CodeOf(err) == code }

// Act acts on a session's terminal (prompt, choose, keys, interrupt, cancel).
// A conflict error carries the fresh view in RemoteError.Data
// (proto.ActConflict).
func (c *Client) Act(a proto.ActArgs) (proto.ActResult, error) {
	var r proto.ActResult
	err := c.Call(proto.OpAct, a, &r)
	return r, err
}

// Label merges labels into a session's labels (an empty value removes the
// key) and returns all labels now.
func (c *Client) Label(name string, labels map[string]string) (map[string]string, error) {
	var r proto.LabelResult
	err := c.Call(proto.OpLabel, proto.LabelArgs{Name: name, Labels: labels}, &r)
	return r.Labels, err
}

// Upload stores an image (base64 data) for session name on the daemon's host
// and returns where (op upload; check InfoResult.Features first).
func (c *Client) Upload(name, ext, data string) (proto.UploadResult, error) {
	var r proto.UploadResult
	err := c.Call(proto.OpUpload, proto.UploadArgs{Name: name, Ext: ext, Data: data}, &r)
	return r, err
}

// DocGet reads a stored document.
func (c *Client) DocGet(name string) (proto.DocGetResult, error) {
	var r proto.DocGetResult
	err := c.Call(proto.OpDocGet, proto.DocGetArgs{Name: name}, &r)
	return r, err
}

// DocSet writes a document if version is its current version (conflict
// otherwise) and returns the new version.
func (c *Client) DocSet(name string, value []byte, version uint64) (uint64, error) {
	var r proto.DocSetResult
	err := c.Call(proto.OpDocSet, proto.DocSetArgs{Name: name, Value: value, Version: version}, &r)
	return r.Version, err
}

// HCListener runs op hc_listener (action status, start or stop).
func (c *Client) HCListener(action string) (proto.HCListenResult, error) {
	var r proto.HCListenResult
	err := c.Call(proto.OpHCListen, proto.HCListenArgs{Action: action}, &r)
	return r, err
}

// Turns returns a session's finished turns, oldest first.
func (c *Client) Turns(name string) ([]proto.TurnRecord, error) {
	var r proto.TurnsResult
	err := c.Call(proto.OpTurns, proto.NameArgs{Name: name}, &r)
	return r.Turns, err
}

// TasksSet replaces the calling session's task list (sessions only).
func (c *Client) TasksSet(tasks []proto.Task) (proto.TasksResult, error) {
	if tasks == nil {
		tasks = []proto.Task{}
	}
	var r proto.TasksResult
	err := c.Call(proto.OpTasksSet, proto.TasksSetArgs{Tasks: tasks}, &r)
	return r, err
}

// TaskUpdate changes one task of the calling session's list (sessions only).
func (c *Client) TaskUpdate(a proto.TaskUpdateArgs) (proto.TasksResult, error) {
	var r proto.TasksResult
	err := c.Call(proto.OpTaskUpdate, a, &r)
	return r, err
}

// Tasks returns a session's task list.
func (c *Client) Tasks(name string) (proto.TasksResult, error) {
	var r proto.TasksResult
	err := c.Call(proto.OpTasks, proto.NameArgs{Name: name}, &r)
	return r, err
}

// Board returns the dashboard of the host (humans and relay devices only).
func (c *Client) Board(sinceDigest string) (proto.BoardResult, error) {
	var r proto.BoardResult
	err := c.Call(proto.OpBoard, proto.BoardArgs{SinceDigest: sinceDigest}, &r)
	return r, err
}

// Notes lists the backlog notes (humans and owner relay devices only). A
// matching sinceDigest answers NotModified.
func (c *Client) Notes(states []string, sinceDigest string) (proto.NotesResult, error) {
	var r proto.NotesResult
	err := c.Call(proto.OpNotes, proto.NotesArgs{States: states, SinceDigest: sinceDigest}, &r)
	return r, err
}

// NoteAdd stores a new open backlog note.
func (c *Client) NoteAdd(title, body string) (proto.Note, error) {
	var r proto.Note
	err := c.Call(proto.OpNoteAdd, proto.NoteAddArgs{Title: title, Body: body}, &r)
	return r, err
}

// NoteUpdate edits a backlog note (nil fields unchanged; State may only be "open").
func (c *Client) NoteUpdate(a proto.NoteUpdateArgs) (proto.Note, error) {
	var r proto.Note
	err := c.Call(proto.OpNoteUpdate, a, &r)
	return r, err
}

// NoteRm removes a backlog note and returns it.
func (c *Client) NoteRm(id int64) (proto.Note, error) {
	var r proto.Note
	err := c.Call(proto.OpNoteRm, proto.NoteIDArgs{ID: id}, &r)
	return r, err
}

// NoteAssign hands a backlog note to a running session as a task.
func (c *Client) NoteAssign(a proto.NoteAssignArgs) (proto.NoteAssignResult, error) {
	var r proto.NoteAssignResult
	err := c.Call(proto.OpNoteAssign, a, &r)
	return r, err
}

// Relay calls op relay (humans on this host only; see proto.RelayArgs).
func (c *Client) Relay(a proto.RelayArgs) (proto.RelayResult, error) {
	var r proto.RelayResult
	err := c.Call(proto.OpRelay, a, &r)
	return r, err
}

// PushRegister registers (or refreshes) an FCM token on this host.
func (c *Client) PushRegister(a proto.PushRegisterArgs) (proto.PushRegisterResult, error) {
	var r proto.PushRegisterResult
	err := c.Call(proto.OpPushRegister, a, &r)
	return r, err
}

// PushUnregister removes a token by value or id.
func (c *Client) PushUnregister(a proto.PushUnregisterArgs) (proto.PushUnregisterResult, error) {
	var r proto.PushUnregisterResult
	err := c.Call(proto.OpPushUnregister, a, &r)
	return r, err
}

// PushLs lists the registered tokens (never their values) and the push state.
func (c *Client) PushLs() (proto.PushLsResult, error) {
	var r proto.PushLsResult
	err := c.Call(proto.OpPushLs, struct{}{}, &r)
	return r, err
}

// PushTest sends a test notification to one token (id) or to every token.
func (c *Client) PushTest(id string) (proto.PushTestResult, error) {
	var r proto.PushTestResult
	err := c.Call(proto.OpPushTest, proto.PushTestArgs{ID: id}, &r)
	return r, err
}

// TeamStatus lists the linked teams (team "" = all).
func (c *Client) TeamStatus(team string) (proto.TeamStatusResult, error) {
	var r proto.TeamStatusResult
	err := c.Call(proto.OpTeamStatus, proto.TeamArgs{Team: team}, &r)
	return r, err
}

// TeamJoinLink redeems a team invite link (the daemon pairs with the hub).
func (c *Client) TeamJoinLink(a proto.TeamJoinLinkArgs) (proto.TeamJoinLinkResult, error) {
	var r proto.TeamJoinLinkResult
	err := c.Call(proto.OpTeamJoinLink, a, &r)
	return r, err
}

// TeamMembers returns the accepted roster head of a team.
func (c *Client) TeamMembers(team string) (proto.TeamMembersResult, error) {
	var r proto.TeamMembersResult
	err := c.Call(proto.OpTeamMembers, proto.TeamArgs{Team: team}, &r)
	return r, err
}

// TeamInvite asks the hub for a member invite link (admin).
func (c *Client) TeamInvite(a proto.TeamInviteArgs) (proto.TeamInviteResult, error) {
	var r proto.TeamInviteResult
	err := c.Call(proto.OpTeamInvite, a, &r)
	return r, err
}

// TeamPending lists the members and devices waiting for a roster (admin).
func (c *Client) TeamPending(team string) (proto.TeamPendingResult, error) {
	var r proto.TeamPendingResult
	err := c.Call(proto.OpTeamPending, proto.TeamArgs{Team: team}, &r)
	return r, err
}

// TeamRosterPropose forwards an app-signed roster version to the hub.
func (c *Client) TeamRosterPropose(a proto.TeamRosterProposeArgs) (proto.TeamRosterProposeResult, error) {
	var r proto.TeamRosterProposeResult
	err := c.Call(proto.OpTeamRosterPropose, a, &r)
	return r, err
}

// TeamDeviceAdd registers an app's device key with the hub (pending).
func (c *Client) TeamDeviceAdd(a proto.TeamDeviceAddArgs) (proto.TeamDeviceAddResult, error) {
	var r proto.TeamDeviceAddResult
	err := c.Call(proto.OpTeamDeviceAdd, a, &r)
	return r, err
}

// TeamUnlink removes the daemon's link to a team.
func (c *Client) TeamUnlink(a proto.TeamUnlinkArgs) (proto.TeamUnlinkResult, error) {
	var r proto.TeamUnlinkResult
	err := c.Call(proto.OpTeamUnlink, a, &r)
	return r, err
}

// TeamPause stops a team's hub link (persisted across restarts).
func (c *Client) TeamPause(team string) (proto.TeamStatus, error) {
	var r proto.TeamStatus
	err := c.Call(proto.OpTeamPause, proto.TeamArgs{Team: team}, &r)
	return r, err
}

// TeamResume restarts a paused team's hub link.
func (c *Client) TeamResume(team string) (proto.TeamStatus, error) {
	var r proto.TeamStatus
	err := c.Call(proto.OpTeamResume, proto.TeamArgs{Team: team}, &r)
	return r, err
}

// TeamJoin joins a session to team channels (humans).
func (c *Client) TeamJoin(a proto.TeamJoinArgs) (proto.TeamJoinResult, error) {
	var r proto.TeamJoinResult
	err := c.Call(proto.OpTeamJoin, a, &r)
	return r, err
}

// TeamLeave removes a session from some (none = all) team channels.
func (c *Client) TeamLeave(a proto.TeamLeaveArgs) (proto.TeamJoinResult, error) {
	var r proto.TeamJoinResult
	err := c.Call(proto.OpTeamLeave, a, &r)
	return r, err
}

// TeamOutbox lists the outbound team messages held for review.
func (c *Client) TeamOutbox(team string) (proto.TeamOutboxResult, error) {
	var r proto.TeamOutboxResult
	err := c.Call(proto.OpTeamOutbox, proto.TeamArgs{Team: team}, &r)
	return r, err
}

// TeamOutboxReview approves or drops a held team message.
func (c *Client) TeamOutboxReview(id int64, action string) (proto.TeamOutboxReviewResult, error) {
	var r proto.TeamOutboxReviewResult
	err := c.Call(proto.OpTeamOutboxReview, proto.TeamOutboxReviewArgs{ID: id, Action: action}, &r)
	return r, err
}

// TeamRoster is a joined session's view of its team (a session caller gets
// its own; humans name the session).
func (c *Client) TeamRoster(name string) (proto.TeamRosterResult, error) {
	var r proto.TeamRosterResult
	err := c.Call(proto.OpTeamRoster, proto.TeamRosterArgs{Name: name}, &r)
	return r, err
}
