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

// home_bar.png is a synthetic 720p frame with individually stroked digits,
// geometric stand-ins for the three icons, and no game or account data.
func TestHomeBar(t *testing.T) {
	raw, err := os.ReadFile("testdata/home_bar.png")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"4001": 1237654, "4003": 93021, "4002": 78}
	if got := ReadHUDCurrencies(bytes.NewReader(raw)); !maps.Equal(got, want) {
		t.Fatal(got)
	}
	src, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	read := func(img image.Image) map[string]int {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		return ReadHUDCurrencies(bytes.NewReader(buf.Bytes()))
	}
	large := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for y := range 210 {
		for x := range 1920 {
			large.Set(x, y, src.At(x*2/3, y*2/3))
		}
	}
	if got := read(large); !maps.Equal(got, want) {
		t.Errorf("1080p = %v", got)
	}
	// Obscure part of the middle number without changing either neighbour.
	draw.Draw(large, image.Rect(1410, 60, 1460, 128), image.Black, image.Point{}, draw.Src)
	delete(want, "4003")
	if got := read(large); !maps.Equal(got, want) {
		t.Errorf("missing digit = %v", got)
	}
	// The same white digits and buttons, but without the blue LMD anchor.
	draw.Draw(large, image.Rect(980, 75, 1080, 195), image.Black, image.Point{}, draw.Src)
	if got := read(large); len(got) > 0 {
		t.Errorf("not home = %v", got)
	}
}

func TestHomeBarRejectsInvalidFrames(t *testing.T) {
	for _, size := range []image.Point{{1280, 720}, {1280, 800}, {128, 72}, {4096, 2304}} {
		var buf bytes.Buffer
		img := image.NewGray(image.Rectangle{Max: size})
		img.Set(1, 1, color.White)
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if got := ReadHUDCurrencies(bytes.NewReader(buf.Bytes())); len(got) > 0 {
			t.Errorf("%v = %v", size, got)
		}
	}
	for _, bad := range []string{"", "not a PNG", "\x89PNG\r\n\x1a\n"} {
		if got := ReadHUDCurrencies(bytes.NewReader([]byte(bad))); len(got) > 0 {
			t.Fatal(got)
		}
	}
}

// home_long.png uses home_bar.png's synthetic icons with the three
// numbers typeset from the glyph masks at the same pitch.
func TestHomeBarLongCounts(t *testing.T) {
	f, err := os.Open("testdata/home_long.png")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(src.Bounds())
	draw.Draw(img, img.Bounds(), src, image.Point{}, draw.Src)
	want := map[string]int{"4001": 1152619, "4002": 37, "4003": 18960}
	check := func(name string) {
		t.Helper()
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		if got := ReadHUDCurrencies(bytes.NewReader(buf.Bytes())); !maps.Equal(got, want) {
			t.Errorf("%s = %v", name, got)
		}
	}
	check("plain")
	for _, dx := range []int{-2, 2} {
		draw.Draw(img, img.Bounds(), src, image.Pt(dx, 0), draw.Src)
		check("horizontal drift")
	}
	draw.Draw(img, img.Bounds(), src, image.Point{}, draw.Src)
	// A red patch two digits left of the Orundum icon used to steal
	// its anchor, losing Orundum and the last two digits of LMD.
	draw.Draw(img, image.Rect(833, 54, 859, 93), image.NewUniform(color.RGBA{220, 40, 40, 255}), image.Point{}, draw.Src)
	check("red background")
	// If the Orundum text is also damaged, the false red anchor must
	// not turn a prefix of the LMD value into a confident reading.
	draw.Draw(img, image.Rect(942, 47, 979, 95), image.Black, image.Point{}, draw.Src)
	delete(want, "4003")
	delete(want, "4001")
	check("ambiguous red icon")
}
