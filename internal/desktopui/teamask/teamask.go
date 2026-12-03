// Package teamask builds and signs the statements of a cross ask for the
// desktop (design docs/design/team-channels.md §5, §10): the review a reviewer
// signs and the confirmation (or owner_first pre-approval) the asking agent's
// owner signs, with this computer's device key. Pure and MyGo-free. Before
// anything is returned the statement is checked with internal/team against
// the head roster (the key must be a device of the right user there), so a
// key the roster does not list never reaches the daemon.
package teamask

import (
	"crypto/ecdsa"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/digiogithub/agentd/internal/team"
)

// Errors with a message fit for the UI (Spanish).
var (
	ErrKeyNotInRoster = errors.New("este equipo no tiene registrada la clave de este equipo de escritorio: un administrador tiene que añadirla al roster (Ajustes > Equipos)")
	ErrExpired        = errors.New("la consulta ha caducado")
	ErrStale          = errors.New("la consulta cambió")
	ErrNoReview       = errors.New("la consulta aún no tiene revisión que confirmar")
)

func keyID(priv *ecdsa.PrivateKey) (string, error) {
	spki, err := team.MarshalPublicKey(&priv.PublicKey)
	if err != nil {
		return "", err
	}
	return team.KeyID(spki), nil
}

// device returns the roster member of the key, or ErrKeyNotInRoster.
func device(priv *ecdsa.PrivateKey, head *team.Roster) (*team.Member, error) {
	kid, err := keyID(priv)
	if err != nil {
		return nil, err
	}
	m, _, ok := head.Body.DeviceByKID(kid)
	if !ok {
		return nil, ErrKeyNotInRoster
	}
	return m, nil
}

func checkOpen(a *team.AskInfo, now time.Time) error {
	exp, err := team.ParseTime(a.Expires)
	if err != nil {
		return err
	}
	if !now.Before(exp) {
		return ErrExpired
	}
	return nil
}

// SignReview builds the review statement of ask a for decision (approve |
// changes | reject) and text, signs it with priv and checks it against head.
// The ask must be pending_reviewer and the key a device of one of its
// reviewers.
func SignReview(priv *ecdsa.PrivateKey, head *team.Roster, a *team.AskInfo, decision, text string, now time.Time) (*team.SignedReview, error) {
	if a.State != team.AskPendingReviewer {
		return nil, fmt.Errorf("%w (estado %s)", ErrStale, a.State)
	}
	if err := checkOpen(a, now); err != nil {
		return nil, err
	}
	m, err := device(priv, head)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(a.Reviewers, m.User) {
		return nil, fmt.Errorf("la clave de este equipo es de %s, que no es revisor de esta consulta", m.User)
	}
	st := team.ReviewStatement{Team: a.Team, Ask: a.Ask, QHash: a.QHash, Reviewer: m.User, Decision: decision,
		Text: team.TextHash(text), At: team.FormatTime(now), Expires: a.Expires}
	sig, err := team.SignStatement(priv, st)
	if err != nil {
		return nil, err
	}
	out := &team.SignedReview{ReviewStatement: st, Signature: sig}
	if err := team.CheckReview(a, *out, text, &head.Body, now); err != nil {
		return nil, err
	}
	return out, nil
}

// SignConfirm builds the owner's confirmation (decision confirm | reject): over
// the stored review when the ask is pending_owner, or the owner_first
// pre-approval (review "-") when it is pending_owner_pre. text is the owner's
// optional instruction (or note). The key must be a device of the ask's owner.
func SignConfirm(priv *ecdsa.PrivateKey, head *team.Roster, a *team.AskInfo, decision, text string, now time.Time) (*team.SignedConfirm, error) {
	var review *team.SignedReview
	reviewHash := team.PreReview
	switch a.State {
	case team.AskPendingOwnerPre:
	case team.AskPendingOwner:
		if a.Review == nil {
			return nil, ErrNoReview
		}
		review = a.Review
		h, err := team.StatementHash(review.ReviewStatement)
		if err != nil {
			return nil, err
		}
		reviewHash = h
	default:
		return nil, fmt.Errorf("%w (estado %s)", ErrStale, a.State)
	}
	if err := checkOpen(a, now); err != nil {
		return nil, err
	}
	m, err := device(priv, head)
	if err != nil {
		return nil, err
	}
	if m.User != a.Owner {
		return nil, fmt.Errorf("la clave de este equipo es de %s, no de %s, el dueño del agente que preguntó", m.User, a.Owner)
	}
	st := team.ConfirmStatement{Team: a.Team, Ask: a.Ask, QHash: a.QHash, Owner: m.User, Review: reviewHash,
		Decision: decision, Text: team.TextHash(text), At: team.FormatTime(now)}
	sig, err := team.SignStatement(priv, st)
	if err != nil {
		return nil, err
	}
	out := &team.SignedConfirm{ConfirmStatement: st, Signature: sig}
	if err := team.CheckConfirm(a, *out, text, review, &head.Body, now); err != nil {
		return nil, err
	}
	return out, nil
}
