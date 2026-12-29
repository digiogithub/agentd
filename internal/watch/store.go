package watch

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"github.com/digiogithub/agentd/internal/proto"
)

// source is a persisted source.
type source struct {
	Name       string                `json:"name"`
	ProposedBy string                `json:"proposed_by"`
	Active     *proto.WatchSourceDef `json:"active,omitempty"`   // approved
	Proposed   *proto.WatchSourceDef `json:"proposed,omitempty"` // waiting for the human
	Rejected   bool                  `json:"rejected,omitempty"`
	QGID       string                `json:"qgid,omitempty"` // open approval question
	QID        int64                 `json:"qid,omitempty"`  // 0 = not stored yet
	Down       bool                  `json:"down,omitempty"`
	Token      string                `json:"token,omitempty"` // webhook secret
	cursor
}

// cursor is how far a source was read. Each type of source uses what it needs.
type cursor struct {
	Seen   []string        `json:"seen,omitempty"` // what the last run returned
	Primed bool            `json:"primed,omitempty"`
	State  json.RawMessage `json:"state,omitempty"`
}

// sent is a notice stored in the mailbox and not known to be read.
type sent struct {
	ID     int64     `json:"id"`
	GID    string    `json:"gid"`
	State  string    `json:"state"`
	At     time.Time `json:"at"`
	Events []Event   `json:"events"`
	Total  int       `json:"total"`
}

// sub is a persisted subscription.
type sub struct {
	proto.WatchSubInfo
	CreatedAt time.Time   `json:"created_at"`
	Seq       uint64      `json:"seq"`
	Pending   []Event     `json:"pending,omitempty"`
	Dropped   int         `json:"dropped,omitempty"`  // of Pending, beyond the cap
	Inflight  *sent       `json:"inflight,omitempty"` // being stored; same gid until accepted
	Sent      []sent      `json:"sent,omitempty"`
	Times     []time.Time `json:"times,omitempty"` // notices of the last hour
	Notes     []string    `json:"notes,omitempty"` // service notices (source down, expired)
	QGID      string      `json:"qgid,omitempty"`  // open backlog question
	QID       int64       `json:"qid,omitempty"`
	Ended     bool        `json:"ended,omitempty"` // removed once its notices are stored
	f         *filter
}

// store keeps sources and subscriptions as JSON rows in SQLite (WAL).
type store struct{ db *sql.DB }

func openStore(path string) (*store, error) {
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600); err != nil {
		return nil, fmt.Errorf("watch: open %s: %w", path, err)
	} else {
		_ = f.Close()
	}
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(10000)")
	q.Add("_pragma", "synchronous(NORMAL)")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("watch: open %s: %w", path, err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS kv (
		bucket TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY (bucket, key)) WITHOUT ROWID;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("watch: schema: %w", err)
	}
	return &store{db: db}, nil
}

func (s *store) close() error { return s.db.Close() }

func (s *store) put(bucket, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO kv(bucket, key, value) VALUES (?, ?, ?)
		ON CONFLICT(bucket, key) DO UPDATE SET value = excluded.value`, bucket, key, string(b))
	return err
}

func (s *store) del(bucket, key string) error {
	_, err := s.db.Exec(`DELETE FROM kv WHERE bucket = ? AND key = ?`, bucket, key)
	return err
}

func (s *store) each(bucket string, fn func(key string, val []byte) error) error {
	rows, err := s.db.Query(`SELECT key, value FROM kv WHERE bucket = ? ORDER BY key`, bucket)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		if err := fn(k, []byte(v)); err != nil {
			return err
		}
	}
	return rows.Err()
}
