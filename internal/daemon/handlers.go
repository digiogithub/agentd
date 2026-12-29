package daemon

import (
	"context"
	"errors"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/delivery"
	"github.com/digiogithub/agentd/internal/inject"
	"github.com/digiogithub/agentd/internal/mailbox"
	"github.com/digiogithub/agentd/internal/proto"
	"github.com/digiogithub/agentd/internal/screen"
	"github.com/digiogithub/agentd/internal/session"
)

// Child environment variables (AGENTS.md, "Child env").
const (
	EnvID     = "AGENTD_ID"
	EnvSocket = config.EnvSocket
)

// HumanPrefix marks human mailbox addresses ("human:<user>").
const HumanPrefix = "human:"

// requestTimeout bounds mailbox operations of one request.
const requestTimeout = 30 * time.Second

func (s *Server) handleConn(conn net.Conn) {
	defer s.untrack(conn)
	peer, err := peerOf(conn) // for identity resolution (identity.go)
	if err != nil {
		peer = peerInfo{uid: os.Getuid()}
	}
	s.serveConn(conn, peer)
}

// serveConn runs the request loop of one connection: a socket client, or a
// relay stream (peer.device set, every request through relayGate).
func (s *Server) serveConn(conn net.Conn, peer peerInfo) {
	defer func() { _ = conn.Close() }()
	codec := proto.NewCodec(conn)
	for {
		req, err := codec.ReadRequest()
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				s.Log.Debug("read request", "err", err)
			}
			return
		}
		var relaySession string
		if peer.device != nil {
			if relaySession, err = relayGate(peer.device, &req); err != nil {
				s.relayAuditOp(peer.device, req.Op, relaySession, err)
				if werr := codec.WriteResponse(proto.ErrorResponse(classifyError(err))); werr != nil {
					return
				}
				continue
			}
			if req.Op == proto.OpAttach {
				s.relayAuditOp(peer.device, req.Op, relaySession, nil)
			}
		}
		if req.Op == proto.OpAttach {
			if s.handleAttach(conn, codec, req) {
				return // the connection was upgraded to frames and is now done
			}
			continue
		}
		if req.Op == proto.OpSubscribe {
			if s.handleSubscribe(conn, codec, req, peer) {
				return
			}
			continue
		}
		if req.Op == proto.OpWatchLink {
			if s.handleWatchLink(conn, codec, req, peer) {
				return
			}
			continue
		}
		timeout := requestTimeout
		if req.Op == proto.OpTeamLeaseAcquire || req.Op == proto.OpTeamLeaseAcquireAll {
			timeout += proto.MaxLeaseWait * time.Second // it may wait for a grant (bounded by its own wait)
		}
		if req.Op == proto.OpApprovalSubmit || req.Op == proto.OpApprovalWait {
			timeout += proto.MaxApprovalWaitMs * time.Millisecond // long poll, bounded by wait_ms
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		stop := func() {}
		if req.Op == proto.OpAct || timeout != requestTimeout {
			// An act holds the input lock and types into a terminal, and a
			// lease wait holds a queued request: neither may outlive a client
			// that went away.
			ctx, stop = s.cancelOnDisconnect(ctx, conn, codec)
		}
		data, err := s.dispatch(ctx, req, peer)
		stop()
		cancel()
		err = classifyError(err)
		if peer.device != nil {
			if err == nil {
				data = relayFilterResult(peer.device, req.Op, data)
			}
			if req.Op != proto.OpAttach {
				s.relayAuditOp(peer.device, req.Op, relaySession, err)
			}
		}
		var resp proto.Response
		if err != nil {
			s.Log.Debug("op failed", "op", req.Op, "err", err)
			resp = proto.ErrorResponse(err)
		} else if resp, err = proto.OKResponse(data); err != nil {
			resp = proto.ErrorResponse(err)
		}
		if err := codec.WriteResponse(resp); err != nil {
			return
		}
		if req.Op == proto.OpShutdown && resp.OK {
			go s.Shutdown()
			return
		}
		if req.Op == proto.OpUpgrade && resp.OK {
			go s.upgradeAfterReply()
			return
		}
	}
}

