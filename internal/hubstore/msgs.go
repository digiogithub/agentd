package hubstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ---- joins ----

// Join is one agent session of a user joined to channels.
type Join struct {
	User     string
	Session  string
	HostKey  string // the tunnel that joined (copies are routed to it)
	Channels []string
	Caps     []string
	Delivery string
	Group    string // the session's group ("" = none; schema v6)
	JoinedAt time.Time
}

// PutJoin inserts or replaces a join.
func (s *Store) PutJoin(ctx context.Context, j Join) error {
	ch, _ := json.Marshal(j.Channels)
	cp, _ := json.Marshal(j.Caps)
	_, err := s.db.ExecContext(ctx, `INSERT INTO joins(user, session, host_key, channels, caps, delivery, grp, joined_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user, session) DO UPDATE SET host_key = excluded.host_key, channels = excluded.channels,
			caps = excluded.caps, delivery = excluded.delivery, grp = excluded.grp, joined_at = excluded.joined_at`,
		j.User, j.Session, j.HostKey, string(ch), string(cp), j.Delivery, j.Group, ms(j.JoinedAt))
	return err
}

// DeleteJoin removes one join (no error when absent).
func (s *Store) DeleteJoin(ctx context.Context, user, session string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM joins WHERE user = ? AND session = ?`, user, session)
	return err
}

// Joins returns every join.
func (s *Store) Joins(ctx context.Context) ([]Join, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT user, session, host_key, channels, caps, delivery, grp, joined_at FROM joins ORDER BY user, session`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Join
	for rows.Next() {
		var j Join
		var ch, cp string
		var at int64
		if err := rows.Scan(&j.User, &j.Session, &j.HostKey, &ch, &cp, &j.Delivery, &j.Group, &at); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(ch), &j.Channels)
		_ = json.Unmarshal([]byte(cp), &j.Caps)
		j.JoinedAt = tm(at)
		out = append(out, j)
	}
	return out, rows.Err()
}

// ---- message copies ----

// MsgCopy is one recipient copy of a posted message. Data is the opaque
// message payload (the hub's JSON without seq and gid, which come from the
// columns).
type MsgCopy struct {
	Seq       uint64
	GID       string // "h<epoch>-<seq>", set by Post
	SrcGID    string // the poster's client gid
	User      string // recipient user
	Session   string // recipient session ("" = the person)
	HostKey   string // route to this host only ("" = any host of the user)
	Data      []byte
	CreatedAt time.Time
	Acked     bool
}

// PostLookup returns the stored result of a post already made by user with
// gid inside the dedupe window (ok=false when none).
func (s *Store) PostLookup(ctx context.Context, user, gid string) ([]byte, bool, error) {
	var r string
	err := s.db.QueryRowContext(ctx, `SELECT result FROM posts WHERE user = ? AND gid = ?`, user, gid).Scan(&r)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return []byte(r), true, nil
}

