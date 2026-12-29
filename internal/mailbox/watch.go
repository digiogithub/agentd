package mailbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// KindWatch is the Message.Kind of an agentd-watch notice.
const KindWatch = "watch"

// WatchScope is the gid_team of messages the watch service stores (notices
// and its questions). A team name cannot hold ":".
const WatchScope = "watch:"

// WatchInsert is a message of the watch service.
type WatchInsert struct {
	From, To, GID, Subject, Body string
	Kind                         string // KindWatch, KindQuestion or ""
	Options                      []string
}

// InsertWatch stores it as queued. A gid already stored returns the existing
// message and inserted=false, so the service may retry safely.
func (s *Store) InsertWatch(ctx context.Context, w WatchInsert) (Message, bool, error) {
	if w.From == "" || w.To == "" || w.GID == "" || strings.TrimSpace(w.Body) == "" {
		return Message{}, false, fmt.Errorf("%w: a watch message needs a sender, a recipient, a gid and a body", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, false, fmt.Errorf("mailbox: watch: %w", err)
	}
	defer tx.Rollback()
	if m, err := scanMessage(tx.QueryRowContext(ctx, `SELECT `+selectCols+` FROM messages WHERE gid = ? AND gid_team = ?`, w.GID, WatchScope)); err == nil {
		return m, false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Message{}, false, fmt.Errorf("mailbox: watch: %w", err)
	}
	var opts sql.NullString
	if len(w.Options) > 0 {
		b, err := json.Marshal(w.Options)
		if err != nil {
			return Message{}, false, err
		}
		opts = sql.NullString{String: string(b), Valid: true}
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages(sender, recipient, subject, body, state, attempts, created_at, kind, options, gid, gid_team)
		 VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?)`,
		w.From, w.To, w.Subject, w.Body, string(StateQueued), s.now().UnixMilli(), w.Kind, opts, w.GID, WatchScope)
	if err != nil {
		return Message{}, false, fmt.Errorf("mailbox: watch: %w", err)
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
		return Message{}, false, fmt.Errorf("mailbox: watch: %w", err)
	}
	return out, true, nil
}

// ReplaceWatch rewrites a watch notice that is still queued for to. ok is
// false (nothing changed) once it was delivered; the message is returned
// either way.
func (s *Store) ReplaceWatch(ctx context.Context, id int64, to, subject, body string) (m Message, ok bool, err error) {
	res, err := s.db.ExecContext(ctx, `UPDATE messages SET subject = ?, body = ? WHERE id = ? AND recipient = ? AND kind = ? AND state = ?`,
		subject, body, id, to, KindWatch, string(StateQueued))
	if err != nil {
		return Message{}, false, fmt.Errorf("mailbox: watch: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Message{}, false, err
	}
	m, err = s.Get(ctx, id)
	return m, n > 0, err
}
