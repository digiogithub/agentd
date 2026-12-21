package daemon

// Typed approval transport (contract docs/design/api/approvals.md, story
// SEN-US-0099). agentd is a courier: a session submits an opaque envelope, the
// owner's app reads it (op approvals) and delivers an opaque response (op
// approval_answer), which goes back to the waiting requester (approval_submit
// / approval_wait). Records live in memory only. The envelope and the
// response are never parsed beyond "a JSON object", never logged and never
// typed into a terminal; who approved is decided by the external broker that
// verifies the signature inside the response.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

var approvalIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// approvalKeepClosed is how long a closed record stays readable (a var for
// tests).
var approvalKeepClosed = proto.ApprovalKeepClosedS * time.Second

type approvalRec struct {
	a       proto.Approval
	expires time.Time
	created time.Time
	done    chan struct{} // closed when the record leaves pending
	timer   *time.Timer
}

// approvalStore holds the records; the zero value is ready.
type approvalStore struct {
	mu      sync.Mutex
	recs    map[string]*approvalRec
	submits map[string][]time.Time // per session, inside the submit window
}

func approvalTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// jsonObject reports whether b is one valid JSON object.
func jsonObject(b string) bool {
	t := strings.TrimLeft(b, " \t\r\n")
	return strings.HasPrefix(t, "{") && json.Valid([]byte(b))
}

func (s *Server) approvalSubmit(ctx context.Context, who caller, a proto.ApprovalSubmitArgs) (proto.Approval, error) {
	if who.dev != nil {
		return proto.Approval{}, proto.Errorf(proto.CodeForbidden, "approval_submit: relay devices cannot request approvals")
	}
	if !approvalIDRe.MatchString(a.ID) {
		return proto.Approval{}, proto.Errorf(proto.CodeInvalid, "approval_submit: id must match [A-Za-z0-9._-]{1,64}")
	}
	if len(a.Envelope) == 0 || len(a.Envelope) > proto.MaxApprovalEnvelope || !jsonObject(a.Envelope) {
		return proto.Approval{}, proto.Errorf(proto.CodeInvalid, "approval_submit: envelope must be a JSON object of 1..%d bytes", proto.MaxApprovalEnvelope)
	}
	if a.WaitMs < 0 || a.WaitMs > proto.MaxApprovalWaitMs {
		return proto.Approval{}, proto.Errorf(proto.CodeInvalid, "approval_submit: wait_ms must be 0..%d", proto.MaxApprovalWaitMs)
	}
	exp, err := time.Parse(time.RFC3339Nano, a.ExpiresAt)
	now := time.Now()
	if err != nil {
		return proto.Approval{}, proto.Errorf(proto.CodeInvalid, "approval_submit: expires_at must be RFC 3339")
	}
	if !exp.After(now) || exp.Sub(now) > proto.MaxApprovalTTLHours*time.Hour {
		return proto.Approval{}, proto.Errorf(proto.CodeInvalid, "approval_submit: expires_at must be in the future and at most %d h ahead", proto.MaxApprovalTTLHours)
	}

	st := &s.approvals
	st.mu.Lock()
	if st.recs == nil {
		st.recs = map[string]*approvalRec{}
		st.submits = map[string][]time.Time{}
	}
	if r, ok := st.recs[a.ID]; ok {
		same := r.a.Requester == who.id && r.a.Envelope == a.Envelope && r.expires.Equal(exp)
		st.mu.Unlock()
		if !same {
			return proto.Approval{}, proto.Errorf(proto.CodeExists, "approval_submit: id %q is already in use", a.ID)
		}
		return s.approvalWaitRec(ctx, a.ID, a.WaitMs)
	}
	pending := 0
	for _, r := range st.recs {
		if r.a.Requester == who.id && r.a.State == proto.ApprovalPending {
			pending++
		}
	}
	if pending >= proto.MaxApprovalPending {
		st.mu.Unlock()
		return proto.Approval{}, &proto.CodedError{Code: proto.CodeBusy, Data: map[string]string{"reason": "pending"},
			Msg: "approval_submit: too many pending approvals for this session"}
	}
	window := now.Add(-proto.ApprovalSubmitWindowS * time.Second)
	sub := slices.DeleteFunc(st.submits[who.id], func(t time.Time) bool { return t.Before(window) })
	if len(sub) >= proto.MaxApprovalSubmits {
		st.submits[who.id] = sub
		st.mu.Unlock()
		return proto.Approval{}, &proto.CodedError{Code: proto.CodeBusy, Data: map[string]string{"reason": "rate"},
			Msg: "approval_submit: too many approval requests from this session, try later"}
	}
	st.submits[who.id] = append(sub, now)
	r := &approvalRec{
		a: proto.Approval{ID: a.ID, Requester: who.id, Session: sessionOf(who), State: proto.ApprovalPending, Envelope: a.Envelope,
			CreatedAt: approvalTime(now), ExpiresAt: approvalTime(exp)},
		created: now, expires: exp, done: make(chan struct{}),
	}
	id := a.ID
	r.timer = time.AfterFunc(exp.Sub(now), func() { s.approvalClose(id, r, proto.ApprovalExpired, proto.ApprovalReasonExpires, "", "") })
	st.recs[id] = r
	st.mu.Unlock()

	s.Log.Info("approval", "id", id, "requester", who.id, "state", proto.ApprovalPending, "envelope_bytes", len(a.Envelope),
		"expires", r.a.ExpiresAt)
	s.publish(proto.EvApprovalChanged, sessionOf(who), proto.ApprovalChangedData{ID: id, Requester: who.id, State: proto.ApprovalPending})
	return s.approvalWaitRec(ctx, id, a.WaitMs)
}

