package main

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/digiogithub/agentd/internal/proto"
)

type fakeLeaseAPI struct {
	mu       sync.Mutex
	acquire  proto.TeamLease
	acquired []proto.TeamLeaseAcquireArgs
	renewed  int
	released []string
}

func (f *fakeLeaseAPI) Acquire(a proto.TeamLeaseAcquireArgs) (proto.TeamLease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acquired = append(f.acquired, a)
	return f.acquire, nil
}

func (f *fakeLeaseAPI) Renew(a proto.TeamLeaseRefArgs) (proto.TeamLease, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renewed++
	l := f.acquire
	l.Expires = time.Now().Add(3 * time.Second).UTC().Format(time.RFC3339)
	return l, nil
}

func (f *fakeLeaseAPI) Release(a proto.TeamLeaseRefArgs) (proto.TeamLeaseStateResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.released = append(f.released, a.Lease)
	return proto.TeamLeaseStateResult{Lease: a.Lease, State: "released"}, nil
}

func TestLeaseExecEnvExitCodeAndRelease(t *testing.T) {
	api := &fakeLeaseAPI{acquire: proto.TeamLease{Team: "acme", Lease: "l0123456789abcdef", Resource: "db", Mode: "exclusive",
		Token: 42, Expires: time.Now().Add(3 * time.Second).UTC().Format(time.RFC3339)}}
	var out, errb bytes.Buffer
	err := runLeaseExec(api, leaseExecOpts{resource: "db", wait: time.Second, argv: []string{"sh", "-c",
		`echo "$AGENTD_LEASE_ID $AGENTD_LEASE_TOKEN $AGENTD_LEASE_RESOURCE"; sleep 1.5; exit 7`}}, strings.NewReader(""), &out, &errb)
	var ec exitCodeError
	if !errors.As(err, &ec) || ec.code != 7 {
		t.Fatalf("err = %v, want exit 7 (stderr %q)", err, errb.String())
	}
	if got := strings.TrimSpace(out.String()); got != "l0123456789abcdef 42 db" {
		t.Fatalf("child env = %q", got)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if len(api.released) != 1 || api.released[0] != "l0123456789abcdef" {
		t.Fatalf("released = %v", api.released)
	}
	if api.renewed == 0 {
		t.Fatal("never renewed while the command ran")
	}
	if a := api.acquired[0]; a.Resource != "db" || a.Wait != 1 || !strings.Contains(a.Purpose, "sh -c") {
		t.Fatalf("acquire args = %+v", a)
	}
}

func TestLeaseExecSuccessAndQueued(t *testing.T) {
	api := &fakeLeaseAPI{acquire: proto.TeamLease{Lease: "l1", Resource: "db", Token: 1,
		Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}
	var out, errb bytes.Buffer
	if err := runLeaseExec(api, leaseExecOpts{resource: "db", argv: []string{"sh", "-c", "exit 0"}}, nil, &out, &errb); err != nil {
		t.Fatalf("exit 0: %v", err)
	}
	if len(api.released) != 1 {
		t.Fatalf("released = %v", api.released)
	}
	// Still queued after --wait: the request is cancelled, the command never runs.
	q := &fakeLeaseAPI{acquire: proto.TeamLease{Lease: "l2", Resource: "db", Queued: true, Position: 1, Holder: "beto/b1"}}
	err := runLeaseExec(q, leaseExecOpts{resource: "db", argv: []string{"sh", "-c", "echo ran"}}, nil, &out, &errb)
	if err == nil || !strings.Contains(err.Error(), "not granted") || strings.Contains(out.String(), "ran") {
		t.Fatalf("queued: %v %q", err, out.String())
	}
	if len(q.released) != 1 || q.released[0] != "l2" {
		t.Fatalf("queued request not cancelled: %v", q.released)
	}
}
