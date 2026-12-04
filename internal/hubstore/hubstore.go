// Package hubstore is the persistent state of agentd-hub (design
// docs/design/team-channels.md §15): one SQLite database (WAL, file 0600) with
// versioned migrations. Schema v1 (story AGED-US-0054) holds the team meta,
// the accepted roster chain (statement and exact body bytes), pending members
// and devices, and invites; v2 (AGED-US-0057) channel joins, per-user message
// queues and post dedupe; v3 (AGED-US-0058) cross asks; v4 (AGED-US-0060) the board feed; v5 (AGED-US-0062) leases; v6
// (AGED-US-0070) the group ledger and the session's group on joins. It knows nothing about the protocol: the hub validates everything
// before calling it.
package hubstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// busyTimeoutMs is how long a connection waits on a locked database.
const busyTimeoutMs = 10000

// Errors.
var (
	ErrNotFound = errors.New("hubstore: not found")
	ErrConflict = errors.New("hubstore: conflict")
	ErrInvalid  = errors.New("hubstore: invalid")
)

// Meta keys.
const (
	MetaTeam         = "team"
	MetaGenesis      = "genesis"
	MetaEpoch        = "epoch"
	MetaRelayURL     = "relay_url"
	MetaJoinTokenEnv = "join_token_env"
	MetaCreatedAt    = "created_at"
)

// Store is the hub database.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Open opens (creating if needed, mode 0600) the database at path and applies
// pending migrations. The directory must exist (the hub creates it 0700).
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: empty database path", ErrInvalid)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("hubstore: %w", err)
	}
	_ = f.Close()
	_ = os.Chmod(path, 0o600)
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMs))
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Set("_txlock", "immediate")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("hubstore: open %s: %w", path, err)
	}
	s := &Store{db: db, now: time.Now}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	// The WAL and shm files inherit the process umask: tighten them too.
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Chmod(path+suffix, 0o600)
	}
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// SetClock replaces the clock (tests).
func (s *Store) SetClock(now func() time.Time) { s.now = now }