// cancelOnDisconnect returns ctx cancelled as soon as the client's connection
// is closed or fails. It watches with a Peek on the codec's reader, so a
// pipelined next request is not consumed; stop ends the watch (it returns
// once the watcher goroutine is gone and the read deadline is cleared).
func (s *Server) cancelOnDisconnect(parent context.Context, conn net.Conn, codec *proto.Codec) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	res := make(chan struct{})
	go func() {
		defer close(res)
		if _, err := codec.Reader().Peek(1); err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
			cancel()
		}
	}()
	return ctx, func() {
		_ = conn.SetReadDeadline(time.Unix(1, 0)) // unblock the Peek
		<-res
		_ = conn.SetReadDeadline(time.Time{})
		cancel()
	}
}

func (s *Server) dispatch(ctx context.Context, req proto.Request, peer peerInfo) (any, error) {
	switch req.Op {
	case proto.OpPing:
		return s.ping(), nil
	case proto.OpInfo:
		var a proto.InfoArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.infoOp(a), nil
	case proto.OpRun:
		var a proto.RunArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		if a.Team != nil {
			who, err := s.resolveCaller(peer, req.Auth)
			if err != nil {
				return nil, err
			}
			if !who.human() {
				return nil, proto.Errorf(proto.CodeForbidden, "run: only a human may join a session to a team")
			}
			return s.runWithTeam(ctx, a)
		}
		info, err := s.run(ctx, a)
		if err == nil && a.Harness != proto.HarnessShell {
			s.teamProjectOnRun(info) // teamproject.go: rejoin question / auto join
		}
		return info, err
	case proto.OpLs:
		// A session caller without agent_view must not read other sessions'
		// transcript preview through ls. An unresolvable identity is treated
		// the same way (no error: ls stays usable).
		who, err := s.resolveCaller(peer, req.Auth)
		strip := err != nil || (who.session && !s.Cfg.Security.AgentView)
		return s.ls(ctx, who.id, strip)
	case proto.OpKill:
		var a proto.KillArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return nil, s.killSession(a)
	case proto.OpRm:
		var a proto.NameArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return nil, s.rm(a.Name)
	case proto.OpDump:
		var a proto.DumpArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.dump(a)
	case proto.OpType:
		var a proto.TypeArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return nil, s.typeText(who, a)
	case proto.OpSend:
		var a proto.SendArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.send(ctx, who, a)
	case proto.OpInbox:
		var a proto.InboxArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.inbox(ctx, who, a)
	case proto.OpRead:
		var a proto.ReadArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.read(ctx, who, a)
	case proto.OpReply:
		var a proto.ReplyArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.reply(ctx, who, a)
	case proto.OpClaim:
		var a proto.ClaimArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.claim(ctx, who, a)
	case proto.OpQueue:
		var a proto.QueueArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.queueList(ctx, who, a)
	case proto.OpPurge:
		var a proto.PurgeArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.purge(ctx, who, a)
	case proto.OpView:
		var a proto.ViewArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.viewOp(who, a)
	case proto.OpChat:
		var a proto.ChatArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.chatOp(who, a)
	case proto.OpViewAck:
		var a proto.NameArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.viewAck(who, a.Name)
	case proto.OpAct:
		var a proto.ActArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.actOp(ctx, who, a)
	case proto.OpLabel:
		var a proto.LabelArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.label(who, a)
	case proto.OpDocGet:
		var a proto.DocGetArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.docGet(a)
	case proto.OpDocSet:
		var a proto.DocSetArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.docSet(who, a)
	case proto.OpTurns:
		var a proto.NameArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.turnsOp(who, a)
	case proto.OpTasksSet:
		var a proto.TasksSetArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.tasksSet(who, a)
	case proto.OpTaskUpdate:
		var a proto.TaskUpdateArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.taskUpdate(who, a)
	case proto.OpBoard:
		var a proto.BoardArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.board(ctx, who, a)
	case proto.OpTasks:
		var a proto.NameArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.tasksOp(who, a)
	case proto.OpNotes:
		var a proto.NotesArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.notesOp(ctx, who, a)
	case proto.OpNoteAdd:
		var a proto.NoteAddArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.noteAdd(ctx, who, a)
	case proto.OpNoteUpdate:
		var a proto.NoteUpdateArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.noteUpdate(ctx, who, a)
	case proto.OpNoteRm:
		var a proto.NoteIDArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.noteRm(ctx, who, a)
	case proto.OpNoteAssign:
		var a proto.NoteAssignArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.noteAssign(ctx, who, a)
	case proto.OpPushRegister:
		var a proto.PushRegisterArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.pushRegister(who, a)
	case proto.OpPushUnregister:
		var a proto.PushUnregisterArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.pushUnregister(who, a)
	case proto.OpApprovalSubmit, proto.OpApprovalWait, proto.OpApprovalCancel, proto.OpApprovals, proto.OpApprovalAnswer:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.approvalOp(ctx, who, req)
	case proto.OpPushLs:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.pushLs(who)
	case proto.OpPushTest:
		var a proto.PushTestArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.pushTest(ctx, who, a)
	case proto.OpHCListen:
		var a proto.HCListenArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.hcListenerOp(who, a)
	case proto.OpRelay:
		var a proto.RelayArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.relayOp(ctx, who, a)
	case proto.OpUpload:
		var a proto.UploadArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.uploadOp(who, a)
	case proto.OpPeers:
		return s.peers(), nil
	case proto.OpWhoami:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.whoami(who), nil
	case proto.OpShutdown:
		return nil, nil
	case proto.OpRestore:
		var a proto.RestoreArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.restoreOp(ctx, who, a)
	case proto.OpConfigGet:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.configGetOp(who) // configedit.go
	case proto.OpConfigSet:
		var a proto.ConfigSetArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.configSetOp(who, a)
	case proto.OpUpgrade:
		var a proto.UpgradeArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.upgradeOp(who, a)
	case proto.OpTeamStatus, proto.OpTeamJoinLink, proto.OpTeamMembers, proto.OpTeamInvite, proto.OpTeamPending,
		proto.OpTeamRosterPropose, proto.OpTeamDeviceAdd, proto.OpTeamPause, proto.OpTeamResume, proto.OpTeamUnlink,
		proto.OpTeamJoin, proto.OpTeamLeave, proto.OpTeamOutbox, proto.OpTeamOutboxReview,
		proto.OpTeamProjects, proto.OpTeamProjectSet, proto.OpTeamProjectForget:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.teamDispatch(ctx, req, who)
	case proto.OpTeamGroups, proto.OpTeamGroupStatement, proto.OpTeamGroupLedger:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.teamGroupDispatch(ctx, req, who) // teamgroup.go
	case proto.OpTeamMessageAssign, proto.OpTeamMessageDismiss:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.teamAssignDispatch(ctx, req, who) // teamassign.go
	case proto.OpTeamAgents:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.teamAgentsDispatch(ctx, req, who) // teamagents.go
	case proto.OpTeamBoard:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.teamBoardDispatch(ctx, req, who)
	case proto.OpTeamAsk, proto.OpTeamAsks, proto.OpTeamAskAnswer, proto.OpTeamAskConfirm, proto.OpTeamAskForward:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.teamAskDispatch(ctx, req, who) // teamask.go
	case proto.OpTeamLeaseAcquire, proto.OpTeamLeaseAcquireAll, proto.OpTeamLeaseRenew, proto.OpTeamLeaseRelease,
		proto.OpTeamLeaseRespond, proto.OpTeamLeases, proto.OpTeamLeaseForce:
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.teamLeaseDispatch(ctx, req, who) // teamlease.go
	case proto.OpTeamRoster:
		var a proto.TeamRosterArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.teamRosterOp(who, a)
	case proto.OpExternalRegister:
		var a proto.ExternalRegisterArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.externalRegister(ctx, peer, who, a)
	case proto.OpExternalUnregister:
		var a proto.ExternalUnregisterArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.externalUnregister(who, a)
	case proto.OpExternalStatus:
		var a proto.ExternalStatusArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.externalStatus(who, a)
	case proto.OpSessionDelivery:
		var a proto.SessionDeliveryArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.sessionDelivery(who, a)
	case proto.OpWatch:
		var a proto.WatchArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		who, err := s.resolveCaller(peer, req.Auth)
		if err != nil {
			return nil, err
		}
		return s.watchOp(ctx, who, a)
	case "":
		return nil, proto.Errorf(proto.CodeInvalid, "missing op")
	default:
		return nil, proto.Errorf(proto.CodeInvalid, "unknown op %q", req.Op)
	}
}

