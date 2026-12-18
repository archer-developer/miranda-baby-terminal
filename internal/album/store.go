package album

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver, registered as "sqlite"
)

// timeLayout is fixed-width (RFC3339Nano drops trailing zeros), so the text
// column sorts chronologically.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

// Photo is one album row. The bytes live in Blobs under the keys derived
// from ID and Ext; this table is the index (and stays the index after the
// move to a NAS).
type Photo struct {
	ID          string    `json:"id"`
	Child       string    `json:"-"`
	UploadedBy  string    `json:"-"`
	ContentType string    `json:"contentType"`
	Ext         string    `json:"-"`
	Size        int64     `json:"size"`
	ThumbSize   int64     `json:"thumbSize"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	CreatedAt   time.Time `json:"createdAt"`
}

// ErrNotFound is returned by Store.Get for an unknown id or another child's.
var ErrNotFound = errors.New("album: photo not found")

// Store is the SQLite-backed photo index.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS photos (
	id           TEXT PRIMARY KEY,
	child_id     TEXT NOT NULL,
	uploaded_by  TEXT NOT NULL,
	content_type TEXT NOT NULL,
	ext          TEXT NOT NULL,
	size_bytes   INTEGER NOT NULL,
	thumb_bytes  INTEGER NOT NULL,
	width        INTEGER NOT NULL,
	height       INTEGER NOT NULL,
	created_at   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS photos_child_created ON photos(child_id, created_at DESC);
`

// OpenStore opens (creating, with parent directories) the database at path
// and applies the schema. ":memory:" is accepted for tests.
func OpenStore(path string) (*Store, error) {
	dsn := path
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("album/OpenStore: create dir: %w", err)
		}
		dsn = "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("album/OpenStore: open %s: %w", path, err)
	}
	// One connection: an in-memory database is per-connection, and the
	// album is a few hundred rows written by two parents.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("album/OpenStore: apply schema: %w", err)
	}
	return &Store{db: db}, nil
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

// Insert records a stored photo.
func (s *Store) Insert(ctx context.Context, p Photo) error {
	_, err := s.db.ExecContext(ctx, `
INSERT INTO photos (id, child_id, uploaded_by, content_type, ext, size_bytes, thumb_bytes, width, height, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, p.Child, p.UploadedBy, p.ContentType, p.Ext, p.Size, p.ThumbSize, p.Width, p.Height,
		p.CreatedAt.UTC().Format(timeLayout))
	if err != nil {
		return fmt.Errorf("album/Insert: %w", err)
	}
	return nil
}

const columns = `id, child_id, uploaded_by, content_type, ext, size_bytes, thumb_bytes, width, height, created_at`

type scanner interface{ Scan(dest ...any) error }

func scan(row scanner) (Photo, error) {
	var p Photo
	var created string
	if err := row.Scan(&p.ID, &p.Child, &p.UploadedBy, &p.ContentType, &p.Ext, &p.Size, &p.ThumbSize, &p.Width, &p.Height, &created); err != nil {
		return Photo{}, err
	}
	t, err := time.Parse(timeLayout, created)
	if err != nil {
		return Photo{}, fmt.Errorf("parse created_at %q: %w", created, err)
	}
	p.CreatedAt = t
	return p, nil
}

// List returns a child's photos, newest first.
func (s *Store) List(ctx context.Context, child string) ([]Photo, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+columns+` FROM photos WHERE child_id = ? ORDER BY created_at DESC, id DESC`, child)
	if err != nil {
		return nil, fmt.Errorf("album/List: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []Photo{}
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("album/List: scan: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("album/List: %w", err)
	}
	return out, nil
}

// Get returns one photo of the given child; another child's id is
// indistinguishable from a missing one.
func (s *Store) Get(ctx context.Context, child, id string) (Photo, error) {
	p, err := scan(s.db.QueryRowContext(ctx,
		`SELECT `+columns+` FROM photos WHERE id = ? AND child_id = ?`, id, child))
	if errors.Is(err, sql.ErrNoRows) {
		return Photo{}, ErrNotFound
	}
	if err != nil {
		return Photo{}, fmt.Errorf("album/Get: %w", err)
	}
	return p, nil
}

// Delete removes one photo's row; another child's id deletes nothing and
// reports ErrNotFound.
func (s *Store) Delete(ctx context.Context, child, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM photos WHERE id = ? AND child_id = ?`, id, child)
	if err != nil {
		return fmt.Errorf("album/Delete: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
