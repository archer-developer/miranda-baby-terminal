package httpserver

import (
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"github.com/archer-developer/miranda-baby-terminal/internal/album"
	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

// Album is the photo-album surface this package needs (album.Service in
// production). nil leaves the /api/photos routes unmounted.
type Album interface {
	Add(ctx context.Context, child, user string, data []byte) (album.Photo, error)
	List(ctx context.Context, child string) ([]album.Photo, error)
	Open(ctx context.Context, child, id string, thumb bool) (album.Photo, io.ReadCloser, error)
	Delete(ctx context.Context, child, id string) error
}

// WithAlbum mounts the /api/photos routes. maxUploadBytes bounds one photo.
func WithAlbum(a Album, maxUploadBytes int64) Option {
	return func(s *Server) { s.album, s.maxUpload = a, maxUploadBytes }
}

// multipartOverhead is the body allowance on top of the photo itself for
// the multipart framing and any extra small fields.
const multipartOverhead = 64 << 10

var photoIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (s *Server) registerAlbumRoutes(mux *http.ServeMux) {
	if s.album == nil {
		return
	}
	mux.HandleFunc("GET /api/photos", s.requireSession(s.handlePhotoList))
	mux.HandleFunc("POST /api/photos", s.requireSession(s.handlePhotoUpload))
	// The only way to read a photo's bytes: no direct file links, so access
	// is always decided here (and the storage can move to a NAS unseen).
	mux.HandleFunc("DELETE /api/photos/{id}", s.requireSession(s.handlePhotoDelete))
	mux.HandleFunc("GET /api/photos/{id}/thumb", s.requireSession(s.handlePhotoGet(true)))
	mux.HandleFunc("GET /api/photos/{id}/image", s.requireSession(s.handlePhotoGet(false)))
}

// albumChild resolves the child and requires that the signed-in user can see
// it (the same access probe as /api/session); on failure it has written the
// response. An unreadable child answers 404 like a missing photo does, so
// nothing reveals which children exist.
func (s *Server) albumChild(w http.ResponseWriter, r *http.Request) (config.ChildConfig, string, bool) {
	sess, _ := sessionFromCtx(r.Context())
	child, apiErr := s.resolveChild(r)
	if apiErr != nil {
		writeError(w, apiErr.status, apiErr.code, apiErr.message)
		return config.ChildConfig{}, "", false
	}
	cookie, _ := r.Cookie(sessionCookie)
	visible, err := s.visibleChildren(r.Context(), sess.User.Username, cookie.Value)
	if err != nil {
		writeCardError(w, err, false)
		return config.ChildConfig{}, "", false
	}
	if !slices.ContainsFunc(visible, func(c config.ChildConfig) bool { return c.ID == child.ID }) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "not found")
		return config.ChildConfig{}, "", false
	}
	return child, sess.User.Username, true
}