// ---- Sessions ----

// freeName returns base if no session (running, exited or starting) uses it,
// else the first of base2, base3, ... that is free. The name is not reserved:
// run still reserves it under the registry lock (a lost race is `exists`).
func (s *Server) freeName(base string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	taken := func(n string) bool {
		_, a := s.sessions[n]
		_, b := s.starting[n]
		return a || b
	}
	if !taken(base) {
		return base
	}
	for i := 2; ; i++ {
		if n := base + strconv.Itoa(i); !taken(n) {
			return n
		}
	}
}

func (s *Server) run(ctx context.Context, a proto.RunArgs) (proto.SessionInfo, error) {
	return s.runWith(ctx, a, acpLaunch{})
}

// runWith is run; al carries the ACP command and session id of a restored
// ACP session (acprun.go).
func (s *Server) runWith(ctx context.Context, a proto.RunArgs, al acpLaunch) (proto.SessionInfo, error) {
	autoName := a.Name == ""
	switch a.Delivery {
	case "", proto.DeliveryDaemon, proto.DeliverySelf:
	default:
		return proto.SessionInfo{}, proto.Errorf(proto.CodeInvalid, "run: delivery must be %q or %q, got %q", proto.DeliveryDaemon, proto.DeliverySelf, a.Delivery)
	}
	mode, err := s.runMode(a, al)
	if err != nil {
		return proto.SessionInfo{}, err
	}
	a, err = s.resolveRun(a)
	if err != nil {
		return proto.SessionInfo{}, err
	}
	if mode == proto.RunModeACP {
		if a.Cmd, err = s.acpCommand(a, al); err != nil {
			return proto.SessionInfo{}, err
		}
	}
	if autoName {
		// A default name (<harness>@<project>) that is taken gets a number:
		// claude@webapp, claude@webapp2, claude@webapp3. An explicit name that
		// exists stays an error.
		a.Name = s.freeName(a.Name)
	}
	if err := config.ValidName(a.Name); err != nil {
		return proto.SessionInfo{}, proto.WithCode(proto.CodeInvalid, err)
	}
	if len(a.Cmd) == 0 || a.Cmd[0] == "" {
		return proto.SessionInfo{}, proto.Errorf(proto.CodeInvalid, "run: empty command")
	}
	labels, err := mergeLabels(nil, a.Labels)
	if err != nil {
		return proto.SessionInfo{}, err
	}
	if len(labels) == 0 {
		labels = nil
	}
	if a.Cwd != "" {
		if !filepath.IsAbs(a.Cwd) {
			return proto.SessionInfo{}, proto.Errorf(proto.CodeInvalid, "run: cwd %q is not absolute", a.Cwd)
		}
		if fi, err := os.Stat(a.Cwd); err != nil || !fi.IsDir() {
			return proto.SessionInfo{}, proto.Errorf(proto.CodeInvalid, "run: cwd %q is not a directory", a.Cwd)
		}
	}
	// Fixed size policy (ADR-A02): without an explicit size the session gets
	// its profile's cols/rows, never the caller's terminal size.
	profile := s.Cfg.Profile(a.Profile)
	if mode == proto.RunModeACP {
		a.Cols, a.Rows = 0, 0 // no terminal
	} else if a.Cols == 0 {
		a.Cols = uint16(profile.Cols)
	}
	if a.Rows == 0 && mode != proto.RunModeACP {
		a.Rows = uint16(profile.Rows)
	}
	logPath, err := config.SessionLogPath(a.Name)
	if err != nil {
		return proto.SessionInfo{}, err
	}
	// Child env: base (CLI env, stripped) < --env < daemon-set AGENTD_* vars.
	env := make(map[string]string, len(a.Env)+2)
	for k, v := range a.Env {
		env[k] = v
	}
	sock, err := filepath.Abs(s.socketPath())
	if err != nil {
		return proto.SessionInfo{}, err
	}
	env[EnvID] = a.Name
	env[EnvSocket] = sock
	env[EnvToken] = newToken() // identity.go; kept in memory only (in the session's Spec)

	// Reserve the name, then start without holding the registry lock (a slow
	// fork/exec must not stall every other op).
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return proto.SessionInfo{}, proto.Errorf(proto.CodeNotReady, "daemon is shutting down")
	}
	_, exists := s.sessions[a.Name]
	_, starting := s.starting[a.Name]
	if exists || starting {
		s.mu.Unlock()
		return proto.SessionInfo{}, proto.Errorf(proto.CodeExists, "session %q already exists", a.Name)
	}
	s.starting[a.Name] = proto.SessionInfo{
		Name: a.Name, State: StateStarting, Cwd: a.Cwd, Cmd: a.Cmd, Profile: profile.Name,
		Cols: a.Cols, Rows: a.Rows, StartedAt: time.Now(), Labels: labels,
	}
	if mode == proto.RunModeACP {
		info := s.starting[a.Name]
		info.Mode = proto.RunModeACP
		s.starting[a.Name] = info
	}
	created := s.starting[a.Name]
	s.mu.Unlock()
	if mode == proto.RunModeACP {
		return s.startACP(ctx, a, profile, labels, env, logPath, created, al.resume)
	}

	sess, err := session.Start(session.Spec{
		Name: a.Name, Cwd: a.Cwd, Cmd: resolveCmd(a.Cmd, a.EnvBase, env), BaseEnv: s.childBaseEnv(a.EnvBase), Env: env,
		Cols: a.Cols, Rows: a.Rows, LogPath: logPath,
		LogMaxBytes: s.Cfg.Run.LogMaxBytes(), WriteTimeout: s.WriteTimeout,
	})
	s.mu.Lock()
	delete(s.starting, a.Name)
	if err != nil {
		s.mu.Unlock()
		return proto.SessionInfo{}, err
	}
	if s.closing { // Shutdown already collected the sessions to close
		s.mu.Unlock()
		_ = sess.Close()
		return proto.SessionInfo{}, proto.Errorf(proto.CodeNotReady, "daemon is shutting down")
	}
	e := &entry{sess: sess, profile: profile, baseCols: a.Cols, baseRows: a.Rows, restore: s.Cfg.Run.RestoreSize(),
		exitPub: make(chan struct{}), labels: labels}
	e.selfDelivery.Store(a.Delivery == proto.DeliverySelf)
	e.view = newViewState(s, e, a.Name)
	s.sessions[a.Name] = e
	// session.created only for a session that really started (a failed start
	// or a shutdown race publishes nothing, so no session.removed is owed);
	// both before the watcher starts, so they precede any view event.
	s.publish(proto.EvSessionCreated, a.Name, created)
	s.publish(proto.EvSessionStarted, a.Name, proto.SessionInfo{
		Name: a.Name, State: sess.State(), Pid: sess.Pid(), Cwd: a.Cwd, Cmd: a.Cmd, Profile: profile.Name,
		StartedAt: sess.StartedAt(), Cols: a.Cols, Rows: a.Rows, Labels: maps.Clone(labels),
	})
	e.view.start() // under the lock: Shutdown must find a started watcher
	s.mu.Unlock()

	s.Log.Info("session started", "name", a.Name, "pid", sess.Pid(), "cmd", a.Cmd, "cwd", a.Cwd, "profile", profile.Name)
	go s.watchExit(e, a.Name)
	s.kick(a.Name) // messages may have been queued before it started
	return s.info(ctx, e), nil
}

