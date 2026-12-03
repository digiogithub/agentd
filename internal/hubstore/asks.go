package hubstore

// Cross asks (schema v3, story AGED-US-0058). Statements are opaque JSON for
// the store; the hub validates them before calling it.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Ask is one stored cross ask.
type Ask struct {
	ID          string
	FromUser    string
	FromSession string
	GID         string // the asking daemon's client id (dedupe per user)
	Target      string // "@user" or "area:<area>"
	Question    string
	Options     []string
	Task        string
	Created     string // statement time
	Expires     string // statement time
	QHash       string
	Reviewers   []string
	State       string
	Visible     bool   // reviewers were told (state reached pending_reviewer)
	Pre         string // signed pre-approval JSON ("" = none)
	PreText     string
	Review      string // signed review JSON
	ReviewText  string
	Confirm     string // signed confirm JSON
	ConfirmText string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// AskUpdate is a state change; empty strings leave a column unchanged.
type AskUpdate struct {
	State                string
	Visible              bool
	Pre, PreText         string
	Review, ReviewText   string
	Confirm, ConfirmText string
}

const askCols = `id, from_user, from_session, gid, target, question, options, task, created, expires, qhash,
	reviewers, state, visible, pre, pre_text, review, review_text, confirm, confirm_text, created_at, updated_at`

func scanAsk(r interface{ Scan(...any) error }) (Ask, error) {
	var a Ask
	var opts, revs string
	var vis int
	var ca, ua int64
	if err := r.Scan(&a.ID, &a.FromUser, &a.FromSession, &a.GID, &a.Target, &a.Question, &opts, &a.Task, &a.Created,
		&a.Expires, &a.QHash, &revs, &a.State, &vis, &a.Pre, &a.PreText, &a.Review, &a.ReviewText, &a.Confirm,
		&a.ConfirmText, &ca, &ua); err != nil {
		return a, err
	}
	_ = json.Unmarshal([]byte(opts), &a.Options)
	_ = json.Unmarshal([]byte(revs), &a.Reviewers)
	a.Visible, a.CreatedAt, a.UpdatedAt = vis != 0, tm(ca), tm(ua)
	return a, nil
}

func jsonList(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// AddAsk stores a new ask. When (FromUser, GID) already exists nothing is
// stored and the existing ask is returned with dup = true.
func (s *Store) AddAsk(ctx context.Context, a Ask) (Ask, bool, error) {
	if a.ID == "" || a.FromUser == "" || a.GID == "" || a.State == "" {
		return Ask{}, false, fmt.Errorf("%w: ask id, user, gid and state are required", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Ask{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	prev, err := scanAsk(tx.QueryRowContext(ctx, `SELECT `+askCols+` FROM asks WHERE from_user = ? AND gid = ?`, a.FromUser, a.GID))
	if err == nil {
		return prev, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Ask{}, false, err
	}
	now := s.now()
	if _, err := tx.ExecContext(ctx, `INSERT INTO asks(id, from_user, from_session, gid, target, question, options, task,
		created, expires, qhash, reviewers, state, visible, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.FromUser, a.FromSession, a.GID, a.Target, a.Question, jsonList(a.Options), a.Task, a.Created, a.Expires,
		a.QHash, jsonList(a.Reviewers), a.State, b2i(a.Visible), ms(now), ms(now)); err != nil {
		return Ask{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Ask{}, false, err
	}
	a.CreatedAt, a.UpdatedAt = now, now
	return a, false, nil
}

// GetAsk returns an ask by id.
func (s *Store) GetAsk(ctx context.Context, id string) (Ask, error) {
	a, err := scanAsk(s.db.QueryRowContext(ctx, `SELECT `+askCols+` FROM asks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// AskByGID returns the ask user opened with client id gid.
func (s *Store) AskByGID(ctx context.Context, user, gid string) (Ask, error) {
	a, err := scanAsk(s.db.QueryRowContext(ctx, `SELECT `+askCols+` FROM asks WHERE from_user = ? AND gid = ?`, user, gid))
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// UpdateAsk applies u when the ask is still in state from (ErrConflict
// otherwise, ErrNotFound when there is no such ask).
func (s *Store) UpdateAsk(ctx context.Context, id, from string, u AskUpdate) (Ask, error) {
	sets := []string{"state = ?", "updated_at = ?"}
	args := []any{u.State, ms(s.now())}
	add := func(col, v string) {
		if v != "" {
			sets = append(sets, col+" = ?")
			args = append(args, v)
		}
	}
	if u.Visible {
		sets = append(sets, "visible = 1")
	}
	add("pre", u.Pre)
	add("pre_text", u.PreText)
	add("review", u.Review)
	add("review_text", u.ReviewText)
	add("confirm", u.Confirm)
	add("confirm_text", u.ConfirmText)
	args = append(args, id, from)
	r, err := s.db.ExecContext(ctx, `UPDATE asks SET `+strings.Join(sets, ", ")+` WHERE id = ? AND state = ?`, args...)
	if err != nil {
		return Ask{}, err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		if _, err := s.GetAsk(ctx, id); err != nil {
			return Ask{}, err
		}
		return Ask{}, fmt.Errorf("%w: ask %s is no longer %s", ErrConflict, id, from)
	}
	return s.GetAsk(ctx, id)
}

// AskFilter selects asks; empty fields do not filter. Reviewer matches asks
// that list the user as a reviewer and were shown to reviewers.
type AskFilter struct {
	ID          string
	FromUser    string
	FromSession string
	Reviewer    string
	States      []string
	Limit       int // default 500
}

// Asks lists asks, newest first.
func (s *Store) Asks(ctx context.Context, f AskFilter) ([]Ask, error) {
	var where []string
	var args []any
	eq := func(col, v string) {
		if v != "" {
			where = append(where, col+" = ?")
			args = append(args, v)
		}
	}
	eq("id", f.ID)
	eq("from_user", f.FromUser)
	eq("from_session", f.FromSession)
	if f.Reviewer != "" {
		where = append(where, "visible = 1 AND EXISTS (SELECT 1 FROM json_each(asks.reviewers) WHERE value = ?)")
		args = append(args, f.Reviewer)
	}
	if len(f.States) > 0 {
		ph := make([]string, len(f.States))
		for i, st := range f.States {
			ph[i] = "?"
			args = append(args, st)
		}
		where = append(where, "state IN ("+strings.Join(ph, ",")+")")
	}
	q := `SELECT ` + askCols + ` FROM asks`
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, " AND ")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 500
	}
	q += ` ORDER BY created_at DESC, id LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ask
	for rows.Next() {
		a, err := scanAsk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// DueAsks lists the asks in one of the open states whose expires (statement
// time, which sorts as text) is not after now.
func (s *Store) DueAsks(ctx context.Context, open []string, now string) ([]Ask, error) {
	if len(open) == 0 {
		return nil, nil
	}
	ph := make([]string, len(open))
	args := make([]any, 0, len(open)+1)
	for i, st := range open {
		ph[i] = "?"
		args = append(args, st)
	}
	args = append(args, now)
	rows, err := s.db.QueryContext(ctx, `SELECT `+askCols+` FROM asks WHERE state IN (`+strings.Join(ph, ",")+
		`) AND expires <= ? ORDER BY expires`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ask
	for rows.Next() {
		a, err := scanAsk(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CountAgentAsks counts the asks of one agent session created since.
func (s *Store) CountAgentAsks(ctx context.Context, user, session string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM asks WHERE from_user = ? AND from_session = ? AND created_at > ?`,
		user, session, ms(since)).Scan(&n)
	return n, err
}

// CountReviewerAsks counts the asks of owner that listed reviewer, created since.
func (s *Store) CountReviewerAsks(ctx context.Context, owner, reviewer string, since time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM asks WHERE from_user = ? AND created_at > ?
		AND EXISTS (SELECT 1 FROM json_each(asks.reviewers) WHERE value = ?)`, owner, ms(since), reviewer).Scan(&n)
	return n, err
}

// PurgeAsks deletes asks in one of the closed states last changed before t.
func (s *Store) PurgeAsks(ctx context.Context, closed []string, before time.Time) (int, error) {
	if len(closed) == 0 {
		return 0, nil
	}
	ph := make([]string, len(closed))
	args := make([]any, 0, len(closed)+1)
	for i, st := range closed {
		ph[i] = "?"
		args = append(args, st)
	}
	args = append(args, ms(before))
	r, err := s.db.ExecContext(ctx, `DELETE FROM asks WHERE state IN (`+strings.Join(ph, ",")+`) AND updated_at < ?`, args...)
	if err != nil {
		return 0, err
	}
	n, _ := r.RowsAffected()
	return int(n), nil
}