// approvalClose moves r (still the record of id) out of pending. It returns
// false when r is no longer pending.
func (s *Server) approvalClose(id string, r *approvalRec, state, reason, by, response string) bool {
	st := &s.approvals
	st.mu.Lock()
	if st.recs[id] != r || r.a.State != proto.ApprovalPending {
		st.mu.Unlock()
		return false
	}
	now := time.Now()
	r.a.State, r.a.Reason, r.a.By, r.a.Response, r.a.ClosedAt = state, reason, by, response, approvalTime(now)
	if r.timer != nil {
		r.timer.Stop()
	}
	close(r.done)
	time.AfterFunc(approvalKeepClosed, func() {
		st.mu.Lock()
		if st.recs[id] == r {
			delete(st.recs, id)
		}
		st.mu.Unlock()
	})
	session, requester := r.a.Session, r.a.Requester
	st.mu.Unlock()

	s.Log.Info("approval", "id", id, "requester", requester, "state", state, "reason", reason, "by", by, "response_bytes", len(response))
	s.publish(proto.EvApprovalChanged, session, proto.ApprovalChangedData{ID: id, Requester: requester, State: state, Reason: reason})
	s.pushd.resolveApproval(requester, id)
	return true
}

// approvalView copies a record for an answer: no envelope; the response only
// when withResponse.
func approvalView(r *approvalRec, withResponse bool) proto.Approval {
	a := r.a
	a.Envelope = ""
	if !withResponse {
		a.Response = ""
	}
	return a
}

func (s *Server) approvalGet(id string) (*approvalRec, error) {
	st := &s.approvals
	st.mu.Lock()
	defer st.mu.Unlock()
	if r, ok := st.recs[id]; ok {
		return r, nil
	}
	return nil, proto.Errorf(proto.CodeNotFound, "no approval %q", id)
}

// approvalWaitRec waits up to waitMs for the record to close and answers it
// (with its response: callers are the requester or a human).
func (s *Server) approvalWaitRec(ctx context.Context, id string, waitMs int) (proto.Approval, error) {
	r, err := s.approvalGet(id)
	if err != nil {
		return proto.Approval{}, err
	}
	if waitMs > 0 {
		t := time.NewTimer(time.Duration(waitMs) * time.Millisecond)
		select {
		case <-r.done:
		case <-t.C:
		case <-ctx.Done():
		}
		t.Stop()
	}
	st := &s.approvals
	st.mu.Lock()
	defer st.mu.Unlock()
	return approvalView(r, true), nil
}

