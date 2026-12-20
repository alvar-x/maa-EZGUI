package maa

import (
	"image"
	"image/png"
	"io"
	"math"
	"math/bits"
)

const HUDArtifact = "hud_currencies.json"
const digitPitch = 20.2

// HUDConsistent applies the same check during capture and publication.
// DepotInfo may truncate or round to a tenth of a 万. Smaller counts and
// non-multiples of 1,000 are already precise.
func HUDConsistent(depot map[string]int, id string, value int) bool {
	if value < 0 || value > 999999999 {
		return false
	}
	approx, ok := depot[id]
	if !ok || value == approx {
		return true
	}
	return approx >= 10000 && approx%1000 == 0 && value >= 10000 &&
		value-approx >= -500 && value-approx < 1000
}

// ReadHUDCurrencies reads a Redroid screencap. Unsupported layouts, animations
// and ambiguous digits are ordinary misses, never a reason to fail Depot.
func ReadHUDCurrencies(f io.ReadSeeker) map[string]int {
	img := decodeScreen(f)
	if img == nil {
		return nil
	}
	return homeBar{img, float64(img.Bounds().Dx()) / 1280}.currencies()
}

func decodeScreen(f io.ReadSeeker) image.Image {
	const limit = 16 << 20
	cfg, err := png.DecodeConfig(io.LimitReader(f, limit))
	if err != nil || cfg.Width < 960 || cfg.Width > 3840 || math.Abs(float64(cfg.Height)*16-float64(cfg.Width)*9) > 16 {
		return nil
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil
	}
	img, err := png.Decode(io.LimitReader(f, limit))
	if err != nil {
		return nil
	}
	return img
}

type homeBar struct {
	img   image.Image
	scale float64
}

// On the 16:9 home screen the bar slopes up to the right and recedes
// towards the left. Measure in rectified pixels left of the rightmost +.
// There the CN font has a fixed advance, even as the icon positions move.
func (b homeBar) pixel(u, v float64) (int, int, int) {
	k := 1 / (1 + .00031*u)
	x, y := 1169-u*k, 43+(.093*u+v)*k
	r, g, blue, _ := b.img.At(int(math.Round(x*b.scale)), int(math.Round(y*b.scale))).RGBA()
	return int(r >> 8), int(g >> 8), int(blue >> 8)
}

func (b homeBar) plus(u float64) bool {
	// A white disc with a dark cross cut out of its centre.
	hits := 0
	for _, x := range []float64{-7, 7} {
		for _, y := range []float64{-7, 7} {
			r, g, blue := b.pixel(u+x, y)
			if min(r, g, blue) > 210 {
				hits++
			}
		}
	}
	r, g, blue := b.pixel(u, 0)
	return hits >= 3 && min(r, g, blue) < 200
}

func (b homeBar) iconScore(u float64, id string) int {
	hits := 0
	for x := -18; x <= 18; x += 2 {
		for y := -18; y <= 18; y += 2 {
			r, g, blue := b.pixel(u+float64(x), float64(y))
			switch id {
			case "4002":
				if r > 170 && g > 115 && r > blue+70 && g > blue+30 {
					hits++
				}
			case "4003":
				if r > 155 && r > g+60 && r > blue+40 {
					hits++
				}
			case "4001":
				if blue > 210 && g > 135 && r < 100 {
					hits++
				}
			}
		}
	}
	return hits
}

func (b homeBar) currencies() map[string]int {
	if !b.plus(0) {
		return nil
	}
	result := make(map[string]int)
	// Each span starts at a + (or the red icon for LMD). Its end is the
	// next icon. Require all three anchors before trusting any number.
	right := 0.0
	for _, span := range []struct {
		id          string
		gap, offset float64
		minimum     int
	}{
		{"4002", 59, 29.5, 95}, // Originite Prime
		{"4003", 57, 29.5, 90}, // Orundum
		{"4001", 96, 60, 185},  // LMD
	} {
		// A patch of background can outscore the icon. Try the longest
		// spans first so a readable suffix cannot displace a full number.
		// If the text is obscured, keep the strongest icon for the next field.
		best, n := 0, 0
		for i := 9; i >= 1; i-- {
			left := right + span.gap + float64(i)*digitPitch
			score := b.iconScore(left, span.id)
			if score < span.minimum || (span.id == "4002" && !b.plus(left+64)) {
				continue
			}
			if score > best {
				best, n = score, i
			}
			if value, ok := b.number(right+span.offset, i); ok {
				n = i
				result[span.id] = value
				break
			}
		}
		if n == 0 {
			return nil
		}
		// A false red anchor can move the LMD units into the middle of
		// its number. If there is a digit to the right, reject the prefix.
		if span.id == "4001" {
			if _, trailing := b.digit(right + span.offset - digitPitch); trailing {
				delete(result, span.id)
			}
		}
		right += span.gap + float64(n)*digitPitch
		if span.id == "4002" {
			right += 64
		}
	}
	return result
}

