package photo

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

func pngOf(w, h int, fill color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, fill)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func TestProcessProducesBothRenditions(t *testing.T) {
	in := pngOf(1600, 1200, color.RGBA{200, 40, 40, 255})
	got, err := Process(bytes.NewReader(in))
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if got.Width != FullSize {
		t.Errorf("full width = %d, want %d", got.Width, FullSize)
	}
	if got.Height != 675 { // 1200 * 900/1600
		t.Errorf("full height = %d, want 675", got.Height)
	}
	if len(got.Hash) != 16 {
		t.Errorf("hash = %q, want 16 hex chars", got.Hash)
	}
	// Whatever went in, JPEG comes out.
	for name, b := range map[string][]byte{"thumb": got.Thumb, "full": got.Full} {
		if _, err := jpeg.Decode(bytes.NewReader(b)); err != nil {
			t.Errorf("%s is not decodable JPEG: %v", name, err)
		}
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(got.Thumb))
	if err != nil {
		t.Fatalf("thumb config: %v", err)
	}
	if cfg.Width != ThumbSize {
		t.Errorf("thumb width = %d, want %d", cfg.Width, ThumbSize)
	}
	if got.Bytes() != len(got.Thumb)+len(got.Full) {
		t.Error("Bytes() does not add up")
	}
}

// The whole security argument rests on this: what we store is what we encoded,
// never what arrived.
func TestProcessDiscardsTheOriginalBytes(t *testing.T) {
	// A PNG carrying a text chunk. If the original survived, so would the marker.
	marker := "SECRETPAYLOAD-DO-NOT-STORE"
	img := image.NewRGBA(image.Rect(0, 0, 40, 40))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	// Splice a well-formed tEXt chunk in after the signature. It has to carry a
	// correct CRC, or the decoder rejects the file and the test proves nothing.
	raw := buf.Bytes()
	payload := append([]byte("Comment\x00"), marker...)
	chunk := make([]byte, 0, len(payload)+12)
	length := make([]byte, 4)
	binary.BigEndian.PutUint32(length, uint32(len(payload)))
	chunk = append(chunk, length...)
	typed := append([]byte("tEXt"), payload...)
	chunk = append(chunk, typed...)
	crc := make([]byte, 4)
	binary.BigEndian.PutUint32(crc, crc32.ChecksumIEEE(typed))
	chunk = append(chunk, crc...)

	// The IHDR chunk must come first, so splice after it (8 signature + 25 IHDR).
	const afterIHDR = 8 + 25
	spliced := append(append(append([]byte{}, raw[:afterIHDR]...), chunk...), raw[afterIHDR:]...)

	got, err := Process(bytes.NewReader(spliced))
	if err != nil {
		t.Fatalf("the spliced PNG should still decode: %v", err)
	}
	if !bytes.Contains(spliced, []byte(marker)) {
		t.Fatal("test is broken: the marker is not in the input")
	}
	for name, b := range map[string][]byte{"thumb": got.Thumb, "full": got.Full} {
		if bytes.Contains(b, []byte(marker)) {
			t.Errorf("%s still carries bytes from the upload", name)
		}
	}
}

func TestProcessRefusesNonImages(t *testing.T) {
	cases := map[string][]byte{
		"empty":      {},
		"text":       []byte("this is not an image, it is a sentence"),
		"html":       []byte("<html><script>alert(1)</script></html>"),
		"truncated":  pngOf(10, 10, color.White)[:20],
		"pdf-ish":    []byte("%PDF-1.4\n%����\n1 0 obj"),
		"zip-bomb-y": []byte("PK\x03\x04\x14\x00\x00\x00\x08\x00"),
	}
	for name, in := range cases {
		if _, err := Process(bytes.NewReader(in)); err == nil {
			t.Errorf("%s: accepted something that is not an image", name)
		}
	}
}

func TestProcessRefusesOversizedUpload(t *testing.T) {
	_, err := Process(bytes.NewReader(bytes.Repeat([]byte{0}, MaxUpload+1)))
	if err == nil {
		t.Fatal("accepted an upload past the cap")
	}
	if !strings.Contains(err.Error(), "exceeds") {
		t.Errorf("got %v, want a size error", err)
	}
}

// A few bytes of header can declare a gigantic image. Refusing on the header is
// what stops us allocating width*height*4 to find out.
func TestProcessRefusesDecompressionBomb(t *testing.T) {
	// A valid PNG header claiming 40000x40000 (1.6 billion pixels).
	var buf bytes.Buffer
	buf.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'})
	ihdr := make([]byte, 0, 25)
	length := make([]byte, 4)
	binary.BigEndian.PutUint32(length, 13)
	ihdr = append(ihdr, length...)
	ihdr = append(ihdr, []byte("IHDR")...)
	dim := make([]byte, 4)
	binary.BigEndian.PutUint32(dim, 40000)
	ihdr = append(ihdr, dim...)
	ihdr = append(ihdr, dim...)
	ihdr = append(ihdr, 8, 6, 0, 0, 0, 0, 0, 0, 0)
	buf.Write(ihdr)

	_, err := Process(bytes.NewReader(buf.Bytes()))
	if err == nil {
		t.Fatal("accepted a 1.6-gigapixel declaration")
	}
}