// Post stores the copies of one post and its dedupe row atomically: each
// copy gets its seq and gid "h<epoch>-<seq>". result builds the stored answer
// from the copies (with seqs). When (user, gid) was already posted nothing is
// stored and the earlier result is returned with dup = true.
func (s *Store) Post(ctx context.Context, user, gid, epoch string, copies []MsgCopy,
	result func([]MsgCopy) []byte) (out []MsgCopy, res []byte, dup bool, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var prev string
	err = tx.QueryRowContext(ctx, `SELECT result FROM posts WHERE user = ? AND gid = ?`, user, gid).Scan(&prev)
	if err == nil {
		return nil, []byte(prev), true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, nil, false, err
	}
	now := s.now()
	for _, c := range copies {
		r, err := tx.ExecContext(ctx, `INSERT INTO msgs(src_gid, user, session, host_key, data, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, c.SrcGID, c.User, c.Session, c.HostKey, string(c.Data), ms(now))
		if err != nil {
			return nil, nil, false, err
		}
		id, err := r.LastInsertId()
		if err != nil {
			return nil, nil, false, err
		}
		c.Seq, c.GID, c.CreatedAt = uint64(id), "h"+epoch+"-"+strconv.FormatInt(id, 10), now
		if _, err := tx.ExecContext(ctx, `UPDATE msgs SET gid = ? WHERE seq = ?`, c.GID, id); err != nil {
			return nil, nil, false, err
		}
		out = append(out, c)
	}
	res = result(out)
	if _, err := tx.ExecContext(ctx, `INSERT INTO posts(user, gid, result, created_at) VALUES (?, ?, ?, ?)`,
		user, gid, string(res), ms(now)); err != nil {
		return nil, nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, false, err
	}
	return out, res, false, nil
}

const msgCols = `seq, gid, src_gid, user, session, host_key, data, created_at, acked`

func scanCopy(r interface{ Scan(...any) error }) (MsgCopy, error) {
	var c MsgCopy
	var seq, at int64
	var data string
	var acked int
	if err := r.Scan(&seq, &c.GID, &c.SrcGID, &c.User, &c.Session, &c.HostKey, &data, &at, &acked); err != nil {
		return c, err
	}
	c.Seq, c.Data, c.CreatedAt, c.Acked = uint64(seq), []byte(data), tm(at), acked != 0
	return c, nil
}

// PendingMsgs returns up to limit unacked copies of user routed to hostKey
// (or to any host) with seq > after, oldest first; more reports a cut.
func (s *Store) PendingMsgs(ctx context.Context, user, hostKey string, after uint64, limit int) ([]MsgCopy, bool, error) {
	if limit <= 0 {
		limit = 500
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+msgCols+` FROM msgs
		WHERE user = ? AND acked = 0 AND seq > ? AND (host_key = '' OR host_key = ?)
		ORDER BY seq LIMIT ?`, user, int64(after), hostKey, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	var out []MsgCopy
	for rows.Next() {
		c, err := scanCopy(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	return out, more, nil
}

// AckMsgs marks copies of user acked; it returns how many changed.
func (s *Store) AckMsgs(ctx context.Context, user string, seqs []uint64) (int, error) {
	if len(seqs) == 0 {
		return 0, nil
	}
	if len(seqs) > 1000 {
		return 0, fmt.Errorf("%w: at most 1000 seqs per ack", ErrInvalid)
	}
	args := []any{user}
	ph := make([]string, len(seqs))
	for i, q := range seqs {
		ph[i] = "?"
		args = append(args, int64(q))
	}
	r, err := s.db.ExecContext(ctx, `UPDATE msgs SET acked = 1 WHERE user = ? AND acked = 0 AND seq IN (`+
		strings.Join(ph, ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	n, _ := r.RowsAffected()
	return int(n), nil
}

// MsgByGID returns the copy with that hub gid.
func (s *Store) MsgByGID(ctx context.Context, gid string) (MsgCopy, error) {
	c, err := scanCopy(s.db.QueryRowContext(ctx, `SELECT `+msgCols+` FROM msgs WHERE gid = ?`, gid))
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

// DeleteUser drops every join and queued copy of a user (member removed).
func (s *Store) DeleteUser(ctx context.Context, user string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM joins WHERE user = ?`, user); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM msgs WHERE user = ?`, user); err != nil {
		return err
	}
	return tx.Commit()
}

// PurgeMsgs deletes copies created before msgsBefore and dedupe rows created
// before postsBefore; it returns how many copies went.
func (s *Store) PurgeMsgs(ctx context.Context, msgsBefore, postsBefore time.Time) (int, error) {
	r, err := s.db.ExecContext(ctx, `DELETE FROM msgs WHERE created_at < ?`, ms(msgsBefore))
	if err != nil {
		return 0, err
	}
	n, _ := r.RowsAffected()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM posts WHERE created_at < ?`, ms(postsBefore)); err != nil {
		return int(n), err
	}
	return int(n), nil
}
