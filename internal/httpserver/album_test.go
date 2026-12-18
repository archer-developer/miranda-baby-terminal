package httpserver

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-baby-terminal/internal/album"
	"github.com/archer-developer/miranda-baby-terminal/internal/config"
)

const testMaxUpload = 200 << 10

func newAlbumEnv(t *testing.T) *testEnv {
	t.Helper()
	store, err := album.OpenStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	blobs, err := album.NewFSBlobs(t.TempDir())
	require.NoError(t, err)
	svc := album.NewService(store, blobs, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return newTestEnvFull(t, albumChildren(), nil, nil, WithAlbum(svc, testMaxUpload))
}

// albumChildren: kid and sibling are readable, hidden answers USER_NOT_FOUND.
func albumChildren() []config.ChildConfig {
	return append(twoChildren(), config.ChildConfig{ID: "sibling", DisplayName: "Сестра", BirthDate: "2024-01-01", Timezone: "UTC"})
}

func photoJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 48))
	for i := range img.Pix {
		img.Pix[i] = 0xC0
	}
	img.Set(3, 3, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, nil))
	return buf.Bytes()
}

func upload(t *testing.T, h http.Handler, query, field string, data []byte, withCookie bool) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile(field, "IMG_1.jpg")
	require.NoError(t, err)
	_, _ = fw.Write(data)
	require.NoError(t, mw.Close())

	req := httptest.NewRequest(http.MethodPost, "/api/photos"+query, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if withCookie {
		req.AddCookie(authCookie())
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAlbum_RoutesAbsentWithoutAlbum(t *testing.T) {
	env := newTestEnv(t, kidChildren())
	rec := doJSON(t, env.handler, http.MethodGet, "/api/photos", "", authCookie())
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestAlbum_UploadListAndServe(t *testing.T) {
	env := newAlbumEnv(t)
	data := photoJPEG(t)

	rec := upload(t, env.handler, "?child=kid", "photo", data, true)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"contentType":"image/jpeg"`)
	assert.NotContains(t, rec.Body.String(), "alice", "the uploader is not exposed")

	rec = doJSON(t, env.handler, http.MethodGet, "/api/photos?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	var list struct {
		Photos []struct {
			ID     string `json:"id"`
			Size   int64  `json:"size"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"photos"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &list))
	require.Len(t, list.Photos, 1)
	assert.Equal(t, int64(len(data)), list.Photos[0].Size)
	assert.Equal(t, 64, list.Photos[0].Width)

	id := list.Photos[0].ID
	rec = doJSON(t, env.handler, http.MethodGet, "/api/photos/"+id+"/image?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, data, rec.Body.Bytes())
	assert.Equal(t, "image/jpeg", rec.Header().Get("Content-Type"))
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	assert.Contains(t, rec.Header().Get("Cache-Control"), "private")

	rec = doJSON(t, env.handler, http.MethodGet, "/api/photos/"+id+"/thumb?child=kid", "", authCookie())
	require.Equal(t, http.StatusOK, rec.Code)
	_, err := jpeg.Decode(rec.Body)
	assert.NoError(t, err, "the thumbnail is a JPEG")
}

func TestAlbum_NeedsSession(t *testing.T) {
	env := newAlbumEnv(t)
	assert.Equal(t, http.StatusUnauthorized, doJSON(t, env.handler, http.MethodGet, "/api/photos?child=kid", "").Code)
	assert.Equal(t, http.StatusUnauthorized, upload(t, env.handler, "?child=kid", "photo", photoJPEG(t), false).Code)
	assert.Equal(t, http.StatusUnauthorized, doJSON(t, env.handler, http.MethodGet, "/api/photos/"+"a"+"/thumb", "").Code)
}

func TestAlbum_UnreadableChildIsNotFound(t *testing.T) {
	env := newAlbumEnv(t)
	assert.Equal(t, http.StatusNotFound, upload(t, env.handler, "?child=hidden", "photo", photoJPEG(t), true).Code)
	assert.Equal(t, http.StatusNotFound, doJSON(t, env.handler, http.MethodGet, "/api/photos?child=hidden", "", authCookie()).Code)
}

func TestAlbum_PhotoOfAnotherChildIsNotFound(t *testing.T) {
	env := newAlbumEnv(t)
	rec := upload(t, env.handler, "?child=kid", "photo", photoJPEG(t), true)
	require.Equal(t, http.StatusCreated, rec.Code)
	var p struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))

	rec = doJSON(t, env.handler, http.MethodGet, "/api/photos/"+p.ID+"/image?child=sibling", "", authCookie())
	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestAlbum_BadIDsAreNotFound(t *testing.T) {
	env := newAlbumEnv(t)
	for _, id := range []string{"x", "..%2f..%2fetc%2fpasswd", "ABCDEF0123456789ABCDEF0123456789", "0123456789abcdef0123456789abcdef"} {
		rec := doJSON(t, env.handler, http.MethodGet, "/api/photos/"+id+"/image?child=kid", "", authCookie())
		assert.Equal(t, http.StatusNotFound, rec.Code, id)
	}
}

func TestAlbum_UploadRejections(t *testing.T) {
	env := newAlbumEnv(t)
	tests := []struct {
		name  string
		field string
		data  []byte
		want  int
		code  string
	}{
		{"not an image", "photo", []byte("hello, I am not a photo"), http.StatusUnsupportedMediaType, "UNSUPPORTED_TYPE"},
		{"too large", "photo", bytes.Repeat([]byte{0xFF}, testMaxUpload+1), http.StatusRequestEntityTooLarge, "TOO_LARGE"},
		{"wrong field", "file", photoJPEG(t), http.StatusBadRequest, "BAD_REQUEST"},
		{"empty photo", "photo", nil, http.StatusBadRequest, "BAD_REQUEST"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := upload(t, env.handler, "?child=kid", tt.field, tt.data, true)
			assert.Equal(t, tt.want, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), tt.code)
		})
	}

	rec := doJSON(t, env.handler, http.MethodGet, "/api/photos?child=kid", "", authCookie())
	assert.JSONEq(t, `{"photos":[]}`, rec.Body.String(), "nothing was stored by the rejected uploads")
}