func TestScaleNeverUpscales(t *testing.T) {
	in := pngOf(64, 48, color.RGBA{10, 200, 10, 255})
	got, err := Process(bytes.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if got.Width != 64 || got.Height != 48 {
		t.Errorf("got %dx%d, want the original 64x48", got.Width, got.Height)
	}
}

func TestScalePreservesAspectRatio(t *testing.T) {
	for _, c := range []struct{ w, h, wantW, wantH int }{
		{1800, 900, 900, 450},
		{900, 1800, 450, 900},
		{1000, 1000, 900, 900},
	} {
		got, err := Process(bytes.NewReader(pngOf(c.w, c.h, color.Black)))
		if err != nil {
			t.Fatalf("%dx%d: %v", c.w, c.h, err)
		}
		if got.Width != c.wantW || got.Height != c.wantH {
			t.Errorf("%dx%d scaled to %dx%d, want %dx%d",
				c.w, c.h, got.Width, got.Height, c.wantW, c.wantH)
		}
	}
}

// Downscaling averages, so a flat colour must survive unchanged. If this drifts,
// the filter is reading pixels it should not.
func TestScaleKeepsFlatColour(t *testing.T) {
	got, err := Process(bytes.NewReader(pngOf(1200, 1200, color.RGBA{0, 128, 255, 255})))
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(got.Full))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA()
	// JPEG is lossy, so allow a little slack.
	near := func(got uint32, want int) bool { return abs(int(got>>8)-want) <= 4 }
	if !near(r, 0) || !near(g, 128) || !near(b, 255) {
		t.Errorf("centre pixel drifted: got %d,%d,%d want 0,128,255", r>>8, g>>8, b>>8)
	}
}

// Transparency has to land on something, because JPEG has no alpha.
func TestTransparencyFlattensToWhite(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 100))
	// Fully transparent everywhere.
	got, err := Process(bytes.NewReader(encodePNG(t, img)))
	if err != nil {
		t.Fatal(err)
	}
	out, err := jpeg.Decode(bytes.NewReader(got.Full))
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := out.At(50, 50).RGBA()
	if r>>8 < 250 || g>>8 < 250 || b>>8 < 250 {
		t.Errorf("transparent pixel became %d,%d,%d, want near white", r>>8, g>>8, b>>8)
	}
}

func TestSameImageGivesSameHash(t *testing.T) {
	in := pngOf(300, 200, color.RGBA{7, 7, 7, 255})
	a, err := Process(bytes.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Process(bytes.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if a.Hash != b.Hash {
		t.Errorf("hash is not stable: %q vs %q", a.Hash, b.Hash)
	}
	c, err := Process(bytes.NewReader(pngOf(300, 200, color.RGBA{8, 7, 7, 255})))
	if err != nil {
		t.Fatal(err)
	}
	if a.Hash == c.Hash {
		t.Error("different images share a hash; cache busting would fail")
	}
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// A phone photographed in portrait decodes landscape plus an orientation tag.
// Honouring it is what keeps product photos the right way up.
func TestExifOrientationRotates(t *testing.T) {
	// A 2x1 landscape JPEG tagged "rotate 90° clockwise" should come out 1x2.
	img := image.NewRGBA(image.Rect(0, 0, 120, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 120; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 2), 0, 0, 255})
		}
	}
	var body bytes.Buffer
	if err := jpeg.Encode(&body, img, nil); err != nil {
		t.Fatal(err)
	}
	tagged := withOrientation(t, body.Bytes(), 6)

	if got := exifOrientation(tagged); got != 6 {
		t.Fatalf("exifOrientation = %d, want 6", got)
	}
	out, err := Process(bytes.NewReader(tagged))
	if err != nil {
		t.Fatal(err)
	}
	if out.Width >= out.Height {
		t.Errorf("got %dx%d; a 90° rotation should make it taller than it is wide",
			out.Width, out.Height)
	}
}

func TestExifOrientationIsDefensive(t *testing.T) {
	// None of these should do anything but return "upright".
	cases := map[string][]byte{
		"empty":          {},
		"not jpeg":       []byte("hello"),
		"soi only":       {0xFF, 0xD8},
		"truncated app1": {0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x40, 'E', 'x'},
		"lying length":   {0xFF, 0xD8, 0xFF, 0xE1, 0xFF, 0xFF, 'E', 'x', 'i', 'f'},
		"bad byte order": append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x14},
			append([]byte("Exif\x00\x00"), []byte("XX\x00\x2a\x00\x00\x00\x08")...)...),
	}
	for name, in := range cases {
		if got := exifOrientation(in); got != 1 {
			t.Errorf("%s: got %d, want 1", name, got)
		}
	}
}

// withOrientation splices a minimal EXIF APP1 segment carrying one tag.
func withOrientation(t *testing.T, jpegBytes []byte, orientation uint16) []byte {
	t.Helper()
	var tiff bytes.Buffer
	tiff.WriteString("MM")                                // big endian
	binary.Write(&tiff, binary.BigEndian, uint16(42))     // magic
	binary.Write(&tiff, binary.BigEndian, uint32(8))      // IFD0 offset
	binary.Write(&tiff, binary.BigEndian, uint16(1))      // one entry
	binary.Write(&tiff, binary.BigEndian, uint16(0x0112)) // Orientation
	binary.Write(&tiff, binary.BigEndian, uint16(3))      // SHORT
	binary.Write(&tiff, binary.BigEndian, uint32(1))      // count
	binary.Write(&tiff, binary.BigEndian, orientation)    // value, inline
	binary.Write(&tiff, binary.BigEndian, uint16(0))      // padding
	binary.Write(&tiff, binary.BigEndian, uint32(0))      // next IFD

	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	seg := []byte{0xFF, 0xE1}
	size := make([]byte, 2)
	binary.BigEndian.PutUint16(size, uint16(len(payload)+2))
	seg = append(seg, size...)
	seg = append(seg, payload...)

	// After SOI, before everything else.
	return append(append(append([]byte{}, jpegBytes[:2]...), seg...), jpegBytes[2:]...)
}
