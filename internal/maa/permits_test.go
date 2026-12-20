package maa

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"maps"
	"os"
	"testing"
)

// Synthetic stand-ins with black borders, an enclosed black rectangle,
// a reversed tab and independently typeset numbers. No game assets.
const permitResources = "testdata/permits"

func permitFrame(t *testing.T, id string) *image.RGBA {
	t.Helper()
	f, err := os.Open(permitResources + "/" + id + ".png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	dst := image.NewRGBA(img.Bounds())
	draw.Draw(dst, dst.Bounds(), img, image.Point{}, draw.Src)
	return dst
}

func scanFrame(t *testing.T, s *PermitScanner, img image.Image, counts map[string]int) int {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	width, more := s.Scan(bytes.NewReader(buf.Bytes()), counts)
	if !more {
		return 0
	}
	return width
}

func TestPermitScanner(t *testing.T) {
	if NewPermitScanner(t.TempDir()) != nil {
		t.Fatal("missing resources")
	}
	s := NewPermitScanner(permitResources)
	if s == nil {
		t.Fatal("missing test templates")
	}
	counts := map[string]int{}
	single := permitFrame(t, "7003")
	ten := permitFrame(t, "7004")
	if w := scanFrame(t, s, single, counts); w != 1280 || !maps.Equal(counts, map[string]int{"7003": 105}) {
		t.Errorf("first page width=%d counts=%v", w, counts)
	}
	if w := scanFrame(t, s, ten, counts); w != 0 || !maps.Equal(counts, map[string]int{"7003": 105, "7004": 1}) {
		t.Errorf("second page width=%d counts=%v", w, counts)
	}
	// The last column is just inside the edge. Exercise both templates
	// on the same page at a larger resolution.
	draw.Draw(single, image.Rect(155, 490, 320, 650), ten, image.Pt(155, 490), draw.Src)
	large := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for y := range 1080 {
		for x := range 1920 {
			large.SetRGBA(x, y, single.RGBAAt(x*2/3, y*2/3))
		}
	}
	counts = map[string]int{}
	if w := scanFrame(t, NewPermitScanner(permitResources), large, counts); w != 0 || !maps.Equal(counts, map[string]int{"7003": 105, "7004": 1}) {
		t.Errorf("1080p width=%d counts=%v", w, counts)
	}
}

func TestPermitScannerMisses(t *testing.T) {
	s := NewPermitScanner(permitResources)
	counts := map[string]int{}
	if width, more := s.Scan(bytes.NewReader([]byte("not png")), counts); width != 0 || more {
		t.Fatal("invalid frame")
	}
	img := permitFrame(t, "7003")
	draw.Draw(img, image.Rect(1160, 405, 1279, 440), image.Black, image.Point{}, draw.Src)
	if scanFrame(t, s, img, counts) != 1280 || len(counts) > 0 {
		t.Fatal("missing digits", counts)
	}
	draw.Draw(img, image.Rect(0, 100, 1280, 640), image.White, image.Point{}, draw.Src)
	if scanFrame(t, s, img, counts) != 1280 || len(counts) > 0 {
		t.Fatal("empty depot", counts)
	}
	img = permitFrame(t, "7004")
	draw.Draw(img, image.Rect(0, 0, 1280, 90), image.NewUniform(color.Gray{50}), image.Point{}, draw.Src)
	if scanFrame(t, s, img, counts) != 0 || len(counts) > 0 {
		t.Fatal("navigated away", counts)
	}
}

func TestPermitQuantity(t *testing.T) {
	img := permitFrame(t, "7003")
	for i, want := range []int{1, 12, 105, 3278, 469, 10000, 25000, 0, 0, 0} {
		if n, ok := permitQuantity(img, i*120+64, 638, 1); n != want || ok != (want != 0) {
			t.Errorf("sample %d got %d, %v, want %d", i, n, ok, want)
		}
	}
}
