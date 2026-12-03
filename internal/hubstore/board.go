package hubstore

// Team board feed (schema v4, design docs/design/team-channels.md §13). The
// store only keeps what the hub validated: it knows nothing about joins.

import (
	"context"
	"encoding/json"
	"time"
)

// BoardRow is one published session of a user.
type BoardRow struct {
	User, Session, Team string
	Status              string
	Attention           bool
	Turn                uint64
	Tasks, Counts       json.RawMessage
	UpdatedAt           time.Time
}

// ReplaceBoard replaces every row of user with rows.
func (s *Store) ReplaceBoard(ctx context.Context, user string, rows []BoardRow) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM board_sessions WHERE user = ?`, user); err != nil {
		return err
	}
	for _, r := range rows {
		att, _ := json.Marshal(r.Attention)
		if _, err := tx.ExecContext(ctx, `INSERT INTO board_sessions(user, session, team, status, attention, turn, tasks, counts, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			user, r.Session, r.Team, r.Status, string(att), int64(r.Turn), string(r.Tasks), string(r.Counts), ms(r.UpdatedAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// BoardRows returns every row, ordered by user and session.
func (s *Store) BoardRows(ctx context.Context) ([]BoardRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT user, session, team, status, attention, turn, tasks, counts, updated_at
		FROM board_sessions ORDER BY user, session`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BoardRow
	for rows.Next() {
		var r BoardRow
		var att, tasks, counts string
		var turn, upd int64
		if err := rows.Scan(&r.User, &r.Session, &r.Team, &r.Status, &att, &turn, &tasks, &counts, &upd); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(att), &r.Attention)
		r.Turn, r.Tasks, r.Counts, r.UpdatedAt = uint64(turn), json.RawMessage(tasks), json.RawMessage(counts), tm(upd)
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteBoardSession removes one row (no error when absent).
func (s *Store) DeleteBoardSession(ctx context.Context, user, session string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM board_sessions WHERE user = ? AND session = ?`, user, session)
	return err
}

// DeleteBoardUser removes every row of a user.
func (s *Store) DeleteBoardUser(ctx context.Context, user string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM board_sessions WHERE user = ?`, user)
	return err
}

// BoardAskRow is an open ask as the board shows it.
type BoardAskRow struct {
	ID, FromUser, FromSession, Target, State string
	Reviewers                                json.RawMessage
	CreatedAt                                time.Time
}

// OpenAsksForBoard lists the asks that are not finished, oldest first. A
// store without the asks table (older schema) answers an empty list.
func (s *Store) OpenAsksForBoard(ctx context.Context) ([]BoardAskRow, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'asks'`).Scan(&n); err != nil || n == 0 {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, from_user, from_session, target, state, reviewers, created_at FROM asks
		WHERE state IN ('pending_owner_pre', 'pending_reviewer', 'pending_owner') ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BoardAskRow
	for rows.Next() {
		var r BoardAskRow
		var rev string
		var created int64
		if err := rows.Scan(&r.ID, &r.FromUser, &r.FromSession, &r.Target, &r.State, &rev, &created); err != nil {
			return nil, err
		}
		r.Reviewers, r.CreatedAt = json.RawMessage(rev), tm(created)
		out = append(out, r)
	}
	return out, rows.Err()
}
