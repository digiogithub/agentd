package mailbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TeamPrefix starts the recipient of an outbound team message.
const TeamPrefix = "team:"

// Team states of a message (Message.TeamState).
const (
	TeamPending = "pending"
	TeamReview  = "review"
	TeamSent    = "sent"
	TeamFailed  = "failed"
)

// OutboxItem is a team message waiting in the outbound queue.
type OutboxItem struct {
	Message
	Team      string
	Attempts  int // delivery attempts to the hub (not Message.Attempts)
	NextAt    time.Time
	LastError string
}

// TeamOf is the team of a team address ("" when addr is not one).
func TeamOf(addr string) string {
	rest, ok := strings.CutPrefix(addr, TeamPrefix)
	if !ok {
		return ""
	}
	name, _, _ := strings.Cut(rest, "/")
	return name
}

func nullStr(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// EnqueueTeam stores the sender's copy of an outbound team message (recipient
// = the team address as given, state delivered, team_state review or pending,
// no gid yet) and its outbox row (next_at = now). The address syntax beyond
// the "team:" prefix is the caller's to check.
func (s *Store) EnqueueTeam(ctx context.Context, from, to, team, subject, body string, replyTo int64, review bool) (Message, error) {
	from, to = strings.TrimSpace(from), strings.TrimSpace(to)
	if from == "" || !strings.HasPrefix(to, TeamPrefix) || team == "" {
		return Message{}, fmt.Errorf("%w: bad team message (sender, %q recipient and team needed)", ErrInvalid, TeamPrefix)
	}
	if strings.TrimSpace(body) == "" {
		return Message{}, fmt.Errorf("%w: empty body", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, fmt.Errorf("mailbox: enqueue team: %w", err)
	}
	defer tx.Rollback()
	var rt sql.NullInt64
	if replyTo != 0 {
		if _, err := getMessage(ctx, tx, replyTo); err != nil {
			if errors.Is(err, ErrNotFound) {
				return Message{}, fmt.Errorf("%w: reply_to #%d does not exist", ErrInvalid, replyTo)
			}
			return Message{}, err
		}
		rt = sql.NullInt64{Int64: replyTo, Valid: true}
	}
	state := TeamPending
	if review {
		state = TeamReview
	}
	now := s.now().UnixMilli()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages(sender, recipient, subject, body, reply_to, state, attempts, created_at, delivered_at, team_state)
		 VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		from, to, subject, body, rt, string(StateDelivered), now, now, state)
	if err != nil {
		return Message{}, fmt.Errorf("mailbox: enqueue team: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Message{}, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO team_outbox(id, team, attempts, next_at) VALUES (?, ?, 0, ?)`, id, team, now); err != nil {
		return Message{}, fmt.Errorf("mailbox: enqueue team: %w", err)
	}
	out, err := getMessage(ctx, tx, id)
	if err != nil {
		return Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return Message{}, fmt.Errorf("mailbox: enqueue team: %w", err)
	}
	return out, nil
}

// SetTeamGID records the global id of an outbound team message, in the scope
// of the team it is addressed to. A gid already used by another message of
// that team is ErrInvalid.
func (s *Store) SetTeamGID(ctx context.Context, id int64, gid string) error {
	if gid == "" {
		return fmt.Errorf("%w: empty gid", ErrInvalid)
	}
	m, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE messages SET gid = ?, gid_team = ? WHERE id = ?`, gid, TeamOf(m.Recipient), id)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("%w: gid %q already used", ErrInvalid, gid)
		}
		return fmt.Errorf("mailbox: set gid #%d: %w", id, err)
	}
	return needRow(res, id)
}

func needRow(res sql.Result, id int64) error {
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: #%d", ErrNotFound, id)
	}
	return nil
}

// DueTeam returns up to limit pending outbound messages of team whose next_at
// is not after now, oldest first.
func (s *Store) DueTeam(ctx context.Context, team string, now time.Time, limit int) ([]OutboxItem, error) {
	if limit <= 0 {
		limit = 100
	}
	cols := strings.ReplaceAll(selectCols, "\n", " ")
	qcols := ""
	for _, c := range strings.Split(cols, ",") {
		qcols += "m." + strings.TrimSpace(c) + ", "
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+qcols+`o.team, o.attempts, o.next_at, o.last_error
		 FROM team_outbox o JOIN messages m ON m.id = o.id
		 WHERE m.team_state = 'pending' AND o.team = ? AND o.next_at <= ?
		 ORDER BY m.id LIMIT ?`, team, now.UnixMilli(), limit)
	if err != nil {
		return nil, fmt.Errorf("mailbox: due team: %w", err)
	}
	defer rows.Close()
	out := []OutboxItem{}
	for rows.Next() {
		var (
			it      OutboxItem
			nextAt  int64
			lastErr sql.NullString
		)
		m, err := scanMessageWith(rows, &it.Team, &it.Attempts, &nextAt, &lastErr)
		if err != nil {
			return nil, fmt.Errorf("mailbox: due team: %w", err)
		}
		it.Message, it.NextAt, it.LastError = m, time.UnixMilli(nextAt), lastErr.String
		out = append(out, it)
	}
	return out, rows.Err()
}

// MarkTeamSent marks the message sent and drops its outbox row.
func (s *Store) MarkTeamSent(ctx context.Context, id int64) error {
	return s.teamDone(ctx, id, TeamSent, "")
}

// MarkTeamFailed marks the message failed, keeping errText in its outbox row.
func (s *Store) MarkTeamFailed(ctx context.Context, id int64, errText string) error {
	return s.teamDone(ctx, id, TeamFailed, errText)
}

func (s *Store) teamDone(ctx context.Context, id int64, state, errText string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("mailbox: team %s #%d: %w", state, id, err)
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE messages SET team_state = ? WHERE id = ? AND team_state IS NOT NULL`, state, id)
	if err != nil {
		return fmt.Errorf("mailbox: team %s #%d: %w", state, id, err)
	}
	if err := needRow(res, id); err != nil {
		return err
	}
	if state == TeamSent {
		_, err = tx.ExecContext(ctx, `DELETE FROM team_outbox WHERE id = ?`, id)
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE team_outbox SET last_error = ? WHERE id = ?`, errText, id)
	}
	if err != nil {
		return fmt.Errorf("mailbox: team %s #%d: %w", state, id, err)
	}
	return tx.Commit()
}

// MarkTeamAttempt records a failed attempt: attempts+1, the next try at
// nextAt and the error text.
func (s *Store) MarkTeamAttempt(ctx context.Context, id int64, nextAt time.Time, errText string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE team_outbox SET attempts = attempts + 1, next_at = ?, last_error = ? WHERE id = ?`,
		nextAt.UnixMilli(), errText, id)
	if err != nil {
		return fmt.Errorf("mailbox: team attempt #%d: %w", id, err)
	}
	return needRow(res, id)
}

// ReviewTeam resolves a message held for the owner's review: approve moves it
// to pending (sent by the next pass), otherwise it fails with "dropped by
// owner". A message not in review is ErrInvalid.
func (s *Store) ReviewTeam(ctx context.Context, id int64, approve bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("mailbox: review #%d: %w", id, err)
	}
	defer tx.Rollback()
	m, err := getMessage(ctx, tx, id)
	if err != nil {
		return err
	}
	if m.TeamState != TeamReview {
		return fmt.Errorf("%w: #%d is not awaiting review", ErrInvalid, id)
	}
	if approve {
		_, err = tx.ExecContext(ctx, `UPDATE messages SET team_state = 'pending' WHERE id = ?`, id)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE team_outbox SET next_at = ? WHERE id = ?`, s.now().UnixMilli(), id)
		}
	} else {
		_, err = tx.ExecContext(ctx, `UPDATE messages SET team_state = 'failed' WHERE id = ?`, id)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE team_outbox SET last_error = 'dropped by owner' WHERE id = ?`, id)
		}
	}
	if err != nil {
		return fmt.Errorf("mailbox: review #%d: %w", id, err)
	}
	return tx.Commit()
}

