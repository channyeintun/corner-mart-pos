// Package photo turns whatever a phone or a laptop uploads into two small,
// predictable JPEGs.
//
// The security posture is the point of this package: nothing a client sends is
// ever stored or served back. An upload is decoded to pixels, scaled, and
// re-encoded, so what lands in the database is bytes this process wrote. That
// removes the whole class of problems that comes from serving attacker-supplied
// files — polyglots that are both a valid image and a valid script, EXIF blobs
// carrying payloads or the photographer's GPS coordinates, and anything that
// relies on a browser sniffing a type we did not intend.
package photo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"

	// Registered for their decoders. A format we cannot decode is a format we
	// refuse, which is the behaviour we want.
	_ "image/gif"
	_ "image/png"
)

const (
	// MaxUpload is the largest body we will read. A phone photo is 3–8 MB.
	MaxUpload = 12 << 20

	// MaxPixels caps decoded area. A file can declare enormous dimensions in a
	// few kilobytes of header — the classic decompression bomb — and decoding it
	// would allocate width*height*4 bytes before anything else runs. Checking
	// the header first means we never make that allocation.
	MaxPixels = 50_000_000 // e.g. 8000×6250

	// The two renditions. Thumb serves the register grid and list rows, where a
	// page shows dozens at once; full serves the product page.
	ThumbSize = 256
	FullSize  = 900

	quality = 82
)

// ErrUnsupported means the bytes did not decode as an image we handle.
var ErrUnsupported = errors.New("photo: not a JPEG, PNG, or GIF image")

// ErrTooLarge means the declared dimensions exceed what we will decode.
var ErrTooLarge = errors.New("photo: image dimensions are too large")

// Rendition is one processed image, ready to store.
type Rendition struct {
	Thumb  []byte // ~256px longest side
	Full   []byte // ~900px longest side
	Width  int    // of Full
	Height int    // of Full
	Hash   string // of Full; used as the cache key in image URLs
}

// Bytes is the total stored size.
func (r Rendition) Bytes() int { return len(r.Thumb) + len(r.Full) }

// Process reads an upload and produces both renditions.
func Process(r io.Reader) (Rendition, error) {
	raw, err := io.ReadAll(io.LimitReader(r, MaxUpload+1))
	if err != nil {
		return Rendition{}, fmt.Errorf("photo: read: %w", err)
	}
	if len(raw) > MaxUpload {
		return Rendition{}, fmt.Errorf("photo: upload exceeds %d MB", MaxUpload>>20)
	}
	if len(raw) == 0 {
		return Rendition{}, ErrUnsupported
	}

	// Header first, so a bomb is refused before it can be allocated.
	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return Rendition{}, ErrUnsupported
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return Rendition{}, ErrUnsupported
	}
	if cfg.Width*cfg.Height > MaxPixels {
		return Rendition{}, ErrTooLarge
	}

	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return Rendition{}, ErrUnsupported
	}

	// A phone writes the sensor's pixels and records how the handset was held.
	// Ignoring that is how a portrait photo ends up sideways on the shelf.
	src = applyOrientation(src, exifOrientation(raw))

	full := scale(src, FullSize)
	thumb := scale(full, ThumbSize)

	fullJPEG, err := encode(full)
	if err != nil {
		return Rendition{}, err
	}
	thumbJPEG, err := encode(thumb)
	if err != nil {
		return Rendition{}, err
	}

	sum := sha256.Sum256(fullJPEG)
	b := full.Bounds()
	return Rendition{
		Thumb:  thumbJPEG,
		Full:   fullJPEG,
		Width:  b.Dx(),
		Height: b.Dy(),
		Hash:   hex.EncodeToString(sum[:])[:16],
	}, nil
}

func encode(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, fmt.Errorf("photo: encode: %w", err)
	}
	return buf.Bytes(), nil
}

// scale reduces an image so its longest side is at most max, averaging every
// source pixel that falls inside each destination pixel.
//
// For reduction — the only direction this ever goes — averaging over the
// footprint is the correct filter: it reads every input pixel exactly once, so
// it cannot alias the way point sampling does on a busy label. Images already
// small enough are returned flattened but unscaled; upscaling a photo of a
// packet of crisps helps nobody.
func scale(src image.Image, max int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dw, dh := sw, sh
	if sw > max || sh > max {
		if sw >= sh {
			dw = max
			dh = (sh*max + sw/2) / sw
		} else {
			dh = max
			dw = (sw*max + sh/2) / sh
		}
	}
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}

	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	// JPEG has no alpha, so anything transparent has to land on something.
	// White matches the card the image sits on.
	draw.Draw(dst, dst.Bounds(), image.NewUniform(image.White), image.Point{}, draw.Src)
	if dw == sw && dh == sh {
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Over)
		return dst
	}

	for y := 0; y < dh; y++ {
		// The source rows this destination row covers.
		y0 := b.Min.Y + y*sh/dh
		y1 := b.Min.Y + (y+1)*sh/dh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < dw; x++ {
			x0 := b.Min.X + x*sw/dw
			x1 := b.Min.X + (x+1)*sw/dw
			if x1 <= x0 {
				x1 = x0 + 1
			}

			var rs, gs, bs uint64
			var n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					// RGBA() is alpha-premultiplied 16-bit. Compositing over
					// white in that space is just adding back the uncovered
					// part, which keeps this loop to three additions.
					r, g, bl, a := src.At(sx, sy).RGBA()
					rs += uint64(r) + uint64(0xffff-a)
					gs += uint64(g) + uint64(0xffff-a)
					bs += uint64(bl) + uint64(0xffff-a)
					n++
				}
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i+0] = uint8(rs / n >> 8)
			dst.Pix[i+1] = uint8(gs / n >> 8)
			dst.Pix[i+2] = uint8(bs / n >> 8)
			dst.Pix[i+3] = 0xff
		}
	}
	return dst
}