func (s *Server) approvalWait(ctx context.Context, who caller, a proto.ApprovalWaitArgs) (proto.Approval, error) {
	if a.WaitMs < 0 || a.WaitMs > proto.MaxApprovalWaitMs {
		return proto.Approval{}, proto.Errorf(proto.CodeInvalid, "approval_wait: wait_ms must be 0..%d", proto.MaxApprovalWaitMs)
	}
	if err := s.approvalOwned(who, a.ID); err != nil {
		return proto.Approval{}, err
	}
	return s.approvalWaitRec(ctx, a.ID, a.WaitMs)
}

// approvalOwned allows humans on the socket any record and a session its own
// records (another session's id is not_found).
func (s *Server) approvalOwned(who caller, id string) error {
	r, err := s.approvalGet(id)
	if err != nil {
		return err
	}
	if who.dev != nil {
		return proto.Errorf(proto.CodeForbidden, "approvals: relay devices only list and answer")
	}
	if who.session && r.a.Requester != who.id {
		return proto.Errorf(proto.CodeNotFound, "no approval %q", id)
	}
	return nil
}

func (s *Server) approvalCancel(who caller, a proto.ApprovalIDArgs) (proto.Approval, error) {
	if err := s.approvalOwned(who, a.ID); err != nil {
		return proto.Approval{}, err
	}
	r, _ := s.approvalGet(a.ID)
	if r == nil || !s.approvalClose(a.ID, r, proto.ApprovalCancelled, proto.ApprovalReasonRequester, "", "") {
		return proto.Approval{}, s.approvalConflict("approval_cancel", a.ID)
	}
	st := &s.approvals
	st.mu.Lock()
	defer st.mu.Unlock()
	return approvalView(r, false), nil
}

func (s *Server) approvalConflict(op, id string) error {
	r, err := s.approvalGet(id)
	if err != nil {
		return err
	}
	st := &s.approvals
	st.mu.Lock()
	state := r.a.State
	st.mu.Unlock()
	return &proto.CodedError{Code: proto.CodeConflict, Data: map[string]string{"state": state},
		Msg: op + ": approval " + id + " is " + state}
}

// approvalReader refuses sessions: approvals are the owner's to read and
// answer.
func approvalReader(op string, who caller) error {
	if who.session {
		return proto.Errorf(proto.CodeForbidden, "%s: approvals are answered by the owner's devices, not by agent sessions", op)
	}
	return nil
}

func (s *Server) approvalsList(who caller, a proto.ApprovalsArgs) (proto.ApprovalsResult, error) {
	if err := approvalReader("approvals", who); err != nil {
		return proto.ApprovalsResult{}, err
	}
	states := a.States
	if len(states) == 0 {
		states = []string{proto.ApprovalPending}
	}
	for _, x := range states {
		switch x {
		case proto.ApprovalPending, proto.ApprovalAnswered, proto.ApprovalExpired, proto.ApprovalCancelled:
		default:
			return proto.ApprovalsResult{}, proto.Errorf(proto.CodeInvalid, "approvals: unknown state %q", x)
		}
	}
	st := &s.approvals
	st.mu.Lock()
	recs := make([]*approvalRec, 0, len(st.recs))
	for _, r := range st.recs {
		if slices.Contains(states, r.a.State) && approvalVisible(who, r) {
			recs = append(recs, r)
		}
	}
	slices.SortFunc(recs, func(x, y *approvalRec) int {
		if c := x.created.Compare(y.created); c != 0 {
			return c
		}
		return strings.Compare(x.a.ID, y.a.ID)
	})
	res := proto.ApprovalsResult{Approvals: make([]proto.Approval, 0, len(recs))}
	h := sha256.New()
	for _, r := range recs {
		x := r.a
		x.Response = ""
		res.Approvals = append(res.Approvals, x)
		h.Write([]byte(x.ID + "\x00" + x.State + ";"))
	}
	st.mu.Unlock()
	res.Digest = "a" + hex.EncodeToString(h.Sum(nil)[:8])
	if a.SinceDigest != "" && a.SinceDigest == res.Digest {
		return proto.ApprovalsResult{Approvals: []proto.Approval{}, Digest: res.Digest, NotModified: true}, nil
	}
	return res, nil
}