func (s *Server) info(ctx context.Context, e *entry) proto.SessionInfo {
	info := s.infoOf(ctx, e)
	info.Account = s.accountOf(e)
	return info
}

func (s *Server) infoOf(ctx context.Context, e *entry) proto.SessionInfo {
	if e.isExternal() {
		return s.extInfo(ctx, e)
	}
	if e.isACP() {
		return s.acpInfo(ctx, e)
	}
	sess := e.sess
	spec := sess.Spec()
	info := proto.SessionInfo{
		Name:       sess.Name(),
		State:      sess.State(),
		Pid:        sess.Pid(),
		Cwd:        spec.Cwd,
		Cmd:        spec.Cmd,
		Profile:    e.profile.Name,
		StartedAt:  sess.StartedAt(),
		LastOutput: sess.LastOutput(),
		Attached:   e.attachedCount(),
		Title:      sess.Title(),
		Labels:     e.labelsCopy(),
		Tasks:      e.taskSummary(),
		Team:       s.teamSessionInfo(sess.Name()),
		Delivery:   deliveryOf(e),
	}
	if ps := sess.ProgramStatus(); ps.Reported {
		info.Reported = true
		info.ProgramStatus, info.ProgramRecords = programStatus(ps)
	}
	info.Cols, info.Rows = sess.Size()
	if code, ok := sess.ExitCode(); ok {
		info.ExitCode = &code
	} else {
		info.InputState = delivery.InputState(sess, e.profile, time.Now())
	}
	last := info.LastOutput
	if last.IsZero() {
		last = info.StartedAt
	}
	info.IdleMS = time.Since(last).Milliseconds()
	if e.view != nil {
		info.Status, info.Attention, info.Revision, info.Preview, info.Turn = e.view.summary()
	}
	if n, err := s.Store.UnreadCount(ctx, info.Name); err == nil {
		info.Unread = n
	}
	return info
}

