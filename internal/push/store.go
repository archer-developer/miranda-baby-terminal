// Package push is the terminal's Web Push side (spec rev 5): it stores each
// device's push subscription and turns the card's journal-change signals
// into "feeding started / sleep finished / diaper changed" notifications,
// whatever wrote the entry (PWA, Miranda by voice, the card itself).
//
// Subscriptions are device configuration, not baby data, so they get their
// own small SQLite file — the one storage exception to spec C3, which only
// forbids duplicating the medical card's records. Nothing about a journal
// entry is ever persisted here: the notifier derives the message from the
// live card state and forgets it.
package push

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver, registered as "sqlite"
)

// Subscription is one browser's push registration. Endpoint is the primary
// key: re-subscribing the same browser replaces the row. DeviceID is the
// PWA's own random id (also sent as X-Device-Id on writes) so the notifier
// can skip the device that made the change. Lang is the UI language the
// device was using at registration, used to localise the notification text.
type Subscription struct {
	Endpoint string
	P256dh   string
	Auth     string
	User     string
	DeviceID string
	Lang     string
}

// Store is the SQLite-backed subscription table.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS push_subscriptions (
	endpoint   TEXT PRIMARY KEY,
	p256dh     TEXT NOT NULL,
	auth       TEXT NOT NULL,
	user_name  TEXT NOT NULL,
	device_id  TEXT NOT NULL,
	lang       TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS push_subscriptions_user ON push_subscriptions(user_name);
`

// OpenStore opens (creating, with parent directories) the database at path
// and applies the schema. ":memory:" is accepted for tests.
func OpenStore(path string) (*Store, error) {
	dsn := path
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("push/OpenStore: create dir: %w", err)
		}
		dsn = "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("push/OpenStore: open %s: %w", path, err)
	}
	// One connection: an in-memory database is per-connection, and the
	// table is tiny, so serialising access costs nothing.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("push/OpenStore: apply schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

// Upsert registers or refreshes a subscription. The endpoint is owned by
// whoever registered it last: a shared device that logs in as another
// parent must not keep notifying the previous one.
func (s *Store) Upsert(ctx context.Context, sub Subscription) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO push_subscriptions (endpoint, p256dh, auth, user_name, device_id, lang, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(endpoint) DO UPDATE SET
	p256dh = excluded.p256dh, auth = excluded.auth, user_name = excluded.user_name,
	device_id = excluded.device_id, lang = excluded.lang, updated_at = excluded.updated_at`,
		sub.Endpoint, sub.P256dh, sub.Auth, sub.User, sub.DeviceID, sub.Lang, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("push/Upsert: %w", err)
	}
	return nil
}

// Delete removes a subscription. With a non-empty user only that user's row
// is removed, so one parent can never unsubscribe another's device.
func (s *Store) Delete(ctx context.Context, endpoint, user string) error {
	q, args := `DELETE FROM push_subscriptions WHERE endpoint = ?`, []any{endpoint}
	if user != "" {
		q += ` AND user_name = ?`
		args = append(args, user)
	}
	if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("push/Delete: %w", err)
	}
	return nil
}

// All returns every subscription. The table holds a handful of devices.
func (s *Store) All(ctx context.Context) ([]Subscription, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT endpoint, p256dh, auth, user_name, device_id, lang FROM push_subscriptions`)
	if err != nil {
		return nil, fmt.Errorf("push/All: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []Subscription
	for rows.Next() {
		var sub Subscription
		if err := rows.Scan(&sub.Endpoint, &sub.P256dh, &sub.Auth, &sub.User, &sub.DeviceID, &sub.Lang); err != nil {
			return nil, fmt.Errorf("push/All: scan: %w", err)
		}
		out = append(out, sub)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("push/All: %w", err)
	}
	return out, nil
}