// migrations are applied in order; index i brings the schema to version i+1.
// Never edit an existing entry: append a new one.
var migrations = []string{
	`CREATE TABLE meta (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	CREATE TABLE rosters (
		version     INTEGER PRIMARY KEY,
		statement   TEXT    NOT NULL,
		body        BLOB    NOT NULL,
		received_at INTEGER NOT NULL
	);
	CREATE TABLE members_pending (
		host_key     TEXT PRIMARY KEY,
		user         TEXT    NOT NULL,
		display      TEXT    NOT NULL DEFAULT '',
		host_label   TEXT    NOT NULL DEFAULT '',
		platform     TEXT    NOT NULL DEFAULT '',
		role         TEXT    NOT NULL,
		invite_id    TEXT    NOT NULL DEFAULT '',
		requested_at INTEGER NOT NULL,
		bootstrap    INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE devices_pending (
		kid          TEXT PRIMARY KEY,
		user         TEXT    NOT NULL,
		pub          TEXT    NOT NULL,
		name         TEXT    NOT NULL DEFAULT '',
		hw           INTEGER NOT NULL DEFAULT 0,
		level        TEXT    NOT NULL DEFAULT '',
		host_key     TEXT    NOT NULL DEFAULT '',
		requested_at INTEGER NOT NULL
	);
	CREATE TABLE invites (
		id          TEXT PRIMARY KEY,
		code_sealed BLOB    NOT NULL,
		role        TEXT    NOT NULL,
		created_at  INTEGER NOT NULL,
		expires_at  INTEGER NOT NULL,
		failures    INTEGER NOT NULL DEFAULT 0,
		used        INTEGER NOT NULL DEFAULT 0,
		bootstrap   INTEGER NOT NULL DEFAULT 0
	);`,

	// v2 (AGED-US-0057): channel membership of agent sessions, the per-user
	// message queues (one row per recipient copy, kept until acked, then
	// until retention for reply_to mapping) and the post dedupe window.
	`CREATE TABLE joins (
		user      TEXT    NOT NULL,
		session   TEXT    NOT NULL,
		host_key  TEXT    NOT NULL DEFAULT '',
		channels  TEXT    NOT NULL,
		caps      TEXT    NOT NULL,
		delivery  TEXT    NOT NULL DEFAULT '',
		joined_at INTEGER NOT NULL,
		PRIMARY KEY (user, session)
	);
	CREATE TABLE msgs (
		seq        INTEGER PRIMARY KEY AUTOINCREMENT,
		gid        TEXT    NOT NULL DEFAULT '',
		src_gid    TEXT    NOT NULL,
		user       TEXT    NOT NULL,
		session    TEXT    NOT NULL DEFAULT '',
		host_key   TEXT    NOT NULL DEFAULT '',
		data       TEXT    NOT NULL,
		created_at INTEGER NOT NULL,
		acked      INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX msgs_queue ON msgs(user, acked, seq);
	CREATE INDEX msgs_gid ON msgs(gid);
	CREATE INDEX msgs_created ON msgs(created_at);
	CREATE TABLE posts (
		user       TEXT    NOT NULL,
		gid        TEXT    NOT NULL,
		result     TEXT    NOT NULL,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (user, gid)
	);
	CREATE INDEX posts_created ON posts(created_at);`,

	// v3 (AGED-US-0058): cross asks (asks.go). Signed statements are stored
	// as their wire JSON (fields + kid + sig) next to the texts they hash.
	`CREATE TABLE asks (
		id           TEXT    PRIMARY KEY,
		from_user    TEXT    NOT NULL,
		from_session TEXT    NOT NULL,
		gid          TEXT    NOT NULL,
		target       TEXT    NOT NULL,
		question     TEXT    NOT NULL,
		options      TEXT    NOT NULL DEFAULT '[]',
		task         TEXT    NOT NULL DEFAULT '',
		created      TEXT    NOT NULL,
		expires      TEXT    NOT NULL,
		qhash        TEXT    NOT NULL,
		reviewers    TEXT    NOT NULL DEFAULT '[]',
		state        TEXT    NOT NULL,
		visible      INTEGER NOT NULL DEFAULT 0,
		pre          TEXT    NOT NULL DEFAULT '',
		pre_text     TEXT    NOT NULL DEFAULT '',
		review       TEXT    NOT NULL DEFAULT '',
		review_text  TEXT    NOT NULL DEFAULT '',
		confirm      TEXT    NOT NULL DEFAULT '',
		confirm_text TEXT    NOT NULL DEFAULT '',
		created_at   INTEGER NOT NULL,
		updated_at   INTEGER NOT NULL,
		UNIQUE (from_user, gid)
	);
	CREATE INDEX asks_state ON asks(state, expires);
	CREATE INDEX asks_owner ON asks(from_user, created_at);
	CREATE INDEX asks_updated ON asks(updated_at);`,

	// v4 (AGED-US-0060): the team board feed (board.go), one row per
	// published session; the hub validates joins, this table only stores.
	`CREATE TABLE board_sessions (
		user       TEXT    NOT NULL,
		session    TEXT    NOT NULL,
		team       TEXT    NOT NULL DEFAULT '',
		status     TEXT    NOT NULL DEFAULT '',
		attention  TEXT    NOT NULL DEFAULT 'false',
		turn       INTEGER NOT NULL DEFAULT 0,
		tasks      TEXT    NOT NULL DEFAULT '[]',
		counts     TEXT    NOT NULL DEFAULT '{}',
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (user, session)
	);`,

	// v5 (AGED-US-0062): shared resource leases (leases.go). One row per
	// request (queued, then held, then ended); lease_tokens keeps the last
	// fencing token of every resource so a token is never handed out twice,
	// also across restarts and after the lease rows are purged.
	`CREATE TABLE leases (
		id           TEXT    PRIMARY KEY,
		resource     TEXT    NOT NULL,
		user         TEXT    NOT NULL,
		session      TEXT    NOT NULL,
		host_key     TEXT    NOT NULL DEFAULT '',
		mode         TEXT    NOT NULL,
		purpose      TEXT    NOT NULL DEFAULT '',
		duration_ms  INTEGER NOT NULL,
		grp          TEXT    NOT NULL DEFAULT '',
		state        TEXT    NOT NULL,
		token        INTEGER NOT NULL DEFAULT 0,
		ord          INTEGER NOT NULL DEFAULT 0,
		requested_at INTEGER NOT NULL,
		granted_at   INTEGER NOT NULL DEFAULT 0,
		expires_at   INTEGER NOT NULL DEFAULT 0,
		ended_at     INTEGER NOT NULL DEFAULT 0,
		asked_at     INTEGER NOT NULL DEFAULT 0,
		asked_by     TEXT    NOT NULL DEFAULT '',
		answer       TEXT    NOT NULL DEFAULT '',
		eta_at       INTEGER NOT NULL DEFAULT 0,
		escalated_at INTEGER NOT NULL DEFAULT 0
	);
	CREATE INDEX leases_state ON leases(state, ended_at);
	CREATE TABLE lease_tokens (
		resource TEXT    PRIMARY KEY,
		last     INTEGER NOT NULL
	);`,

	// v6 (AGED-US-0070): the group ledger (groups.go). One row per accepted
	// group statement: lseq (AUTOINCREMENT: never reused, also after a
	// purge), the signer's chain position (user, seq, hash = the next
	// statement's prev) and the statement wire JSON (fields + kid + sig).
	// joins.grp is the one group a session joined (design §18.7).
	`CREATE TABLE group_ledger (
		lseq        INTEGER PRIMARY KEY AUTOINCREMENT,
		user        TEXT    NOT NULL,
		seq         INTEGER NOT NULL,
		hash        TEXT    NOT NULL,
		statement   TEXT    NOT NULL,
		accepted_at INTEGER NOT NULL,
		UNIQUE (user, seq)
	);
	CREATE INDEX group_ledger_accepted ON group_ledger(user, accepted_at);
	ALTER TABLE joins ADD COLUMN grp TEXT NOT NULL DEFAULT '';`,
	// v7: leases.escalation = the cause of the last escalation (refused,
	// unanswered, eta_passed; '' = none), listed with escalated_at.
	`ALTER TABLE leases ADD COLUMN escalation TEXT NOT NULL DEFAULT '';`,
}