// ls lists the sessions. With stripPreview the transcript preview of every
// session other than self is blanked (status and attention stay: peers need
// them).
func (s *Server) ls(ctx context.Context, self string, stripPreview bool) (proto.LsResult, error) {
	res := proto.LsResult{Sessions: []proto.SessionInfo{}}
	for _, e := range s.sortedEntries() {
		info := s.info(ctx, e)
		if stripPreview && info.Name != self {
			info.Preview = ""
		}
		res.Sessions = append(res.Sessions, info)
	}
	if starting := s.startingInfos(); len(starting) > 0 {
		res.Sessions = append(res.Sessions, starting...)
		sort.Slice(res.Sessions, func(i, j int) bool { return res.Sessions[i].Name < res.Sessions[j].Name })
	}
	return res, nil
}

func (s *Server) peers() proto.PeersResult {
	res := proto.PeersResult{Peers: []proto.Peer{}}
	for _, e := range s.sortedEntries() {
		res.Peers = append(res.Peers, proto.Peer{
			Name: e.name(), State: e.state(), Profile: e.profile.Name, Cwd: e.spec().Cwd,
		})
	}
	return res
}

// ParseSignal parses a signal name ("TERM", "SIGTERM", "kill") or number.
// Empty means SIGTERM.
func ParseSignal(v string) (syscall.Signal, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return syscall.SIGTERM, nil
	}
	if n, err := strconv.Atoi(v); err == nil {
		if n <= 0 || n > 64 {
			return 0, proto.Errorf(proto.CodeInvalid, "invalid signal %q", v)
		}
		return syscall.Signal(n), nil
	}
	name := strings.ToUpper(v)
	if !strings.HasPrefix(name, "SIG") {
		name = "SIG" + name
	}
	sig := unix.SignalNum(name)
	if sig == 0 {
		return 0, proto.Errorf(proto.CodeInvalid, "unknown signal %q", v)
	}
	return sig, nil
}