func TestAlbum_UploadRequiresMultipart(t *testing.T) {
	env := newAlbumEnv(t)
	rec := doJSON(t, env.handler, http.MethodPost, "/api/photos?child=kid", `{}`, authCookie())
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAlbum_Delete(t *testing.T) {
	env := newAlbumEnv(t)
	rec := upload(t, env.handler, "?child=kid", "photo", photoJPEG(t), true)
	require.Equal(t, http.StatusCreated, rec.Code)
	var p struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &p))

	assert.Equal(t, http.StatusUnauthorized, doJSON(t, env.handler, http.MethodDelete, "/api/photos/"+p.ID+"?child=kid", "").Code)
	assert.Equal(t, http.StatusNotFound, doJSON(t, env.handler, http.MethodDelete, "/api/photos/"+p.ID+"?child=sibling", "", authCookie()).Code, "another child's album")
	assert.Equal(t, http.StatusNotFound, doJSON(t, env.handler, http.MethodDelete, "/api/photos/bad?child=kid", "", authCookie()).Code)

	rec = doJSON(t, env.handler, http.MethodDelete, "/api/photos/"+p.ID+"?child=kid", "", authCookie())
	require.Equal(t, http.StatusNoContent, rec.Code)

	assert.Equal(t, http.StatusNotFound, doJSON(t, env.handler, http.MethodGet, "/api/photos/"+p.ID+"/image?child=kid", "", authCookie()).Code)
	assert.Equal(t, http.StatusNotFound, doJSON(t, env.handler, http.MethodDelete, "/api/photos/"+p.ID+"?child=kid", "", authCookie()).Code, "second delete")
	rec = doJSON(t, env.handler, http.MethodGet, "/api/photos?child=kid", "", authCookie())
	assert.JSONEq(t, `{"photos":[]}`, rec.Body.String())
}
