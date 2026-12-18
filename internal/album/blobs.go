package album

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// ErrBlobNotFound is returned by Blobs.Open for a key that was never written.
var ErrBlobNotFound = errors.New("album: blob not found")

// Blobs is where photo bytes live. The terminal reads them back only through
// its own HTTPS controller, never by a direct link, so the backend can move
// from this local directory to a NAS (Synology API) without touching the
// HTTP API or the PWA. Implementations must be safe for concurrent use.
type Blobs interface {
	Put(ctx context.Context, key string, r io.Reader) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// blobKeyPattern is what Service generates ("<32 hex>.jpg", "<32 hex>.thumb.jpg",
// ".png"); FSBlobs refuses anything else so a key can never escape the directory.
var blobKeyPattern = regexp.MustCompile(`^[0-9a-f]{32}(\.thumb)?\.(jpg|png)$`)

// FSBlobs stores each blob as a file under Dir (data/photos by default).
type FSBlobs struct {
	dir string
}

// NewFSBlobs creates dir (0700) when missing.
func NewFSBlobs(dir string) (*FSBlobs, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("album/NewFSBlobs: create %s: %w", dir, err)
	}
	return &FSBlobs{dir: dir}, nil
}

func (b *FSBlobs) path(key string) (string, error) {
	if !blobKeyPattern.MatchString(key) {
		return "", fmt.Errorf("album/FSBlobs: invalid key %q", key)
	}
	return filepath.Join(b.dir, key), nil
}

// Put writes through a temporary file and renames it, so a crash or a
// dropped upload never leaves a half-written photo under its final name.
func (b *FSBlobs) Put(_ context.Context, key string, r io.Reader) error {
	path, err := b.path(key)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(b.dir, ".upload-*")
	if err != nil {
		return fmt.Errorf("album/FSBlobs.Put: temp file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }() // no-op after a successful rename
	if _, err := io.Copy(tmp, r); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("album/FSBlobs.Put: write %s: %w", key, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("album/FSBlobs.Put: close %s: %w", key, err)
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		return fmt.Errorf("album/FSBlobs.Put: chmod %s: %w", key, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("album/FSBlobs.Put: rename %s: %w", key, err)
	}
	return nil
}

func (b *FSBlobs) Open(_ context.Context, key string) (io.ReadCloser, error) {
	path, err := b.path(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrBlobNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("album/FSBlobs.Open: %w", err)
	}
	return f, nil
}

func (b *FSBlobs) Delete(_ context.Context, key string) error {
	path, err := b.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("album/FSBlobs.Delete: %w", err)
	}
	return nil
}
