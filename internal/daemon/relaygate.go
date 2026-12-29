package daemon

// The op gate for relay devices (design docs/design/relay-transport.md §5).
// Local callers are the same uid and many ops do not check identity, so every
// request from a relay stream goes through relayGate first: deny by default,
// an allow-list per scope, and the device's session filter.

import (
	"encoding/json"
	"slices"

	"github.com/digiogithub/agentd/internal/config"
	"github.com/digiogithub/agentd/internal/proto"
)

// relayAudited are the side-effecting ops recorded in relay/audit.log.
var relayAudited = []string{proto.OpRun, proto.OpAct, proto.OpKill, proto.OpRm, proto.OpSend, proto.OpReply,
	proto.OpViewAck, proto.OpLabel, proto.OpDocSet, proto.OpAttach,
	proto.OpNoteAdd, proto.OpNoteUpdate, proto.OpNoteRm, proto.OpNoteAssign,
	proto.OpPushRegister, proto.OpPushUnregister, proto.OpUpload,
	proto.OpTeamJoinLink, proto.OpTeamInvite, proto.OpTeamRosterPropose, proto.OpTeamDeviceAdd,
	proto.OpTeamPause, proto.OpTeamResume, proto.OpTeamUnlink, proto.OpTeamJoin, proto.OpTeamLeave, proto.OpTeamOutboxReview,
	proto.OpTeamAskAnswer, proto.OpTeamAskConfirm, proto.OpTeamAskForward, proto.OpTeamLeaseForce,
	proto.OpTeamLeaseRespond, proto.OpTeamGroupStatement, proto.OpConfigSet,
	proto.OpTeamProjectSet, proto.OpTeamProjectForget, proto.OpTeamMessageAssign, proto.OpTeamMessageDismiss,
	proto.OpApprovalAnswer}

