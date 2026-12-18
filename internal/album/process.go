package album

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
)

// ThumbSize is the side of the square thumbnail in pixels: 4 per row on a
// phone is ~90 CSS px, so 360 stays sharp at 3x density.
const ThumbSize = 360

// maxPixels bounds the decoded size (a 40 MP phone photo is ~160 MB of RGBA);
// DecodeConfig reads the header only, so a decompression bomb is refused
// before any pixel memory is allocated.
const maxPixels = 40_000_000

const thumbQuality = 82

// Errors a caller maps to client answers.
var (
	ErrUnsupportedType = errors.New("album: unsupported image type")
	ErrBadImage        = errors.New("album: undecodable image")
)

// Processed is what an upload yields: the detected type, the original's
// pixel size and the ready thumbnail JPEG.
type Processed struct {
	ContentType string // "image/jpeg" or "image/png"
	Ext         string // "jpg" or "png"
	Width       int
	Height      int
	Thumb       []byte
}

// Process sniffs the type from the bytes (never from the client's claim),
// decodes, applies the EXIF orientation, crops the centre square and scales
// it to ThumbSize. The original bytes are stored untouched by the caller.
func Process(data []byte) (Processed, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return Processed{}, fmt.Errorf("%w: %v", ErrUnsupportedType, err)
	}
	out := Processed{Width: cfg.Width, Height: cfg.Height}
	switch format {
	case "jpeg":
		out.ContentType, out.Ext = "image/jpeg", "jpg"
	case "png":
		out.ContentType, out.Ext = "image/png", "png"
	default:
		return Processed{}, ErrUnsupportedType
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return Processed{}, fmt.Errorf("%w: %dx%d", ErrBadImage, cfg.Width, cfg.Height)
	}

	var img image.Image
	if format == "jpeg" {
		img, err = jpeg.Decode(bytes.NewReader(data))
	} else {
		img, err = png.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return Processed{}, fmt.Errorf("%w: %v", ErrBadImage, err)
	}

	orient := 1
	if format == "jpeg" {
		orient = exifOrientation(data)
	}
	// Browsers render the stored original upright from its EXIF tag, so the
	// reported size is the displayed one: swap for the 90° orientations.
	if orient >= 5 {
		out.Width, out.Height = out.Height, out.Width
	}

	thumb := scaleSquare(applyOrientation(img, orient), ThumbSize)
	// JPEG has no alpha: flatten a transparent PNG onto white, not black.
	flat := image.NewRGBA(thumb.Bounds())
	draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), thumb, image.Point{}, draw.Over)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, flat, &jpeg.Options{Quality: thumbQuality}); err != nil {
		return Processed{}, fmt.Errorf("album/Process: encode thumbnail: %w", err)
	}
	out.Thumb = buf.Bytes()
	return out, nil
}

// exifOrientation returns the EXIF orientation (1–8) of a JPEG, 1 when the
// tag is absent or the segment is malformed. Only the APP1 "Exif" TIFF
// header and IFD0 are read.
func exifOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	pos := 2
	for pos+4 <= len(data) {
		if data[pos] != 0xFF {
			return 1
		}
		marker := data[pos+1]
		if marker == 0xDA || marker == 0xD9 { // start of scan / end: no EXIF after this
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
		if segLen < 2 || pos+2+segLen > len(data) {
			return 1
		}
		if marker == 0xE1 && segLen >= 16 && string(data[pos+4:pos+10]) == "Exif\x00\x00" {
			return tiffOrientation(data[pos+10 : pos+2+segLen])
		}
		pos += 2 + segLen
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	ifd := int(order.Uint32(t[4:8]))
	if ifd < 8 || ifd+2 > len(t) {
		return 1
	}
	n := int(order.Uint16(t[ifd : ifd+2]))
	for i := 0; i < n; i++ {
		e := ifd + 2 + i*12
		if e+12 > len(t) {
			return 1
		}
		if order.Uint16(t[e:e+2]) == 0x0112 { // Orientation
			if v := int(order.Uint16(t[e+8 : e+10])); v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// orient_ returns img transformed so it displays upright for EXIF
// orientation o (1 = unchanged). Mapping per the EXIF spec: the destination
// pixel (x, y) is read from the source according to o.
func applyOrientation(img image.Image, o int) *image.RGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	if o == 1 {
		draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
		return dst
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2: // mirror horizontal
				dx, dy = w-1-x, y
			case 3: // rotate 180
				dx, dy = w-1-x, h-1-y
			case 4: // mirror vertical
				dx, dy = x, h-1-y
			case 5: // transpose
				dx, dy = y, x
			case 6: // rotate 90 CW
				dx, dy = h-1-y, x
			case 7: // transverse
				dx, dy = h-1-y, w-1-x
			case 8: // rotate 90 CCW
				dx, dy = y, w-1-x
			default:
				dx, dy = x, y
			}
			dst.Set(dx, dy, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

// scaleSquare crops the centre square of src and box-averages it down to
// size×size (a smaller source is kept at its own size, never upscaled).
func scaleSquare(src *image.RGBA, size int) *image.RGBA {
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	x0 := b.Min.X + (b.Dx()-side)/2
	y0 := b.Min.Y + (b.Dy()-side)/2
	out := min(size, side)
	dst := image.NewRGBA(image.Rect(0, 0, out, out))
	for dy := 0; dy < out; dy++ {
		sy0 := y0 + dy*side/out
		sy1 := max(y0+(dy+1)*side/out, sy0+1)
		for dx := 0; dx < out; dx++ {
			sx0 := x0 + dx*side/out
			sx1 := max(x0+(dx+1)*side/out, sx0+1)
			var r, g, bl, a, n uint32
			for sy := sy0; sy < sy1; sy++ {
				for sx := sx0; sx < sx1; sx++ {
					c := src.RGBAAt(sx, sy)
					r += uint32(c.R)
					g += uint32(c.G)
					bl += uint32(c.B)
					a += uint32(c.A)
					n++
				}
			}
			dst.SetRGBA(dx, dy, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), uint8(a / n)})
		}
	}
	return dst
}