func (b homeBar) number(units float64, n int) (int, bool) {
	value := 0
	for i := n - 1; i >= 0; i-- {
		digit, ok := b.digit(units + digitPitch*float64(i))
		if !ok || digit == 0 && i == n-1 && n > 1 {
			return 0, false
		}
		value = value*10 + digit
	}
	return value, true
}

// Hand-drawn 9x13 silhouettes, one bit per cell, most significant bit left.
var hudDigits = expandGlyphs([10][13]uint16{
	{0x038, 0x06c, 0x0c6, 0x082, 0x183, 0x183, 0x183, 0x183, 0x183, 0x082, 0x0c6, 0x06c, 0x038}, // 0
	{0x018, 0x078, 0x038, 0x018, 0x018, 0x018, 0x018, 0x018, 0x018, 0x018, 0x018, 0x018, 0x07f}, // 1
	{0x07c, 0x0c6, 0x006, 0x002, 0x006, 0x006, 0x00c, 0x018, 0x030, 0x060, 0x0c0, 0x180, 0x1fe}, // 2
	{0x078, 0x08c, 0x006, 0x006, 0x006, 0x00c, 0x038, 0x00c, 0x006, 0x006, 0x006, 0x08c, 0x078}, // 3
	{0x00c, 0x01c, 0x03c, 0x02c, 0x06c, 0x04c, 0x08c, 0x18c, 0x18c, 0x1fe, 0x00c, 0x00c, 0x00c}, // 4
	{0x0fc, 0x0c0, 0x0c0, 0x0c0, 0x0c0, 0x0f8, 0x0cc, 0x006, 0x006, 0x006, 0x006, 0x08c, 0x078}, // 5
	{0x03e, 0x062, 0x040, 0x0c0, 0x0c0, 0x0dc, 0x0fc, 0x0c3, 0x0c3, 0x0c3, 0x0c3, 0x066, 0x03c}, // 6
	{0x0fe, 0x006, 0x004, 0x00c, 0x008, 0x018, 0x010, 0x030, 0x030, 0x020, 0x020, 0x020, 0x020}, // 7
	{0x07c, 0x0c6, 0x0c6, 0x0c6, 0x0c6, 0x06c, 0x038, 0x06c, 0x0c6, 0x183, 0x183, 0x0c6, 0x07c}, // 8
	{0x038, 0x044, 0x0c6, 0x082, 0x083, 0x083, 0x0c7, 0x07b, 0x002, 0x006, 0x006, 0x00c, 0x078}, // 9
})

type glyph struct {
	rows [26]uint32
	area int
}

// Each cell covers 2x2 samples on the rectified bar.
func expandGlyphs(masks [10][13]uint16) [10]glyph {
	var digits [10]glyph
	for d, mask := range masks {
		for y, row := range mask {
			var wide uint32
			for x := range 9 {
				if row&(1<<x) != 0 {
					wide |= 3 << (2 * x)
				}
			}
			digits[d].rows[2*y], digits[d].rows[2*y+1] = wide, wide
			digits[d].area += 2 * bits.OnesCount32(wide)
		}
	}
	return digits
}

// Match against the white strokes, allowing a small registration error.
// Reject a weak match or a close runner-up instead of guessing a digit.
func (b homeBar) digit(u float64) (int, bool) {
	var scores [10]float64
	for dx := -2; dx <= 2; dx++ {
		for dy := -2; dy <= 2; dy++ {
			var common [10]int
			count := 0
			for y := range 26 {
				var row uint32
				for x := range 18 {
					r, g, blue := b.pixel(u+float64(9-x+dx), float64(y-13+dy))
					if min(r, g, blue) > 215 {
						row |= 1 << (17 - x)
					}
				}
				count += bits.OnesCount32(row)
				for d := range hudDigits {
					common[d] += bits.OnesCount32(row & hudDigits[d].rows[y])
				}
			}
			// Dice overlap penalizes both missing strokes and extra highlights.
			for d := range hudDigits {
				total := count + hudDigits[d].area
				scores[d] = max(scores[d], float64(2*common[d])/float64(total))
			}
		}
	}
	best, second := 0.0, 0.0
	digit := 0
	for d, score := range scores {
		if score > best {
			best, second, digit = score, best, d
		} else if score > second {
			second = score
		}
	}
	return digit, best >= .65 && best-second >= .03
}
