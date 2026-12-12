package mailbox

// Team cross asks, local records (design team-channels §10), story
// AGED-US-0058: the asking session's question is kept as its own sent
// message (kind question, recipient = the team address asked, gid = the hub's
// ask id, team_state sent, never injected), and the verified answer becomes a
// reply to it of kind team_answer whose body is the exact notice the delivery
// loop types in.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// KindTeamAnswer is the Message.Kind of a verified team ask answer (or its
// expiry/cancel notice): the body is injected verbatim (sanitized).
const KindTeamAnswer = "team_answer"

// TeamAskRecord is the asking session's copy of a cross ask.
type TeamAskRecord struct {
	From     string // the asking session
	To       string // team address asked (team:<team>/@user or team:<team>/area:x)
	Origin   string // the session's own team address (team:<team>/<user>/<session>)
	GID      string // hub ask id
	Question string
	Options  []string
	Task     string
}

// InsertTeamAsk stores the asking session's question record (state
// delivered, kind question, team_state sent).
func (s *Store) InsertTeamAsk(ctx context.Context, r TeamAskRecord) (Message, error) {
	if strings.TrimSpace(r.From) == "" || !strings.HasPrefix(r.To, TeamPrefix) || r.GID == "" {
		return Message{}, fmt.Errorf("%w: team ask needs a sender, a team recipient and a gid", ErrInvalid)
	}
	if strings.TrimSpace(r.Question) == "" {
		return Message{}, fmt.Errorf("%w: empty question", ErrInvalid)
	}
	var options sql.NullString
	if len(r.Options) > 0 {
		b, _ := json.Marshal(r.Options)
		options = sql.NullString{String: string(b), Valid: true}
	}
	now := s.now().UnixMilli()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO messages(sender, recipient, subject, body, state, attempts, created_at, delivered_at, kind, options, task,
			origin, gid, gid_team, team_state) VALUES (?, ?, '', ?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.From, r.To, r.Question, string(StateDelivered), now, now, KindQuestion, options, nullStr(r.Task),
		nullStr(r.Origin), r.GID, TeamOf(r.To), TeamSent)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return Message{}, fmt.Errorf("%w: gid %q already used", ErrInvalid, r.GID)
		}
		return Message{}, fmt.Errorf("mailbox: team ask: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Message{}, err
	}
	return s.Get(ctx, id)
}

// RetargetTeamAsk points a question record at a new hub ask (forward).
func (s *Store) RetargetTeamAsk(ctx context.Context, id int64, gid, to string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE messages SET gid = ?, gid_team = ?, recipient = ? WHERE id = ? AND kind = ?`, gid, TeamOf(to), to, id, KindQuestion)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("%w: gid %q already used", ErrInvalid, gid)
		}
		return fmt.Errorf("mailbox: retarget #%d: %w", id, err)
	}
	return needRow(res, id)
}

// InsertTeamAnswer stores the answer notice for question q (queued, kind
// team_answer, reply_to q, sender from) and marks q replied, atomically. A
// gid already stored returns the existing message and inserted=false.
func (s *Store) InsertTeamAnswer(ctx context.Context, q Message, from, gid, body string) (Message, bool, error) {
	if gid == "" || strings.TrimSpace(body) == "" || strings.TrimSpace(from) == "" {
		return Message{}, false, fmt.Errorf("%w: team answer needs a sender, a gid and a body", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, false, fmt.Errorf("mailbox: team answer: %w", err)
	}
	defer tx.Rollback()
	if m, err := scanMessage(tx.QueryRowContext(ctx, `SELECT `+selectCols+` FROM messages WHERE gid = ? AND gid_team = ?`, gid, TeamOf(q.Recipient))); err == nil {
		return m, false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Message{}, false, fmt.Errorf("mailbox: team answer: %w", err)
	}
	now := s.now().UnixMilli()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages(sender, recipient, subject, body, reply_to, state, attempts, created_at, kind, gid, gid_team)
		 VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
		from, q.Sender, ReplySubject(q), body, q.ID, string(StateQueued), now, KindTeamAnswer, gid, TeamOf(q.Recipient))
	if err != nil {
		return Message{}, false, fmt.Errorf("mailbox: team answer: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Message{}, false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET state = 'replied', read_at = COALESCE(read_at, ?),
		replied_at = COALESCE(replied_at, ?) WHERE id = ?`, now, now, q.ID); err != nil {
		return Message{}, false, fmt.Errorf("mailbox: team answer: %w", err)
	}
	out, err := getMessage(ctx, tx, id)
	if err != nil {
		return Message{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Message{}, false, fmt.Errorf("mailbox: team answer: %w", err)
	}
	return out, true, nil
}

// OpenTeamAsks lists the questions sessions of this daemon asked team that
// have no answer yet, oldest first.
func (s *Store) OpenTeamAsks(ctx context.Context, team string) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+selectCols+` FROM messages
		WHERE kind = ? AND gid IS NOT NULL AND gid_team = ? AND state <> ? ORDER BY id`,
		KindQuestion, team, string(StateReplied))
	if err != nil {
		return nil, fmt.Errorf("mailbox: open team asks: %w", err)
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("mailbox: open team asks: %w", err)
		}
		if TeamOf(m.Recipient) == team { // not an inbound copy
			out = append(out, m)
		}
	}
	return out, rows.Err()
}