// relayGate checks (and may rewrite) a request from device d. It returns the
// session the request names ("" if none) for the audit log.
func relayGate(d *relayDevice, req *proto.Request) (string, error) {
	forbid := func(why string) error {
		return proto.Errorf(proto.CodeForbidden, "%s: not allowed over the relay (%s)", req.Op, why)
	}
	need := func(scope string) error {
		if !d.atLeast(scope) {
			return proto.Errorf(proto.CodeForbidden, "%s: needs the %s scope (this device has %s)", req.Op, scope, d.Scope)
		}
		return nil
	}
	var named struct {
		Name string `json:"name"`
	}
	if len(req.Args) > 0 {
		_ = json.Unmarshal(req.Args, &named)
	}
	session := func() (string, error) {
		if named.Name == "" {
			return "", proto.Errorf(proto.CodeInvalid, "%s: name required", req.Op)
		}
		if !d.allows(named.Name) {
			return "", proto.Errorf(proto.CodeNotFound, "no session %q", named.Name)
		}
		return named.Name, nil
	}

	switch req.Op {
	case proto.OpPing, proto.OpWhoami, proto.OpInfo, proto.OpLs, proto.OpSubscribe, proto.OpBoard:
		return "", nil
	case proto.OpView, proto.OpChat, proto.OpTurns, proto.OpTasks, proto.OpDump:
		return session()
	case proto.OpAttach:
		name, err := session()
		if err != nil {
			return "", err
		}
		if !d.atLeast(config.RelayScopeOperate) {
			// A view device may watch, never type or resize.
			var a proto.AttachArgs
			if err := json.Unmarshal(req.Args, &a); err != nil {
				return "", proto.Errorf(proto.CodeInvalid, "attach: %v", err)
			}
			a.Observe, a.Passive = true, false
			req.Args, _ = json.Marshal(a)
		}
		return name, nil
	case proto.OpAct, proto.OpViewAck, proto.OpUpload:
		if err := need(config.RelayScopeOperate); err != nil {
			return "", err
		}
		return session()
	case proto.OpSend, proto.OpInbox, proto.OpRead, proto.OpReply:
		if d.Kind != relayDeviceKindOwner {
			return "", forbid("guests have no mailbox")
		}
		return "", need(config.RelayScopeOperate)
	case proto.OpRun:
		// Owner devices that may operate (type into) agents may also start
		// and stop them: a prompt can already make an agent do as much.
		// Guests never start, kill or remove sessions.
		if d.Kind != relayDeviceKindOwner {
			return "", forbid("guests cannot start sessions")
		}
		if err := need(config.RelayScopeOperate); err != nil {
			return "", err
		}
		var a proto.RunArgs
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return "", proto.Errorf(proto.CodeInvalid, "run: %v", err)
		}
		if len(a.Cmd) > 0 || len(a.Env) > 0 || len(a.EnvBase) > 0 {
			return "", forbid("only a harness from a profile can be started remotely: no cmd, env or env_base")
		}
		if len(d.Sessions) > 0 && (a.Name == "" || !d.allows(a.Name)) {
			return "", proto.Errorf(proto.CodeForbidden, "run: this device may only start sessions matching %v (give --name)", d.Sessions)
		}
		return a.Name, nil
	case proto.OpKill, proto.OpRm:
		if d.Kind != relayDeviceKindOwner {
			return "", forbid("guests cannot stop or remove sessions")
		}
		if err := need(config.RelayScopeOperate); err != nil {
			return "", err
		}
		return session()
	case proto.OpLabel:
		if err := need(config.RelayScopeAdmin); err != nil {
			return "", err
		}
		return session()
	case proto.OpRelay:
		// A device may list devices (its own entry unless it is a device
		// admin) and revoke itself; relayDeviceOp decides the rest.
		var a proto.RelayArgs
		if err := json.Unmarshal(req.Args, &a); err != nil {
			return "", proto.Errorf(proto.CodeInvalid, "relay: %v", err)
		}
		if a.Action != proto.RelayDevices && a.Action != proto.RelayRevoke {
			return "", forbid("only devices and revoke")
		}
		return "", nil
	case proto.OpNotes, proto.OpNoteAdd, proto.OpNoteUpdate, proto.OpNoteRm, proto.OpNoteAssign:
		if d.Kind != relayDeviceKindOwner || len(d.Sessions) > 0 {
			return "", forbid("the backlog is for owner devices that are not limited to some sessions")
		}
		return "", need(config.RelayScopeOperate)
	case proto.OpWatch:
		// Which actions: watchDevice.
		if d.Kind != relayDeviceKindOwner || len(d.Sessions) > 0 {
			return "", forbid("watch subscriptions are for owner devices that are not limited to some sessions")
		}
		return "", need(config.RelayScopeOperate)
	case proto.OpPushRegister, proto.OpPushUnregister, proto.OpPushLs:
		// Owner devices of any scope (an app registers its own token);
		// guests have no use for it. push_test is never exposed.
		if d.Kind != relayDeviceKindOwner {
			return "", forbid("guests cannot use push notifications")
		}
		return "", nil
	case proto.OpApprovals, proto.OpApprovalAnswer:
		// The owner's app reads and answers typed approvals: owner devices
		// with the operate scope; session globs filter the records.
		if d.Kind != relayDeviceKindOwner {
			return "", forbid("guests cannot see or answer approvals")
		}
		return "", need(config.RelayScopeOperate)
	case proto.OpTeamStatus, proto.OpTeamJoinLink, proto.OpTeamMembers, proto.OpTeamInvite, proto.OpTeamPending,
		proto.OpTeamRosterPropose, proto.OpTeamDeviceAdd, proto.OpTeamPause, proto.OpTeamResume, proto.OpTeamUnlink,
		proto.OpTeamProjects, proto.OpTeamProjectSet, proto.OpTeamProjectForget:
		// Team ops are host-wide and act for the host's user: owner devices
		// with the operate scope that are not limited to some sessions.
		if d.Kind != relayDeviceKindOwner || len(d.Sessions) > 0 {
			return "", forbid("team ops are for owner devices that are not limited to some sessions")
		}
		return "", need(config.RelayScopeOperate)
	case proto.OpTeamJoin, proto.OpTeamLeave, proto.OpTeamRoster:
		// Joins act on one session: owner devices with the operate scope,
		// session globs apply.
		if d.Kind != relayDeviceKindOwner {
			return "", forbid("team ops are for owner devices")
		}
		if err := need(config.RelayScopeOperate); err != nil {
			return "", err
		}
		return session()
	case proto.OpTeamMessageAssign:
		// The owner assigns a message of their human mailbox to one of their
		// sessions (name): owner devices with the operate scope, session globs
		// apply.
		if d.Kind != relayDeviceKindOwner {
			return "", forbid("team ops are for owner devices")
		}
		if err := need(config.RelayScopeOperate); err != nil {
			return "", err
		}
		return session()
	case proto.OpTeamMessageDismiss:
		if d.Kind != relayDeviceKindOwner || len(d.Sessions) > 0 {
			return "", forbid("team ops are for owner devices that are not limited to some sessions")
		}
		return "", need(config.RelayScopeOperate)
	case proto.OpTeamLeaseRespond:
		// The owner answers for one of its sessions (name): owner devices
		// with the operate scope, session globs apply.
		if d.Kind != relayDeviceKindOwner {
			return "", forbid("team ops are for owner devices")
		}
		if err := need(config.RelayScopeOperate); err != nil {
			return "", err
		}
		return session()
	case proto.OpTeamOutbox, proto.OpTeamOutboxReview, proto.OpTeamBoard, proto.OpTeamAgents,
		proto.OpTeamAsks, proto.OpTeamAskAnswer, proto.OpTeamAskConfirm, proto.OpTeamAskForward,
		proto.OpTeamLeases, proto.OpTeamLeaseForce,
		proto.OpTeamGroups, proto.OpTeamGroupStatement, proto.OpTeamGroupLedger:
		if d.Kind != relayDeviceKindOwner || len(d.Sessions) > 0 {
			return "", forbid("team ops are for owner devices that are not limited to some sessions")
		}
		return "", need(config.RelayScopeOperate)
	case proto.OpConfigGet, proto.OpConfigSet:
		// The daemon's config.toml: owner devices with the admin scope that
		// are not limited to sessions; [relay] and the join token stay with
		// the host (a wrong relay setting would cut the device off).
		if d.Kind != relayDeviceKindOwner || len(d.Sessions) > 0 {
			return "", forbid("the host config is for owner devices that are not limited to some sessions")
		}
		if err := need(config.RelayScopeAdmin); err != nil {
			return "", err
		}
		if req.Op == proto.OpConfigSet && len(req.Args) > 0 {
			var a proto.ConfigSetArgs
			if err := json.Unmarshal(req.Args, &a); err != nil {
				return "", proto.Errorf(proto.CodeInvalid, "config_set: %v", err)
			}
			if a.Relay != nil || a.JoinToken != nil || a.ClearInlineJoinToken {
				return "", forbid("[relay] and the join token can only be changed on the host")
			}
		}
		return "", nil
	case proto.OpDocGet, proto.OpDocSet:
		if len(d.Sessions) > 0 {
			return "", forbid("documents are host-wide; this device is limited to some sessions")
		}
		return "", need(config.RelayScopeAdmin)
	}
	return "", forbid("op not exposed to remote devices")
}

