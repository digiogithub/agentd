package hubstore

// Shared resource leases (schema v5, story AGED-US-0062). The hub keeps the
// live leases in memory and writes every change through here; the store
// knows nothing about modes, queues or rosters.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Lease is one lease request: queued, held, then ended (released, expired,
// forced or cancelled).
type Lease struct {
	ID          string
	Resource    string
	User        string
	Session     string
	HostKey     string // the host the session joined from
	Mode        string // exclusive | shared | read | write
	Purpose     string
	Duration    time.Duration // requested duration
	Group       string        // acquire_all group ("" = alone)
	State       string
	Token       uint64
	Ord         uint64 // global request order (FIFO across resources)
	RequestedAt time.Time
	GrantedAt   time.Time
	ExpiresAt   time.Time
	EndedAt     time.Time
	AskedAt     time.Time // holder asked to make room (lease.requested)
	AskedBy     string    // "<user>/<session>" of that waiter
	Answer      string    // holder's answer: release | eta | refuse
	ETA         time.Time
	EscalatedAt time.Time
	Escalation  string // cause of the last escalation ("" = none)
}

const leaseCols = `id, resource, user, session, host_key, mode, purpose, duration_ms, grp, state, token, ord, requested_at,
	granted_at, expires_at, ended_at, asked_at, asked_by, answer, eta_at, escalated_at, escalation`

func msOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func tmOrZero(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return tm(v)
}

func scanLease(r interface{ Scan(...any) error }) (Lease, error) {
	var l Lease
	var dur, tok, ord, req, gr, exp, end, ask, eta, esc int64
	if err := r.Scan(&l.ID, &l.Resource, &l.User, &l.Session, &l.HostKey, &l.Mode, &l.Purpose, &dur, &l.Group, &l.State,
		&tok, &ord, &req, &gr, &exp, &end, &ask, &l.AskedBy, &l.Answer, &eta, &esc, &l.Escalation); err != nil {
		return l, err
	}
	l.Duration, l.Token, l.Ord = time.Duration(dur)*time.Millisecond, uint64(tok), uint64(ord)
	l.RequestedAt, l.GrantedAt, l.ExpiresAt, l.EndedAt = tm(req), tmOrZero(gr), tmOrZero(exp), tmOrZero(end)
	l.AskedAt, l.ETA, l.EscalatedAt = tmOrZero(ask), tmOrZero(eta), tmOrZero(esc)
	return l, nil
}

// LeaseTokens returns the last fencing token of every resource.
func (s *Store) LeaseTokens(ctx context.Context) (map[string]uint64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT resource, last FROM lease_tokens`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]uint64{}
	for rows.Next() {
		var r string
		var v int64
		if err := rows.Scan(&r, &v); err != nil {
			return nil, err
		}
		out[r] = uint64(v)
	}
	return out, rows.Err()
}

// ActiveLeases returns the queued and held leases, in request order.
func (s *Store) ActiveLeases(ctx context.Context) ([]Lease, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+leaseCols+` FROM leases WHERE state IN ('queued', 'held') ORDER BY ord, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Lease
	for rows.Next() {
		l, err := scanLease(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetLease returns one lease by id (any state).
func (s *Store) GetLease(ctx context.Context, id string) (Lease, error) {
	l, err := scanLease(s.db.QueryRowContext(ctx, `SELECT `+leaseCols+` FROM leases WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return l, ErrNotFound
	}
	return l, err
}

// MaxLeaseOrd is the highest request order stored (0 when none).
func (s *Store) MaxLeaseOrd(ctx context.Context) (uint64, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(ord), 0) FROM leases`).Scan(&v)
	return uint64(v), err
}

// ApplyLeases upserts rows and raises the stored last token of every
// resource in tokens (never lowers it), in one transaction.
func (s *Store) ApplyLeases(ctx context.Context, rows []Lease, tokens map[string]uint64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, l := range rows {
		if l.ID == "" || l.Resource == "" || l.User == "" || l.State == "" {
			return fmt.Errorf("%w: lease id, resource, user and state are required", ErrInvalid)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO leases(`+leaseCols+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET state = excluded.state, token = excluded.token, granted_at = excluded.granted_at,
				expires_at = excluded.expires_at, ended_at = excluded.ended_at, asked_at = excluded.asked_at,
				asked_by = excluded.asked_by, answer = excluded.answer, eta_at = excluded.eta_at,
				escalated_at = excluded.escalated_at, escalation = excluded.escalation, host_key = excluded.host_key`,
			l.ID, l.Resource, l.User, l.Session, l.HostKey, l.Mode, l.Purpose, l.Duration.Milliseconds(), l.Group, l.State,
			int64(l.Token), int64(l.Ord), ms(l.RequestedAt), msOrZero(l.GrantedAt), msOrZero(l.ExpiresAt), msOrZero(l.EndedAt),
			msOrZero(l.AskedAt), l.AskedBy, l.Answer, msOrZero(l.ETA), msOrZero(l.EscalatedAt), l.Escalation); err != nil {
			return err
		}
	}
	for r, v := range tokens {
		if _, err := tx.ExecContext(ctx, `INSERT INTO lease_tokens(resource, last) VALUES (?, ?)
			ON CONFLICT(resource) DO UPDATE SET last = MAX(last, excluded.last)`, r, int64(v)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PurgeLeases deletes ended leases (not queued, not held) that ended before
// before; lease_tokens is never purged.
func (s *Store) PurgeLeases(ctx context.Context, before time.Time) (int, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM leases WHERE state NOT IN ('queued', 'held') AND ended_at < ?`, ms(before))
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