func (s *Server) killSession(a proto.KillArgs) error {
	e, err := s.lookup(a.Name)
	if err != nil {
		return err
	}
	sig, err := ParseSignal(a.Signal)
	if err != nil {
		return err
	}
	e.opKilled.Store(true) // an exit the user asked for is not restored (restore.go)
	if err := e.signal(sig); err != nil {
		if errors.Is(err, session.ErrExited) {
			return proto.Errorf(proto.CodeExited, "session %q has already exited", a.Name)
		}
		return err
	}
	s.Log.Info("session signalled", "name", a.Name, "signal", sig.String())
	return nil
}

func (s *Server) rm(name string) error {
	s.mu.Lock()
	e, ok := s.sessions[name]
	if !ok {
		s.mu.Unlock()
		return proto.Errorf(proto.CodeNotFound, "no such session %q", name)
	}
	if e.state() != session.StateExited {
		s.mu.Unlock()
		return proto.Errorf(proto.CodeConflict, "session %q is still running (kill it first)", name)
	}
	s.mu.Unlock()
	// session.exited is published by a goroutine that may lag the state
	// change: wait for it, so session.removed never precedes it.
	if e.exitPub != nil {
		select {
		case <-e.exitPub:
		case <-time.After(5 * time.Second):
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[name] != e { // removed (and maybe re-created) meanwhile
		return proto.Errorf(proto.CodeNotFound, "no such session %q", name)
	}
	delete(s.sessions, name)
	if e.view != nil {
		e.view.stopOnce.Do(func() { close(e.view.stop) })
	}
	s.Log.Info("session removed", "name", name)
	s.publish(proto.EvSessionRemoved, name, nil)
	s.removeUploads(name)
	s.teamSessionGone(name)
	s.approvalsSessionGone(name, proto.ApprovalReasonSessionRemoved)
	return nil
}

func (s *Server) dump(a proto.DumpArgs) (proto.DumpResult, error) {
	e, err := s.lookup(a.Name)
	if err != nil {
		return proto.DumpResult{}, err
	}
	if e.isExternal() {
		return proto.DumpResult{}, errExternalNoTerminal("dump", a.Name)
	}
	if e.isACP() {
		return s.acpDump(e, a)
	}
	opts := delivery.GhostOpts(e.profile)
	opts.HideGhost = !a.Ghost && !a.ANSI
	var res proto.DumpResult
	switch {
	case (a.Plain || a.Compact) && a.ANSI:
		return proto.DumpResult{}, proto.Errorf(proto.CodeInvalid, "dump: plain and ansi cannot be combined")
	case a.Scrollback && a.ANSI:
		return proto.DumpResult{}, proto.Errorf(proto.CodeInvalid, "dump: ansi output is not supported with scrollback")
	case a.Scrollback:
		res.Text, res.Ghost = e.sess.ScrollbackFiltered(opts)
	case a.ANSI:
		res.Text, res.Ghost = e.sess.ScreenANSI(), e.sess.GhostText(opts.Ghost)
	default:
		res.Text, res.Ghost = e.sess.ScreenFiltered(opts)
	}
	res.GhostHidden = opts.HideGhost && res.Ghost != ""
	if a.Plain || a.Compact {
		res.Text = screen.PlainText(res.Text)
	}
	if a.Compact {
		res.Text = screen.CompactTools(res.Text)
	}
	if a.Cells {
		row := -1
		if a.Row != nil {
			row = *a.Row
		}
		cur, y, cells := e.sess.RowCells(row)
		cd := &proto.CellsDump{CursorX: cur.X, CursorY: cur.Y, Row: y, Cells: make([]proto.CellInfo, len(cells))}
		for i, c := range cells {
			cd.Cells[i] = proto.CellInfo(c)
		}
		res.Cells = cd
	}
	return res, nil
}

func mailboxErr(err error, id int64, who string) error {
	switch {
	case errors.Is(err, mailbox.ErrNotFound):
		return proto.Errorf(proto.CodeNotFound, "message %d not found", id)
	case errors.Is(err, mailbox.ErrForbidden):
		return proto.Errorf(proto.CodeForbidden, "message %d is not addressed to %q", id, who)
	}
	return err
}

func toWire(m mailbox.Message) proto.Message {
	return proto.Message{
		ID: m.ID, Sender: m.Sender, Recipient: m.Recipient, Subject: m.Subject, Body: m.Body,
		ReplyTo: m.ReplyTo, State: string(m.State), Attempts: m.Attempts, CreatedAt: m.CreatedAt,
		DeliveredAt: m.DeliveredAt, ReadAt: m.ReadAt, RepliedAt: m.RepliedAt,
		Queue: m.Queue, ClaimedAt: m.ClaimedAt, Kind: m.Kind, Options: m.Options, Task: m.Task,
		Origin: m.Origin, Channel: m.Channel, TeamState: m.TeamState,
	}
}

// classifyError gives an uncoded error from a lower layer its stable code:
// a PTY write timeout is `timeout`, a paste that never showed up is
// `verify_failed`, a pending human draft is `busy`. Errors that already carry
// a code are untouched; the message wording never changes.
func classifyError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, session.ErrWriteTimeout):
		return proto.WithCode(proto.CodeTimeout, err)
	case errors.Is(err, inject.ErrPasteNotVisible):
		return proto.WithCode(proto.CodeVerifyFailed, err)
	case errors.Is(err, inject.ErrDraft):
		return proto.WithCode(proto.CodeBusy, err)
	}
	return err
}