func (s *Store) migrate(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("hubstore: migrate: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    INTEGER PRIMARY KEY,
		applied_at INTEGER NOT NULL
	)`); err != nil {
		return fmt.Errorf("hubstore: migrate: %w", err)
	}
	var current int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("hubstore: migrate: %w", err)
	}
	if current > len(migrations) {
		return fmt.Errorf("hubstore: database schema version %d is newer than supported %d", current, len(migrations))
	}
	for v := current; v < len(migrations); v++ {
		if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
			return fmt.Errorf("hubstore: migration %d: %w", v+1, err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)`,
			v+1, s.now().UnixMilli()); err != nil {
			return fmt.Errorf("hubstore: migration %d: %w", v+1, err)
		}
	}
	return tx.Commit()
}

// SchemaVersion returns the applied schema version.
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	var v int
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&v)
	return v, err
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func tm(v int64) time.Time { return time.UnixMilli(v).UTC() }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---- meta ----

// Meta returns a meta value ("" when unset).
func (s *Store) Meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetMeta upserts a meta value.
func (s *Store) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// ---- rosters ----

// Roster is one stored roster version: the signed statement as JSON (fields +
// kid + sig) and the exact body bytes.
type Roster struct {
	Version    uint64
	Statement  []byte
	Body       []byte
	ReceivedAt time.Time
}

// Rosters returns every roster version after `after`, in order.
func (s *Store) Rosters(ctx context.Context, after uint64) ([]Roster, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT version, statement, body, received_at FROM rosters WHERE version > ? ORDER BY version`, int64(after))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Roster
	for rows.Next() {
		var r Roster
		var v, at int64
		var st string
		if err := rows.Scan(&v, &st, &r.Body, &at); err != nil {
			return nil, err
		}
		r.Version, r.Statement, r.ReceivedAt = uint64(v), []byte(st), tm(at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// HeadVersion returns the highest stored roster version (0 = none).
func (s *Store) HeadVersion(ctx context.Context) (uint64, error) {
	var v int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM rosters`).Scan(&v)
	return uint64(v), err
}

// AcceptRoster stores roster r, which must be the next version (head + 1), and
// in the same transaction removes the pending members whose host keys and the
// pending devices whose key ids it now lists. For version 1 it records the
// genesis hash in meta. ErrConflict = not the next version.
func (s *Store) AcceptRoster(ctx context.Context, r Roster, genesis string, dropHostKeys, dropKIDs []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var head int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(version), 0) FROM rosters`).Scan(&head); err != nil {
		return err
	}
	if r.Version != uint64(head)+1 {
		return fmt.Errorf("%w: roster version %d after %d", ErrConflict, r.Version, head)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO rosters(version, statement, body, received_at) VALUES (?, ?, ?, ?)`,
		int64(r.Version), string(r.Statement), r.Body, ms(s.now())); err != nil {
		return err
	}
	if r.Version == 1 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`, MetaGenesis, genesis); err != nil {
			return err
		}
	}
	for _, k := range dropHostKeys {
		if _, err := tx.ExecContext(ctx, `DELETE FROM members_pending WHERE host_key = ?`, k); err != nil {
			return err
		}
	}
	for _, k := range dropKIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM devices_pending WHERE kid = ?`, k); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---- pending members ----

