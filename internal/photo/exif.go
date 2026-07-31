package photo

import (
	"encoding/binary"
	"image"
	"image/draw"
)

// A phone records how it was held rather than rotating the pixels, so a photo
// taken in portrait decodes as a landscape image plus a note. Go's JPEG decoder
// ignores that note. Reading it here is the difference between a product photo
// that stands up and one that lies on its side.
//
// This reads exactly one tag out of the first APP1 segment. It is deliberately
// unambitious: anything unexpected returns 1, which means "already upright" and
// leaves the pixels alone. A malformed EXIF block must not be able to do
// anything worse than that, so every read is bounds-checked and there is no
// recursion into IFD pointers.
func exifOrientation(raw []byte) int {
	const upright = 1

	// JPEG: 0xFFD8, then segments of 0xFF, marker, 2-byte big-endian length.
	if len(raw) < 4 || raw[0] != 0xFF || raw[1] != 0xD8 {
		return upright
	}
	i := 2
	var app1 []byte
	for i+4 <= len(raw) {
		if raw[i] != 0xFF {
			return upright
		}
		marker := raw[i+1]
		// Standalone markers carry no payload.
		if marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			i += 2
			continue
		}
		// Start of scan: the entropy-coded data begins, EXIF cannot follow.
		if marker == 0xDA || marker == 0xD9 {
			return upright
		}
		size := int(binary.BigEndian.Uint16(raw[i+2 : i+4]))
		if size < 2 || i+2+size > len(raw) {
			return upright
		}
		if marker == 0xE1 {
			app1 = raw[i+4 : i+2+size]
			break
		}
		i += 2 + size
	}
	if len(app1) < 14 || string(app1[:6]) != "Exif\x00\x00" {
		return upright
	}

	tiff := app1[6:]
	if len(tiff) < 8 {
		return upright
	}
	var bo binary.ByteOrder
	switch {
	case tiff[0] == 'I' && tiff[1] == 'I':
		bo = binary.LittleEndian
	case tiff[0] == 'M' && tiff[1] == 'M':
		bo = binary.BigEndian
	default:
		return upright
	}
	if bo.Uint16(tiff[2:4]) != 42 {
		return upright
	}
	off := int(bo.Uint32(tiff[4:8]))
	// Compared as a remaining length rather than off+2, which wraps negative on
	// a 32-bit build for an offset near MaxInt32 and passes a check it should
	// fail.
	if off < 8 || off > len(tiff)-2 {
		return upright
	}
	count := int(bo.Uint16(tiff[off : off+2]))
	entries := tiff[off+2:]
	if count < 0 || count > len(entries)/12 {
		return upright
	}
	for e := 0; e < count; e++ {
		f := entries[e*12 : e*12+12]
		if bo.Uint16(f[0:2]) != 0x0112 { // Orientation
			continue
		}
		// Type 3 (SHORT), count 1: the value sits inline in the last 4 bytes.
		if bo.Uint16(f[2:4]) != 3 || bo.Uint32(f[4:8]) != 1 {
			return upright
		}
		v := int(bo.Uint16(f[8:10]))
		if v < 1 || v > 8 {
			return upright
		}
		return v
	}
	return upright
}

// applyOrientation rotates and flips pixels into the upright position the EXIF
// tag describes. The eight cases are the whole of the standard.
func applyOrientation(src image.Image, orientation int) image.Image {
	if orientation <= 1 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()

	// 5–8 involve a transpose, so the result swaps width and height.
	swap := orientation >= 5
	dw, dh := w, h
	if swap {
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(image.White), image.Point{}, draw.Src)

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var nx, ny int
			switch orientation {
			case 2: // mirrored
				nx, ny = w-1-x, y
			case 3: // 180°
				nx, ny = w-1-x, h-1-y
			case 4: // mirrored vertically
				nx, ny = x, h-1-y
			case 5: // transposed
				nx, ny = y, x
			case 6: // 90° clockwise
				nx, ny = h-1-y, x
			case 7: // transversed
				nx, ny = h-1-y, w-1-x
			case 8: // 90° anticlockwise
				nx, ny = y, w-1-x
			}
			dst.Set(nx, ny, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}
