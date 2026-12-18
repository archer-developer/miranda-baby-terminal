// Package album is the child's photo album: the index in SQLite, the bytes
// behind the Blobs interface (a local directory today, a NAS later). The
// terminal's C3 principle — no baby data of its own — has this second
// documented exception next to the push subscriptions: the medical card has
// no place for photos.
package album

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"
)

// Service ties the index and the blob storage together.
type Service struct {
	store  *Store
	blobs  Blobs
	logger *slog.Logger
	now    func() time.Time
	// slots bounds concurrent Add calls: decoding a 12–40 MP photo takes
	// 50–200 MB, and two parents plus a multi-file pick must not add up to
	// an out-of-memory kill.
	slots chan struct{}
}

// NewService builds the album service.
func NewService(store *Store, blobs Blobs, logger *slog.Logger) *Service {
	return &Service{store: store, blobs: blobs, logger: logger, now: time.Now, slots: make(chan struct{}, 2)}
}

func originalKey(p Photo) string { return p.ID + "." + p.Ext }
func thumbKey(p Photo) string    { return p.ID + ".thumb.jpg" }

// Add validates and stores one uploaded image for child. The thumbnail and
// original are written first and the row last, so a listed photo always has
// both files; any failure removes what was already written.
func (s *Service) Add(ctx context.Context, child, user string, data []byte) (Photo, error) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return Photo{}, ctx.Err()
	}
	proc, err := Process(data)
	if err != nil {
		return Photo{}, err
	}
	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return Photo{}, fmt.Errorf("album/Add: id: %w", err)
	}
	p := Photo{
		ID:          hex.EncodeToString(idBytes[:]),
		Child:       child,
		UploadedBy:  user,
		ContentType: proc.ContentType,
		Ext:         proc.Ext,
		Size:        int64(len(data)),
		ThumbSize:   int64(len(proc.Thumb)),
		Width:       proc.Width,
		Height:      proc.Height,
		CreatedAt:   s.now().UTC(),
	}

	if err := s.blobs.Put(ctx, originalKey(p), bytes.NewReader(data)); err != nil {
		return Photo{}, fmt.Errorf("album/Add: store original: %w", err)
	}
	if err := s.blobs.Put(ctx, thumbKey(p), bytes.NewReader(proc.Thumb)); err != nil {
		s.cleanup(ctx, originalKey(p))
		return Photo{}, fmt.Errorf("album/Add: store thumbnail: %w", err)
	}
	if err := s.store.Insert(ctx, p); err != nil {
		s.cleanup(ctx, originalKey(p), thumbKey(p))
		return Photo{}, err
	}
	return p, nil
}

func (s *Service) cleanup(ctx context.Context, keys ...string) {
	// The request context may be the reason we are here; clean up regardless.
	ctx = context.WithoutCancel(ctx)
	for _, k := range keys {
		if err := s.blobs.Delete(ctx, k); err != nil {
			s.logger.Warn("album: rollback delete failed", "key", k, "error", err)
		}
	}
}

// List returns the child's photos, newest first.
func (s *Service) List(ctx context.Context, child string) ([]Photo, error) {
	return s.store.List(ctx, child)
}

// Open streams a photo's thumbnail or original. The returned Photo carries
// the content type; the thumbnail is always a JPEG.
func (s *Service) Open(ctx context.Context, child, id string, thumb bool) (Photo, io.ReadCloser, error) {
	p, err := s.store.Get(ctx, child, id)
	if err != nil {
		return Photo{}, nil, err
	}
	key := originalKey(p)
	if thumb {
		key = thumbKey(p)
		p.ContentType, p.Size = "image/jpeg", p.ThumbSize
	}
	rc, err := s.blobs.Open(ctx, key)
	if errors.Is(err, ErrBlobNotFound) {
		return Photo{}, nil, ErrNotFound
	}
	if err != nil {
		return Photo{}, nil, fmt.Errorf("album/Open: %w", err)
	}
	return p, rc, nil
}

// Delete removes a photo. The row goes first: a failed file removal then
// leaves an unlisted orphan (harmless, logged) instead of a listed photo
// whose bytes are gone.
func (s *Service) Delete(ctx context.Context, child, id string) error {
	p, err := s.store.Get(ctx, child, id)
	if err != nil {
		return err
	}
	if err := s.store.Delete(ctx, child, id); err != nil {
		return err
	}
	s.cleanup(ctx, originalKey(p), thumbKey(p))
	return nil
}