// PendingMember is a daemon that redeemed an invite and waits for an
// admin-signed roster listing its host key.
type PendingMember struct {
	HostKey     string // B64 X25519
	User        string
	Display     string
	HostLabel   string
	Platform    string
	Role        string
	InviteID    string
	RequestedAt time.Time
	Bootstrap   bool
}

const memberCols = `host_key, user, display, host_label, platform, role, invite_id, requested_at, bootstrap`

func scanMember(r interface{ Scan(...any) error }) (PendingMember, error) {
	var m PendingMember
	var at int64
	var boot int
	if err := r.Scan(&m.HostKey, &m.User, &m.Display, &m.HostLabel, &m.Platform, &m.Role, &m.InviteID, &at, &boot); err != nil {
		return m, err
	}
	m.RequestedAt, m.Bootstrap = tm(at), boot != 0
	return m, nil
}

// PutPendingMember inserts or replaces the pending entry of a host key.
func (s *Store) PutPendingMember(ctx context.Context, m PendingMember) error {
	if m.RequestedAt.IsZero() {
		m.RequestedAt = s.now()
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO members_pending(`+memberCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(host_key) DO UPDATE SET user = excluded.user, display = excluded.display,
		host_label = excluded.host_label, platform = excluded.platform, role = excluded.role,
		invite_id = excluded.invite_id, requested_at = excluded.requested_at, bootstrap = excluded.bootstrap`,
		m.HostKey, m.User, m.Display, m.HostLabel, m.Platform, m.Role, m.InviteID, ms(m.RequestedAt), b2i(m.Bootstrap))
	return err
}

// PendingMember returns the pending entry of a host key (ErrNotFound).
func (s *Store) PendingMember(ctx context.Context, hostKey string) (PendingMember, error) {
	m, err := scanMember(s.db.QueryRowContext(ctx, `SELECT `+memberCols+` FROM members_pending WHERE host_key = ?`, hostKey))
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrNotFound
	}
	return m, err
}

// PendingMembers lists the pending members, oldest first.
func (s *Store) PendingMembers(ctx context.Context) ([]PendingMember, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+memberCols+` FROM members_pending ORDER BY requested_at, host_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingMember
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ---- pending devices ----

// PendingDevice is an app device key registered with device_add.
type PendingDevice struct {
	KID         string
	User        string
	Pub         string // B64 SPKI DER
	Name        string
	HW          bool
	Level       string
	HostKey     string // the daemon that registered it
	RequestedAt time.Time
}

const deviceCols = `kid, user, pub, name, hw, level, host_key, requested_at`

func scanDevice(r interface{ Scan(...any) error }) (PendingDevice, error) {
	var d PendingDevice
	var at int64
	var hw int
	if err := r.Scan(&d.KID, &d.User, &d.Pub, &d.Name, &hw, &d.Level, &d.HostKey, &at); err != nil {
		return d, err
	}
	d.HW, d.RequestedAt = hw != 0, tm(at)
	return d, nil
}

// PutPendingDevice inserts or updates a pending device. A key id already
// pending for another user is ErrConflict.
func (s *Store) PutPendingDevice(ctx context.Context, d PendingDevice) error {
	if d.RequestedAt.IsZero() {
		d.RequestedAt = s.now()
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var user string
	err = tx.QueryRowContext(ctx, `SELECT user FROM devices_pending WHERE kid = ?`, d.KID).Scan(&user)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case user != d.User:
		return fmt.Errorf("%w: device %s is pending for another user", ErrConflict, d.KID)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO devices_pending(`+deviceCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(kid) DO UPDATE SET name = excluded.name, hw = excluded.hw, level = excluded.level,
		host_key = excluded.host_key, requested_at = excluded.requested_at`,
		d.KID, d.User, d.Pub, d.Name, b2i(d.HW), d.Level, d.HostKey, ms(d.RequestedAt)); err != nil {
		return err
	}
	return tx.Commit()
}

// PendingDevices lists the pending devices, oldest first.
func (s *Store) PendingDevices(ctx context.Context) ([]PendingDevice, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+deviceCols+` FROM devices_pending ORDER BY requested_at, kid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingDevice
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// PendingCounts returns how many members and devices are pending.
func (s *Store) PendingCounts(ctx context.Context) (members, devices int, err error) {
	if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM members_pending`).Scan(&members); err != nil {
		return
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM devices_pending`).Scan(&devices)
	return
}

