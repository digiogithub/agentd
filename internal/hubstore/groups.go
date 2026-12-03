package hubstore

// Group ledger (schema v6, design docs/design/team-channels.md §18.4). The
// store keeps accepted statements in acceptance order; the hub verifies them
// (team.GroupState) before calling AppendLedger.

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// LedgerRow is one accepted group statement.
type LedgerRow struct {
	LSeq       uint64
	User       string
	Seq        uint64
	Hash       string // hex SHA-256 of the statement bytes (the user's next prev)
	Statement  []byte // wire JSON (team.SignedGroupStatement)
	AcceptedAt time.Time
}

// ChainHead is the last entry of one user's chain.
type ChainHead struct {
	Seq  uint64
	Hash string
}

// AppendLedger stores an accepted statement and returns its lseq (never
// reused). ErrConflict = (user, seq) already stored; ErrInvalid = the ledger
// holds max entries already (max <= 0: no limit).
func (s *Store) AppendLedger(ctx context.Context, user string, seq uint64, hash string, statement []byte, max int) (uint64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if max > 0 {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_ledger`).Scan(&n); err != nil {
			return 0, err
		}
		if n >= max {
			return 0, fmt.Errorf("%w: the group ledger holds %d entries", ErrInvalid, n)
		}
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO group_ledger(user, seq, hash, statement, accepted_at) VALUES (?, ?, ?, ?, ?)`,
		user, int64(seq), hash, string(statement), ms(s.now()))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, fmt.Errorf("%w: %s already has statement %d", ErrConflict, user, seq)
		}
		return 0, err
	}
	id, err := r.LastInsertId()
	if err != nil {
		return 0, err
	}
	return uint64(id), tx.Commit()
}

// Ledger returns up to limit entries with lseq > after, ascending; more
// reports whether entries follow (limit <= 0: every entry).
func (s *Store) Ledger(ctx context.Context, after uint64, limit int) (out []LedgerRow, more bool, err error) {
	q := `SELECT lseq, user, seq, hash, statement, accepted_at FROM group_ledger WHERE lseq > ? ORDER BY lseq`
	args := []any{int64(after)}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit+1)
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var r LedgerRow
		var lseq, seq, at int64
		var st string
		if err := rows.Scan(&lseq, &r.User, &seq, &r.Hash, &st, &at); err != nil {
			return nil, false, err
		}
		r.LSeq, r.Seq, r.Statement, r.AcceptedAt = uint64(lseq), uint64(seq), []byte(st), tm(at)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if limit > 0 && len(out) > limit {
		out, more = out[:limit], true
	}
	return out, more, nil
}

// LedgerHead is the highest lseq stored (0 = empty ledger).
func (s *Store) LedgerHead(ctx context.Context) (uint64, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(lseq), 0) FROM group_ledger`).Scan(&v)
	return uint64(v), err
}

// LedgerCount is the number of stored entries.
func (s *Store) LedgerCount(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_ledger`).Scan(&n)
	return n, err
}

// LedgerHeads returns every user's chain head (the entry with the highest seq).
func (s *Store) LedgerHeads(ctx context.Context) (map[string]ChainHead, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.user, l.seq, l.hash FROM group_ledger l
		JOIN (SELECT user, MAX(seq) AS seq FROM group_ledger GROUP BY user) h ON h.user = l.user AND h.seq = l.seq`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ChainHead{}
	for rows.Next() {
		var u, h string
		var seq int64
		if err := rows.Scan(&u, &seq, &h); err != nil {
			return nil, err
		}
		out[u] = ChainHead{Seq: uint64(seq), Hash: h}
	}
	return out, rows.Err()
}

// LedgerUsers lists the users with entries, sorted.
func (s *Store) LedgerUsers(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT user FROM group_ledger ORDER BY user`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountLedgerSince counts user's entries accepted at or after since (rate limit).
func (s *Store) CountLedgerSince(ctx context.Context, user string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM group_ledger WHERE user = ? AND accepted_at >= ?`,
		user, ms(since)).Scan(&n)
	return n, err
}

// DeleteLedgerUser removes every entry of user (member removed) and returns
// how many went.
func (s *Store) DeleteLedgerUser(ctx context.Context, user string) (int, error) {
	return s.DeleteLedgerFrom(ctx, user, 0)
}

// DeleteLedgerFrom removes user's entries with lseq >= from (a truncated
// chain) and returns how many went.
func (s *Store) DeleteLedgerFrom(ctx context.Context, user string, from uint64) (int, error) {
	r, err := s.db.ExecContext(ctx, `DELETE FROM group_ledger WHERE user = ? AND lseq >= ?`, user, int64(from))
	if err != nil {
		return 0, err
	}
	n, _ := r.RowsAffected()
	return int(n), nil
}
