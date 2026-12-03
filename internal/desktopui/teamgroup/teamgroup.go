// Package teamgroup builds and signs group statements for the desktop (design
// docs/design/team-channels.md §18, epic AGED-EP-0009): group_create,
// group_join, group_leave (also the withdrawal of a request) and
// group_approve, with this computer's device key. Pure and MyGo-free. The
// seq/prev of the signer's chain come from the current ledger and, before
// anything is returned, the statement is checked with team.GroupState.Check
// against the roster head and that ledger (the key must be a device of a
// member there, the statement must have an effect), so a statement the daemon
// or the hub would refuse never leaves the desktop.
package teamgroup

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"time"

	"github.com/digiogithub/agentd/internal/team"
)

// ErrKeyNotInRoster has a message fit for the UI (Spanish).
var ErrKeyNotInRoster = errors.New("este equipo no tiene registrada la clave de este equipo de escritorio: un administrador tiene que añadirla al roster (Ajustes > Equipos)")

// Env is what a statement is built and checked against: the signer's device
// key, the head roster and the group ledger (ascending lseq, as the hub keeps
// it).
type Env struct {
	Priv    *ecdsa.PrivateKey
	Head    *team.Roster
	Entries []team.LedgerEntry
}

// State folds the roster head and the ledger.
func (e Env) State() *team.GroupState { return team.FoldGroups(&e.Head.Body, e.Entries) }

// User is the roster member the key belongs to.
func (e Env) User() (string, error) {
	spki, err := team.MarshalPublicKey(&e.Priv.PublicKey)
	if err != nil {
		return "", err
	}
	m, _, ok := e.Head.Body.DeviceByKID(team.KeyID(spki))
	if !ok {
		return "", ErrKeyNotInRoster
	}
	return m.User, nil
}

// Result is a signed statement and the state it would produce
// (team.GroupState*: created, member, pending, left, ...).
type Result struct {
	Statement team.SignedGroupStatement
	State     string
}

// sign fills the chain fields of st from gs, signs it with the key and checks
// it as the daemon will.
func (e Env) sign(st team.GroupStatement, now time.Time) (*Result, error) {
	user, err := e.User()
	if err != nil {
		return nil, err
	}
	gs := e.State()
	seq, prev := gs.Head(user).Next()
	st.Team, st.User, st.Seq, st.Prev = e.Head.Body.Team, user, seq, prev
	st.Roster, st.At = e.Head.Body.Version, team.FormatTime(now)
	sig, err := team.SignStatement(e.Priv, st)
	if err != nil {
		return nil, err
	}
	out := team.SignedGroupStatement{GroupStatement: st, Signature: sig}
	state, err := gs.Check(out, now)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	return &Result{Statement: out, State: state}, nil
}

// Create signs a group_create: the signer owns the new group. display may be
// empty; join is team.JoinOpen | JoinApproval | JoinClosed.
func (e Env) Create(group, display, join string, now time.Time) (*Result, error) {
	return e.sign(team.GroupStatement{Kind: team.TypeGroupCreate, Group: group, Display: display, Join: join}, now)
}

// Join signs a group_join (a request when the group needs approval).
func (e Env) Join(group string, now time.Time) (*Result, error) {
	return e.sign(team.GroupStatement{Kind: team.TypeGroupJoin, Group: group}, now)
}

// Leave signs a group_leave: leaving a group, withdrawing a request, or
// dissolving a ledger group the signer was the last member of.
func (e Env) Leave(group string, now time.Time) (*Result, error) {
	return e.sign(team.GroupStatement{Kind: team.TypeGroupLeave, Group: group}, now)
}

// Approve signs a group_approve of an open request: approve = true lets the
// requester in, false denies it.
func (e Env) Approve(group string, req team.GroupRequest, approve bool, now time.Time) (*Result, error) {
	d := team.GroupDecisionDeny
	if approve {
		d = team.GroupDecisionApprove
	}
	return e.sign(team.GroupStatement{Kind: team.TypeGroupApprove, Group: group, Member: req.User, Request: req.Request, Decision: d}, now)
}