// ---- invites ----

// Invite is a one-time invite. CodeSealed is the code encrypted by the hub
// (the code is the Noise psk, so the hub must be able to recover it; the
// database alone does not reveal it).
type Invite struct {
	ID         string
	CodeSealed []byte
	Role       string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	Failures   int
	Used       bool
	Bootstrap  bool
}

// Live reports whether the invite may still be redeemed at now.
func (inv Invite) Live(now time.Time, burnAt int) bool {
	return !inv.Used && now.Before(inv.ExpiresAt) && inv.Failures < burnAt
}

const inviteCols = `id, code_sealed, role, created_at, expires_at, failures, used, bootstrap`

func scanInvite(r interface{ Scan(...any) error }) (Invite, error) {
	var inv Invite
	var c, e int64
	var used, boot int
	if err := r.Scan(&inv.ID, &inv.CodeSealed, &inv.Role, &c, &e, &inv.Failures, &used, &boot); err != nil {
		return inv, err
	}
	inv.CreatedAt, inv.ExpiresAt, inv.Used, inv.Bootstrap = tm(c), tm(e), used != 0, boot != 0
	return inv, nil
}

// AddInvite stores a new invite. Live invites beyond maxLive (oldest first)
// are deleted, and dead invites (used, expired or burnt) are purged.
func (s *Store) AddInvite(ctx context.Context, inv Invite, maxLive, burnAt int) error {
	now := s.now()
	if inv.CreatedAt.IsZero() {
		inv.CreatedAt = now
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM invites WHERE used = 1 OR expires_at <= ? OR failures >= ?`,
		ms(now), burnAt); err != nil {
		return err
	}
	if maxLive > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM invites WHERE id IN (
			SELECT id FROM invites ORDER BY created_at DESC, id LIMIT -1 OFFSET ?)`, maxLive-1); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO invites(`+inviteCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		inv.ID, inv.CodeSealed, inv.Role, ms(inv.CreatedAt), ms(inv.ExpiresAt), inv.Failures, b2i(inv.Used), b2i(inv.Bootstrap)); err != nil {
		return err
	}
	return tx.Commit()
}

// Invite returns an invite by id (ErrNotFound).
func (s *Store) Invite(ctx context.Context, id string) (Invite, error) {
	inv, err := scanInvite(s.db.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM invites WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return inv, ErrNotFound
	}
	return inv, err
}

// LiveInvites counts the invites that may still be redeemed.
func (s *Store) LiveInvites(ctx context.Context, burnAt int) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM invites WHERE used = 0 AND expires_at > ? AND failures < ?`,
		ms(s.now()), burnAt).Scan(&n)
	return n, err
}

// UseInvite marks a live invite used, atomically: a second redemption, an
// expired or a burnt invite is ErrConflict; an unknown id ErrNotFound.
func (s *Store) UseInvite(ctx context.Context, id string, burnAt int) (Invite, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Invite{}, err
	}
	defer func() { _ = tx.Rollback() }()
	inv, err := scanInvite(tx.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM invites WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return inv, ErrNotFound
	}
	if err != nil {
		return inv, err
	}
	if !inv.Live(s.now(), burnAt) {
		return inv, fmt.Errorf("%w: invite used, expired or burnt", ErrConflict)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE invites SET used = 1 WHERE id = ?`, id); err != nil {
		return inv, err
	}
	inv.Used = true
	return inv, tx.Commit()
}

// FailInvite counts a failed redemption and returns the new count.
func (s *Store) FailInvite(ctx context.Context, id string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE invites SET failures = failures + 1 WHERE id = ?`, id); err != nil {
		return 0, err
	}
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT failures FROM invites WHERE id = ?`, id).Scan(&n); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	return n, tx.Commit()
}