func (s *Server) approvalAnswer(who caller, a proto.ApprovalAnswerArgs) (proto.Approval, error) {
	if err := approvalReader("approval_answer", who); err != nil {
		return proto.Approval{}, err
	}
	if len(a.Response) == 0 || len(a.Response) > proto.MaxApprovalResponse || !jsonObject(a.Response) {
		return proto.Approval{}, proto.Errorf(proto.CodeInvalid, "approval_answer: response must be a JSON object of 1..%d bytes", proto.MaxApprovalResponse)
	}
	r, err := s.approvalGet(a.ID)
	if err != nil {
		return proto.Approval{}, err
	}
	st := &s.approvals
	st.mu.Lock()
	visible, expires := approvalVisible(who, r), r.expires
	st.mu.Unlock()
	if !visible {
		return proto.Approval{}, proto.Errorf(proto.CodeNotFound, "no approval %q", a.ID)
	}
	if !time.Now().Before(expires) {
		s.approvalClose(a.ID, r, proto.ApprovalExpired, proto.ApprovalReasonExpires, "", "")
		return proto.Approval{}, s.approvalConflict("approval_answer", a.ID)
	}
	by := who.id
	if who.dev != nil {
		by = "device:" + who.dev.ID
	}
	if !s.approvalClose(a.ID, r, proto.ApprovalAnswered, "", by, a.Response) {
		return proto.Approval{}, s.approvalConflict("approval_answer", a.ID)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return approvalView(r, false), nil
}

// approvalsSessionGone cancels the pending records of a session that exited
// or was removed.
func (s *Server) approvalsSessionGone(session, reason string) {
	st := &s.approvals
	st.mu.Lock()
	var ids []string
	var recs []*approvalRec
	for id, r := range st.recs {
		if r.a.Session == session && r.a.State == proto.ApprovalPending {
			ids, recs = append(ids, id), append(recs, r)
		}
	}
	st.mu.Unlock()
	for i, id := range ids {
		s.approvalClose(id, recs[i], proto.ApprovalCancelled, reason, "", "")
	}
}

// boardApprovals lists the pending records a board caller may see.
func (s *Server) boardApprovals(who caller) []proto.BoardApproval {
	st := &s.approvals
	st.mu.Lock()
	defer st.mu.Unlock()
	var recs []*approvalRec
	for _, r := range st.recs {
		if r.a.State == proto.ApprovalPending && approvalVisible(who, r) {
			recs = append(recs, r)
		}
	}
	slices.SortFunc(recs, func(x, y *approvalRec) int {
		if c := x.created.Compare(y.created); c != 0 {
			return c
		}
		return strings.Compare(x.a.ID, y.a.ID)
	})
	out := make([]proto.BoardApproval, 0, len(recs))
	for _, r := range recs {
		out = append(out, proto.BoardApproval{ID: r.a.ID, Requester: r.a.Requester, Session: r.a.Session, CreatedAt: r.a.CreatedAt, ExpiresAt: r.a.ExpiresAt})
	}
	return out
}

// approvalOp decodes and serves the approval ops.
func (s *Server) approvalOp(ctx context.Context, who caller, req proto.Request) (any, error) {
	switch req.Op {
	case proto.OpApprovalSubmit:
		var a proto.ApprovalSubmitArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.approvalSubmit(ctx, who, a)
	case proto.OpApprovalWait:
		var a proto.ApprovalWaitArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.approvalWait(ctx, who, a)
	case proto.OpApprovalCancel:
		var a proto.ApprovalIDArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.approvalCancel(who, a)
	case proto.OpApprovals:
		var a proto.ApprovalsArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.approvalsList(who, a)
	default:
		var a proto.ApprovalAnswerArgs
		if err := req.DecodeArgs(&a); err != nil {
			return nil, err
		}
		return s.approvalAnswer(who, a)
	}
}

// sessionOf is the caller's session name, "" for a human.
func sessionOf(who caller) string {
	if who.session {
		return who.id
	}
	return ""
}

// approvalVisible reports whether a reader may see r: humans on the socket
// any record; a relay device the records of sessions inside its globs, and
// those of a human requester only when it is not limited to some sessions.
// Callers hold the store lock.
func approvalVisible(who caller, r *approvalRec) bool {
	if who.dev == nil {
		return true
	}
	if r.a.Session == "" {
		return len(who.dev.Sessions) == 0
	}
	return who.dev.allows(r.a.Session)
}
