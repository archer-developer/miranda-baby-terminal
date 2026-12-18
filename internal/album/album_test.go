package album

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testImage is w×h, left half red, right half blue — orientation is visible.
func testImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{255, 0, 0, 255}
			if x >= w/2 {
				c = color.RGBA{0, 0, 255, 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func jpegBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}))
	return buf.Bytes()
}

// withOrientation splices a minimal big-endian EXIF APP1 segment carrying
// the given orientation right after the JPEG SOI.
func withOrientation(data []byte, orient uint16) []byte {
	tiff := []byte{'M', 'M', 0, 42, 0, 0, 0, 8, 0, 1}
	entry := make([]byte, 12)
	binary.BigEndian.PutUint16(entry[0:], 0x0112)
	binary.BigEndian.PutUint16(entry[2:], 3) // SHORT
	binary.BigEndian.PutUint32(entry[4:], 1)
	binary.BigEndian.PutUint16(entry[8:], orient)
	tiff = append(tiff, entry...)
	tiff = append(tiff, 0, 0, 0, 0) // next IFD

	payload := append([]byte("Exif\x00\x00"), tiff...)
	seg := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(seg[2:], uint16(len(payload)+2))
	seg = append(seg, payload...)
	return append(append(append([]byte{}, data[:2]...), seg...), data[2:]...)
}

func decodeThumb(t *testing.T, p Processed) image.Image {
	t.Helper()
	img, err := jpeg.Decode(bytes.NewReader(p.Thumb))
	require.NoError(t, err)
	return img
}

func TestProcess_ThumbIsCenterSquare(t *testing.T) {
	p, err := Process(jpegBytes(t, testImage(800, 400)))
	require.NoError(t, err)

	assert.Equal(t, "image/jpeg", p.ContentType)
	assert.Equal(t, "jpg", p.Ext)
	assert.Equal(t, 800, p.Width)
	assert.Equal(t, 400, p.Height)
	b := decodeThumb(t, p).Bounds()
	assert.Equal(t, ThumbSize, b.Dx())
	assert.Equal(t, ThumbSize, b.Dy())
}

func TestProcess_SmallImageIsNotUpscaled(t *testing.T) {
	p, err := Process(jpegBytes(t, testImage(100, 60)))
	require.NoError(t, err)
	assert.Equal(t, 60, decodeThumb(t, p).Bounds().Dx())
}

func TestProcess_PNG(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, testImage(40, 40)))
	p, err := Process(buf.Bytes())
	require.NoError(t, err)
	assert.Equal(t, "image/png", p.ContentType)
	assert.Equal(t, "png", p.Ext)
}

func TestProcess_ExifRotatesAndSwapsSize(t *testing.T) {
	// Orientation 6 = rotate 90° CW: the stored 80×40 image shows as 40×80,
	// and its left (red) half ends up on top.
	data := withOrientation(jpegBytes(t, testImage(80, 40)), 6)
	p, err := Process(data)
	require.NoError(t, err)

	assert.Equal(t, 40, p.Width)
	assert.Equal(t, 80, p.Height)
	thumb := decodeThumb(t, p)
	top := color.RGBAModel.Convert(thumb.At(20, 5)).(color.RGBA)
	bottom := color.RGBAModel.Convert(thumb.At(20, 35)).(color.RGBA)
	assert.Greater(t, top.R, uint8(200), "red half on top after rotation")
	assert.Greater(t, bottom.B, uint8(200), "blue half at the bottom")
}

func TestProcess_Rejections(t *testing.T) {
	huge := new(bytes.Buffer)
	require.NoError(t, png.Encode(huge, image.NewGray(image.Rect(0, 0, 8000, 8000)))) // 64 MP

	whole := jpegBytes(t, testImage(200, 200))
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"not an image", []byte("%PDF-1.4 hello"), ErrUnsupportedType},
		{"empty", nil, ErrUnsupportedType},
		{"truncated jpeg", whole[:len(whole)/2], ErrBadImage},
		{"too many pixels", huge.Bytes(), ErrBadImage},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Process(tt.data)
			assert.ErrorIs(t, err, tt.want)
		})
	}
}

func TestFSBlobs_RoundTripAndKeyValidation(t *testing.T) {
	b, err := NewFSBlobs(t.TempDir() + "/photos")
	require.NoError(t, err)
	ctx := context.Background()
	key := strings.Repeat("a", 32) + ".jpg"

	require.NoError(t, b.Put(ctx, key, strings.NewReader("bytes")))
	rc, err := b.Open(ctx, key)
	require.NoError(t, err)
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	assert.Equal(t, "bytes", string(got))

	require.NoError(t, b.Delete(ctx, key))
	_, err = b.Open(ctx, key)
	assert.ErrorIs(t, err, ErrBlobNotFound)

	for _, bad := range []string{"../etc/passwd", "x.jpg", strings.Repeat("a", 32) + ".gif", "/abs.jpg"} {
		assert.Error(t, b.Put(ctx, bad, strings.NewReader("x")), bad)
	}
}

