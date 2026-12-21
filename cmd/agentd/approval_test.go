package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

type fakeApprovalAPI struct {
	submitted proto.ApprovalSubmitArgs
	waits     []proto.Approval // returned in order by ApprovalWait
	waitErr   error
	submitErr error
	answered  string
}

func (f *fakeApprovalAPI) ApprovalSubmit(a proto.ApprovalSubmitArgs) (proto.Approval, error) {
	f.submitted = a
	if f.submitErr != nil {
		return proto.Approval{}, f.submitErr
	}
	return proto.Approval{ID: a.ID, Session: "ag", State: proto.ApprovalPending, ExpiresAt: a.ExpiresAt}, nil
}

func (f *fakeApprovalAPI) ApprovalWait(id string, waitMs int) (proto.Approval, error) {
	if f.waitErr != nil {
		return proto.Approval{}, f.waitErr
	}
	a := f.waits[0]
	if len(f.waits) > 1 {
		f.waits = f.waits[1:]
	}
	return a, nil
}

func (f *fakeApprovalAPI) ApprovalCancel(id string) (proto.Approval, error) {
	return proto.Approval{ID: id, State: proto.ApprovalCancelled}, nil
}

func (f *fakeApprovalAPI) Approvals(a proto.ApprovalsArgs) (proto.ApprovalsResult, error) {
	return proto.ApprovalsResult{Approvals: []proto.Approval{{ID: "r1", Session: "ag", State: "pending", Envelope: "{}"}}}, nil
}

func (f *fakeApprovalAPI) ApprovalAnswer(id, response string) (proto.Approval, error) {
	f.answered = response
	return proto.Approval{ID: id, State: proto.ApprovalAnswered}, nil
}

func runApproval(t *testing.T, f *fakeApprovalAPI, stdin string, args ...string) (string, string, int) {
	t.Helper()
	now := func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) }
	cmd := newApprovalCmd(func() (approvalAPI, func(), error) { return f, func() {}, nil }, now)
	var out, errb bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(args)
	err := cmd.Execute()
	code := 0
	var ec exitCodeError
	switch {
	case errors.As(err, &ec):
		code = ec.code
	case err != nil:
		code = 1
		errb.WriteString(err.Error())
	}
	return out.String(), errb.String(), code
}

func TestApprovalRequestCLI(t *testing.T) {
	env := "{ \"v\":2 ,\"sig\":\"x\" }"
	// Answered: the envelope goes byte for byte (one trailing newline dropped), exit 0.
	f := &fakeApprovalAPI{waits: []proto.Approval{{ID: "r1", State: proto.ApprovalAnswered, Response: `{"v":2,"decision":"deny"}`}}}
	out, _, code := runApproval(t, f, env+"\n", "request", "--id", "r1", "--ttl", "5m", "--wait", "1m")
	if code != 0 || f.submitted.Envelope != env || f.submitted.ExpiresAt != "2026-12-21T12:05:00Z" || f.submitted.WaitMs != 60000 {
		t.Fatalf("code %d submitted %+v", code, f.submitted)
	}
	if !strings.Contains(out, `"response":"{\"v\":2,\"decision\":\"deny\"}"`) {
		t.Fatalf("out %q", out)
	}
	// No --wait: pending, exit 5.
	f = &fakeApprovalAPI{}
	if _, _, code := runApproval(t, f, env, "request", "--id", "r1", "--expires", "2026-12-21T12:10:00Z"); code != approvalExitPending {
		t.Fatalf("pending code %d", code)
	}
	// Usage errors: exit 2.
	for _, args := range [][]string{{"request", "--ttl", "5m"}, {"request", "--id", "r", "--ttl", "5m", "--expires", "x"}, {"request", "--bogus"}} {
		if _, _, code := runApproval(t, &fakeApprovalAPI{}, env, args...); code != approvalExitInvalid {
			t.Errorf("%v: code %d", args, code)
		}
	}
	// A daemon invalid is 2, other daemon errors 1.
	f = &fakeApprovalAPI{submitErr: &proto.RemoteError{Msg: "bad", Code: proto.CodeInvalid}}
	if _, e, code := runApproval(t, f, env, "request", "--id", "r", "--ttl", "5m"); code != 2 || !strings.Contains(e, "code invalid") {
		t.Errorf("invalid: %d %q", code, e)
	}
	f = &fakeApprovalAPI{submitErr: &proto.RemoteError{Msg: "nope", Code: proto.CodeForbidden}}
	if _, _, code := runApproval(t, f, env, "request", "--id", "r", "--ttl", "5m"); code != 1 {
		t.Errorf("forbidden: %d", code)
	}
}

func TestApprovalWaitCLI(t *testing.T) {
	for state, want := range map[string]int{proto.ApprovalExpired: 3, proto.ApprovalCancelled: 4, proto.ApprovalAnswered: 0} {
		f := &fakeApprovalAPI{waits: []proto.Approval{{ID: "r1", State: state}}}
		if _, _, code := runApproval(t, f, "", "wait", "r1"); code != want {
			t.Errorf("%s: code %d", state, code)
		}
	}
	f := &fakeApprovalAPI{waitErr: &proto.RemoteError{Msg: "no approval", Code: proto.CodeNotFound}}
	if _, _, code := runApproval(t, f, "", "wait", "r1"); code != approvalExitCancelled {
		t.Errorf("not found: code %d", code)
	}
	f = &fakeApprovalAPI{}
	if out, _, code := runApproval(t, f, `{"v":2}`+"\r\n", "answer", "r1"); code != 0 || f.answered != `{"v":2}` || !strings.Contains(out, "answered") {
		t.Errorf("answer: %d %q %q", code, f.answered, out)
	}
	if out, _, code := runApproval(t, &fakeApprovalAPI{}, "", "ls"); code != 0 || !strings.Contains(out, "r1") {
		t.Errorf("ls: %d %q", code, out)
	}
}