func (s *Server) handlePhotoList(w http.ResponseWriter, r *http.Request) {
	child, _, ok := s.albumChild(w, r)
	if !ok {
		return
	}
	photos, err := s.album.List(r.Context(), child.ID)
	if err != nil {
		s.logger.Error("httpserver: list photos", "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"photos": photos})
}

func (s *Server) handlePhotoUpload(w http.ResponseWriter, r *http.Request) {
	child, user, ok := s.albumChild(w, r)
	if !ok {
		return
	}

	// Streamed multipart: the photo is read straight into memory up to the
	// limit instead of letting ParseMultipartForm spool big files to /tmp.
	r.Body = http.MaxBytesReader(w, r.Body, s.maxUpload+multipartOverhead)
	data, status, code, cause := readPhotoPart(r, s.maxUpload)
	if code != "" {
		s.logger.Warn("album: upload rejected", "code", code, "cause", cause,
			"content_type", r.Header.Get("Content-Type"), "content_length", r.ContentLength)
		writeError(w, status, code, "photo upload rejected")
		return
	}

	photo, err := s.album.Add(r.Context(), child.ID, user, data)
	switch {
	case errors.Is(err, album.ErrUnsupportedType):
		writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_TYPE", "only JPEG and PNG photos are supported")
	case errors.Is(err, album.ErrBadImage):
		writeError(w, http.StatusUnprocessableEntity, "BAD_IMAGE", "the photo could not be read")
	case err != nil:
		s.logger.Error("httpserver: add photo", "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not save the photo")
	default:
		s.logger.Info("album: photo added", "child", child.ID, "user", user, "id", photo.ID, "bytes", photo.Size)
		writeJSON(w, http.StatusCreated, photo)
	}
}

// readPhotoPart returns the bytes of the multipart field "photo", or the
// HTTP status and error code to answer with plus a cause for the log.
func readPhotoPart(r *http.Request, limit int64) ([]byte, int, string, string) {
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, http.StatusBadRequest, "BAD_REQUEST", "not multipart: " + err.Error()
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			return nil, tooLargeOr(err, http.StatusBadRequest), bodyErrCode(err), "no photo part: " + err.Error()
		}
		if part.FormName() != "photo" {
			_ = part.Close()
			continue
		}
		return readLimited(part, limit)
	}
}

func readLimited(part *multipart.Part, limit int64) ([]byte, int, string, string) {
	data, err := io.ReadAll(io.LimitReader(part, limit+1))
	if err != nil {
		return nil, tooLargeOr(err, http.StatusBadRequest), bodyErrCode(err), "read part: " + err.Error()
	}
	if int64(len(data)) > limit {
		return nil, http.StatusRequestEntityTooLarge, "TOO_LARGE", "over the limit"
	}
	if len(data) == 0 {
		return nil, http.StatusBadRequest, "BAD_REQUEST", "empty photo part"
	}
	return data, 0, "", ""
}

func tooLargeOr(err error, fallback int) int {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return http.StatusRequestEntityTooLarge
	}
	return fallback
}

func bodyErrCode(err error) string {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		return "TOO_LARGE"
	}
	return "BAD_REQUEST"
}

func (s *Server) handlePhotoGet(thumb bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		child, _, ok := s.albumChild(w, r)
		if !ok {
			return
		}
		id := r.PathValue("id")
		if !photoIDPattern.MatchString(id) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "not found")
			return
		}
		photo, rc, err := s.album.Open(r.Context(), child.ID, id, thumb)
		if errors.Is(err, album.ErrNotFound) {
			writeError(w, http.StatusNotFound, "NOT_FOUND", "not found")
			return
		}
		if err != nil {
			s.logger.Error("httpserver: open photo", "id", id, "error", err)
			writeError(w, http.StatusInternalServerError, "INTERNAL", "internal error")
			return
		}
		defer func() { _ = rc.Close() }()

		h := w.Header()
		h.Set("Content-Type", photo.ContentType)
		h.Set("Content-Length", strconv.FormatInt(photo.Size, 10))
		// The id never changes what it points at, so the browser may keep it
		// for good; "private" keeps shared proxies out.
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
		h.Set("X-Content-Type-Options", "nosniff")
		_, _ = io.Copy(w, rc)
	}
}

// handlePhotoDelete removes a photo of a child the user can see — the same
// rule as upload (the card has no photo permission to consult).
func (s *Server) handlePhotoDelete(w http.ResponseWriter, r *http.Request) {
	child, user, ok := s.albumChild(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if !photoIDPattern.MatchString(id) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "not found")
		return
	}
	err := s.album.Delete(r.Context(), child.ID, id)
	switch {
	case errors.Is(err, album.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "not found")
	case err != nil:
		s.logger.Error("httpserver: delete photo", "id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not delete the photo")
	default:
		s.logger.Info("album: photo deleted", "child", child.ID, "user", user, "id", id)
		w.WriteHeader(http.StatusNoContent)
	}
}