// InsertTeamInbound stores a team message for a local session: sender and
// origin = origin, state queued, deduped on gid within the origin's team (a gid already stored returns
// the existing message and inserted=false). replyTo 0 = none; kind "" or
// "question".
func (s *Store) InsertTeamInbound(ctx context.Context, to, origin, gid, subject, body string, replyTo int64, kind string) (Message, bool, error) {
	return s.InsertTeamMessage(ctx, TeamInbound{To: to, Origin: origin, GID: gid, Subject: subject, Body: body,
		ReplyTo: replyTo, Kind: kind})
}

// TeamInbound is an inbound team message to store.
type TeamInbound struct {
	To, Origin, GID string
	Channel         string // without "#"; "" for direct messages
	Subject, Body   string
	ReplyTo         int64  // local id of the message answered, 0 = none
	Kind            string // "" or "question"
	// Delivered stores it as delivered: never injected by the delivery loop,
	// still listed by inbox (delivery modes mentions/digest).
	Delivered bool
}

// InsertTeamMessage is InsertTeamInbound with every field (channel, state).
func (s *Store) InsertTeamMessage(ctx context.Context, in TeamInbound) (Message, bool, error) {
	to, origin := strings.TrimSpace(in.To), strings.TrimSpace(in.Origin)
	if to == "" || origin == "" || in.GID == "" {
		return Message{}, false, fmt.Errorf("%w: recipient, origin and gid are required", ErrInvalid)
	}
	if strings.TrimSpace(in.Body) == "" {
		return Message{}, false, fmt.Errorf("%w: empty body", ErrInvalid)
	}
	if in.Kind != "" && in.Kind != KindQuestion {
		return Message{}, false, fmt.Errorf("%w: unknown kind %q", ErrInvalid, in.Kind)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, false, fmt.Errorf("mailbox: inbound team: %w", err)
	}
	defer tx.Rollback()
	if m, err := scanMessage(tx.QueryRowContext(ctx,
		`SELECT `+selectCols+` FROM messages WHERE gid = ? AND gid_team = ?`, in.GID, TeamOf(origin))); err == nil {
		return m, false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Message{}, false, fmt.Errorf("mailbox: inbound team: %w", err)
	}
	var rt sql.NullInt64
	if in.ReplyTo != 0 {
		if _, err := getMessage(ctx, tx, in.ReplyTo); err != nil {
			if errors.Is(err, ErrNotFound) {
				return Message{}, false, fmt.Errorf("%w: reply_to #%d does not exist", ErrInvalid, in.ReplyTo)
			}
			return Message{}, false, err
		}
		rt = sql.NullInt64{Int64: in.ReplyTo, Valid: true}
	}
	now := s.now().UnixMilli()
	state, delivered := string(StateQueued), sql.NullInt64{}
	if in.Delivered {
		state, delivered = string(StateDelivered), sql.NullInt64{Int64: now, Valid: true}
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages(sender, recipient, subject, body, reply_to, state, attempts, created_at, delivered_at, kind, origin, gid, gid_team, channel)
		 VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)`,
		origin, to, in.Subject, in.Body, rt, state, now, delivered, in.Kind, nullStr(origin), in.GID, TeamOf(origin), nullStr(in.Channel))
	if err != nil {
		return Message{}, false, fmt.Errorf("mailbox: inbound team: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Message{}, false, err
	}
	out, err := getMessage(ctx, tx, id)
	if err != nil {
		return Message{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Message{}, false, fmt.Errorf("mailbox: inbound team: %w", err)
	}
	return out, true, nil
}

// ByGID returns the message of team with that global id (ErrNotFound when
// none). Ids are scoped by team: a hub never reaches another team's messages.
func (s *Store) ByGID(ctx context.Context, team, gid string) (Message, error) {
	if gid == "" {
		return Message{}, fmt.Errorf("%w: no message with an empty gid", ErrNotFound)
	}
	m, err := scanMessage(s.db.QueryRowContext(ctx, `SELECT `+selectCols+` FROM messages WHERE gid = ? AND gid_team = ?`, gid, team))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, fmt.Errorf("%w: gid %q", ErrNotFound, gid)
	}
	return m, err
}

// MarkReplied marks message id replied (and delivered/read if it was not).
func (s *Store) MarkReplied(ctx context.Context, id int64) error {
	ms := s.now().UnixMilli()
	res, err := s.db.ExecContext(ctx, `UPDATE messages SET state = 'replied',
		delivered_at = COALESCE(delivered_at, ?), read_at = COALESCE(read_at, ?), replied_at = COALESCE(replied_at, ?)
		WHERE id = ?`, ms, ms, ms, id)
	if err != nil {
		return fmt.Errorf("mailbox: mark #%d replied: %w", id, err)
	}
	return needRow(res, id)
}

// TeamItems lists outbound team messages in one team state (team "" = every
// team), oldest first, with their outbox rows.
func (s *Store) TeamItems(ctx context.Context, team, state string) ([]OutboxItem, error) {
	qcols := ""
	for _, c := range strings.Split(strings.ReplaceAll(selectCols, "\n", " "), ",") {
		qcols += "m." + strings.TrimSpace(c) + ", "
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+qcols+`o.team, o.attempts, o.next_at, o.last_error
		 FROM team_outbox o JOIN messages m ON m.id = o.id
		 WHERE m.team_state = ? AND (? = '' OR o.team = ?)
		 ORDER BY m.id LIMIT 1000`, state, team, team)
	if err != nil {
		return nil, fmt.Errorf("mailbox: team items: %w", err)
	}
	defer rows.Close()
	out := []OutboxItem{}
	for rows.Next() {
		var (
			it      OutboxItem
			nextAt  int64
			lastErr sql.NullString
		)
		m, err := scanMessageWith(rows, &it.Team, &it.Attempts, &nextAt, &lastErr)
		if err != nil {
			return nil, fmt.Errorf("mailbox: team items: %w", err)
		}
		it.Message, it.NextAt, it.LastError = m, time.UnixMilli(nextAt), lastErr.String
		out = append(out, it)
	}
	return out, rows.Err()
}

// FailTeam marks every outbound message of team still waiting (pending or in
// review) failed with errText and returns their ids (the team was unlinked).
func (s *Store) FailTeam(ctx context.Context, team, errText string) ([]int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("mailbox: fail team: %w", err)
	}
	defer tx.Rollback()
	ids, err := queryIDs(ctx, tx, `SELECT m.id FROM team_outbox o JOIN messages m ON m.id = o.id
		WHERE o.team = ? AND m.team_state IN ('pending', 'review') ORDER BY m.id`, team)
	if err != nil {
		return nil, fmt.Errorf("mailbox: fail team: %w", err)
	}
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE messages SET team_state = 'failed' WHERE id = ?`, id); err != nil {
			return nil, fmt.Errorf("mailbox: fail team: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE team_outbox SET last_error = ? WHERE id = ?`, errText, id); err != nil {
			return nil, fmt.Errorf("mailbox: fail team: %w", err)
		}
	}
	return ids, tx.Commit()
}

func queryIDs(ctx context.Context, tx *sql.Tx, q string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
