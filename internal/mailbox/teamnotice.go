package mailbox

// Team notices (design team-channels §12), story AGED-US-0062: a notice the
// member daemon composes for one of its sessions from a verified hub event
// (lease requests, grants, expiries, forced releases). It is a queued message
// of kind team_notice whose body the delivery loop types in verbatim
// (sanitized); the gid dedupes the same event seen twice (live event and the
// resync after a reconnect).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// KindTeamNotice is the Message.Kind of a daemon-composed team notice.
const KindTeamNotice = "team_notice"

// InsertTeamNotice stores a queued team notice of team for session to. A gid
// already stored for that team returns the existing message and inserted=false.
func (s *Store) InsertTeamNotice(ctx context.Context, team, to, from, gid, subject, body string) (Message, bool, error) {
	if gid == "" || strings.TrimSpace(body) == "" || strings.TrimSpace(from) == "" || strings.TrimSpace(to) == "" {
		return Message{}, false, fmt.Errorf("%w: team notice needs a recipient, a sender, a gid and a body", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Message{}, false, fmt.Errorf("mailbox: team notice: %w", err)
	}
	defer tx.Rollback()
	if m, err := scanMessage(tx.QueryRowContext(ctx, `SELECT `+selectCols+` FROM messages WHERE gid = ? AND gid_team = ?`, gid, team)); err == nil {
		return m, false, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Message{}, false, fmt.Errorf("mailbox: team notice: %w", err)
	}
	res, err := tx.ExecContext(ctx,
		`INSERT INTO messages(sender, recipient, subject, body, state, attempts, created_at, kind, gid, gid_team)
		 VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?)`,
		from, to, subject, body, string(StateQueued), s.now().UnixMilli(), KindTeamNotice, gid, team)
	if err != nil {
		return Message{}, false, fmt.Errorf("mailbox: team notice: %w", err)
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
		return Message{}, false, fmt.Errorf("mailbox: team notice: %w", err)
	}
	return out, true, nil
}
