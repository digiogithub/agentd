package mailbox

import (
	"context"
	"errors"
	"fmt"
)

// ErrNotAssignable is returned by Reassign for a message that is not an unread
// inbound team message of the expected recipient.
var ErrNotAssignable = errors.New("mailbox: message cannot be reassigned")

// TeamMessagesFor lists the inbound team messages (origin set, plain kind) in
// recipient's mailbox that are still unread (queued or delivered), oldest
// first, at most limit (<= 0: no limit).
func (s *Store) TeamMessagesFor(ctx context.Context, recipient string, limit int) ([]Message, error) {
	q := `SELECT ` + selectCols + ` FROM messages WHERE recipient = ? AND origin IS NOT NULL AND origin <> ''
		AND kind = '' AND state IN ('queued','delivered') ORDER BY id`
	args := []any{recipient}
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	return s.list(ctx, q, args...)
}

// Reassign re-addresses the unread inbound team message id from the mailbox
// of from to the mailbox of to and queues it again (state queued, delivery
// attempts reset), so the delivery loop types it into the new recipient. It
// returns the updated message; ErrNotFound for an unknown id and
// ErrNotAssignable when the message is not an unread team message of from.
func (s *Store) Reassign(ctx context.Context, id int64, from, to string) (Message, error) {
	if to == "" {
		return Message{}, fmt.Errorf("%w: empty recipient", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, fmt.Errorf("mailbox: reassign: %w", err)
	}
	defer tx.Rollback()
	m, err := getMessage(ctx, tx, id)
	if err != nil {
		return Message{}, err
	}
	if m.Origin == "" || m.Kind != "" || m.Recipient != from || !m.Unread() {
		return Message{}, fmt.Errorf("%w: #%d", ErrNotAssignable, id)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET recipient = ?, state = 'queued', attempts = 0,
		delivered_at = NULL WHERE id = ?`, to, id); err != nil {
		return Message{}, fmt.Errorf("mailbox: reassign #%d: %w", id, err)
	}
	m, err = getMessage(ctx, tx, id)
	if err != nil {
		return Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return Message{}, fmt.Errorf("mailbox: reassign: %w", err)
	}
	return m, nil
}

// Redirect re-addresses the queued plain message id (no kind, no team origin,
// not a work-queue item) from the mailbox of from to the mailbox of to,
// keeping it queued with its delivery attempts reset: the delivery loop then
// types it into to. Used when [delivery] on_message starts a new agent for a
// message. ErrNotFound for an unknown id, ErrNotAssignable when the message
// is not a queued plain message of from.
func (s *Store) Redirect(ctx context.Context, id int64, from, to string) (Message, error) {
	if to == "" {
		return Message{}, fmt.Errorf("%w: empty recipient", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, fmt.Errorf("mailbox: redirect: %w", err)
	}
	defer tx.Rollback()
	m, err := getMessage(ctx, tx, id)
	if err != nil {
		return Message{}, err
	}
	if m.Origin != "" || m.Kind != "" || m.Queue != "" || m.Recipient != from || m.State != StateQueued {
		return Message{}, fmt.Errorf("%w: #%d", ErrNotAssignable, id)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE messages SET recipient = ?, attempts = 0 WHERE id = ? AND state = 'queued'`, to, id); err != nil {
		return Message{}, fmt.Errorf("mailbox: redirect #%d: %w", id, err)
	}
	m, err = getMessage(ctx, tx, id)
	if err != nil {
		return Message{}, err
	}
	if err := tx.Commit(); err != nil {
		return Message{}, fmt.Errorf("mailbox: redirect: %w", err)
	}
	return m, nil
}