// relayFilterResult trims answers for device d after dispatch.
func relayFilterResult(d *relayDevice, op string, data any) any {
	switch op {
	case proto.OpLs:
		res, ok := data.(proto.LsResult)
		if !ok || len(d.Sessions) == 0 {
			return data
		}
		res.Sessions = slices.DeleteFunc(slices.Clone(res.Sessions), func(si proto.SessionInfo) bool { return !d.allows(si.Name) })
		return res
	case proto.OpInfo:
		res, ok := data.(proto.InfoResult)
		if !ok {
			return data
		}
		// Binary paths stay on the host; whether a harness is there is enough.
		bins := make([]proto.HarnessBin, len(res.HarnessBins))
		for i, hb := range res.HarnessBins {
			hb.Path, hb.ACPPath = "", ""
			bins[i] = hb
		}
		res.HarnessBins = bins
		if d.Kind != relayDeviceKindOwner || !d.atLeast(config.RelayScopeOperate) {
			// Directories of the host: for owner devices that may start sessions.
			res.Aliases = []proto.AliasInfo{}
		}
		return res
	case proto.OpWhoami:
		res, ok := data.(proto.WhoamiResult)
		if !ok {
			return data
		}
		info := d.identity(true)
		res.Device = &info
		return res
	}
	return data
}

// relayAuditOp records side-effecting ops and refusals of relay devices.
func (s *Server) relayAuditOp(d *relayDevice, op, session string, err error) {
	if err == nil && !slices.Contains(relayAudited, op) {
		return
	}
	f := map[string]any{"device": d.ID, "op": op}
	if session != "" {
		f["session"] = session
	}
	if err != nil {
		f["code"] = proto.CodeOf(err)
		if f["code"] == "" {
			f["code"] = "error"
		}
	}
	s.relayAudit("op", f)
}