func newTestService(t *testing.T) (*Service, *FSBlobs) {
	t.Helper()
	store, err := OpenStore(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	blobs, err := NewFSBlobs(t.TempDir())
	require.NoError(t, err)
	return NewService(store, blobs, slog.New(slog.NewTextHandler(io.Discard, nil))), blobs
}

func TestService_AddListOpen(t *testing.T) {
	svc, _ := newTestService(t)
	ctx := context.Background()
	data := jpegBytes(t, testImage(120, 90))

	p, err := svc.Add(ctx, "kid", "alice", data)
	require.NoError(t, err)
	assert.Equal(t, int64(len(data)), p.Size)
	assert.Greater(t, p.ThumbSize, int64(0))

	list, err := svc.List(ctx, "kid")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, p.ID, list[0].ID)
	assert.Equal(t, 120, list[0].Width)

	got, rc, err := svc.Open(ctx, "kid", p.ID, false)
	require.NoError(t, err)
	body, _ := io.ReadAll(rc)
	_ = rc.Close()
	assert.Equal(t, "image/jpeg", got.ContentType)
	assert.Equal(t, data, body, "the original is stored byte for byte")

	got, rc, err = svc.Open(ctx, "kid", p.ID, true)
	require.NoError(t, err)
	_ = rc.Close()
	assert.Equal(t, p.ThumbSize, got.Size)
}

func TestService_OtherChildSeesNothing(t *testing.T) {
	svc, _ := newTestService(t)
	ctx := context.Background()
	p, err := svc.Add(ctx, "kid", "alice", jpegBytes(t, testImage(50, 50)))
	require.NoError(t, err)

	list, err := svc.List(ctx, "other")
	require.NoError(t, err)
	assert.Empty(t, list)
	_, _, err = svc.Open(ctx, "other", p.ID, false)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestService_AddRejectsGarbageWithoutWriting(t *testing.T) {
	svc, _ := newTestService(t)
	_, err := svc.Add(context.Background(), "kid", "alice", []byte("not an image"))
	assert.ErrorIs(t, err, ErrUnsupportedType)
	list, _ := svc.List(context.Background(), "kid")
	assert.Empty(t, list)
}

func TestService_ListNewestFirst(t *testing.T) {
	svc, _ := newTestService(t)
	ctx := context.Background()
	first, err := svc.Add(ctx, "kid", "alice", jpegBytes(t, testImage(20, 20)))
	require.NoError(t, err)
	svc.now = func() time.Time { return first.CreatedAt.Add(1e9) }
	second, err := svc.Add(ctx, "kid", "alice", jpegBytes(t, testImage(20, 20)))
	require.NoError(t, err)

	list, err := svc.List(ctx, "kid")
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, second.ID, list[0].ID)
}

func TestService_DeleteRemovesRowAndFiles(t *testing.T) {
	svc, blobs := newTestService(t)
	ctx := context.Background()
	p, err := svc.Add(ctx, "kid", "alice", jpegBytes(t, testImage(30, 30)))
	require.NoError(t, err)

	assert.ErrorIs(t, svc.Delete(ctx, "other", p.ID), ErrNotFound, "another child's photo stays")
	require.NoError(t, svc.Delete(ctx, "kid", p.ID))

	list, _ := svc.List(ctx, "kid")
	assert.Empty(t, list)
	_, err = blobs.Open(ctx, originalKey(p))
	assert.ErrorIs(t, err, ErrBlobNotFound)
	_, err = blobs.Open(ctx, thumbKey(p))
	assert.ErrorIs(t, err, ErrBlobNotFound)
}

func TestProcess_ExifAfterOtherSegments(t *testing.T) {
	// Phone JPEGs put JFIF/MPF/ICC segments around the Exif one: the
	// orientation must still be found after an unrelated APP0 segment.
	base := jpegBytes(t, testImage(80, 40))
	app0 := []byte{0xFF, 0xE0, 0, 16, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0}
	data := append(append(append([]byte{}, base[:2]...), app0...), withOrientation(base, 6)[2:]...)

	p, err := Process(data)
	require.NoError(t, err)
	assert.Equal(t, 40, p.Width, "rotated: width and height swap")
}
