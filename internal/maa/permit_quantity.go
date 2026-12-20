package maa

import (
	"image"
	"math"
)

// Tight 9x13 silhouettes for the depot's upright, tabular digits and 万.
// In contrast to the home bar, their baseline is horizontal.
var depotDigits = [11][13]uint16{
	{0x07c, 0x0c6, 0x0c6, 0x183, 0x183, 0x183, 0x183, 0x183, 0x183, 0x183, 0x0c6, 0x0c6, 0x07c},
	{0x038, 0x0f8, 0x018, 0x018, 0x018, 0x018, 0x018, 0x018, 0x018, 0x018, 0x018, 0x07c, 0x1ff},
	{0x07c, 0x0c6, 0x183, 0x003, 0x003, 0x006, 0x006, 0x00c, 0x018, 0x030, 0x060, 0x0c0, 0x1ff},
	{0x07c, 0x0c6, 0x006, 0x006, 0x006, 0x03c, 0x03c, 0x006, 0x003, 0x003, 0x006, 0x1ce, 0x07c},
	{0x01c, 0x01c, 0x03c, 0x02c, 0x06c, 0x04c, 0x0cc, 0x08c, 0x1ff, 0x1ff, 0x00c, 0x00c, 0x00c},
	{0x0fe, 0x0fe, 0x0c0, 0x0c0, 0x0c0, 0x0fc, 0x086, 0x003, 0x003, 0x003, 0x006, 0x0ce, 0x07c},
	{0x03c, 0x066, 0x0c0, 0x0c0, 0x180, 0x19c, 0x1e6, 0x1c3, 0x183, 0x183, 0x0c3, 0x066, 0x03c},
	{0x1ff, 0x1ff, 0x003, 0x006, 0x006, 0x00c, 0x00c, 0x018, 0x018, 0x018, 0x030, 0x030, 0x030},
	{0x07c, 0x0c6, 0x0c6, 0x0c6, 0x0c6, 0x06c, 0x038, 0x0cc, 0x186, 0x183, 0x183, 0x0c6, 0x07c},
	{0x078, 0x0cc, 0x186, 0x183, 0x183, 0x187, 0x0cf, 0x073, 0x003, 0x006, 0x006, 0x0cc, 0x078},
	{0x1ff, 0x060, 0x060, 0x060, 0x07e, 0x07e, 0x042, 0x042, 0x042, 0x0c2, 0x082, 0x182, 0x11c},
}

func depotWhite(img *image.RGBA, x, y int) bool {
	c := img.RGBAAt(x, y)
	return min(c.R, c.G, c.B) >= 155
}

func depotDigit(img *image.RGBA, r image.Rectangle) (int, bool) {
	var common, areas [11]int
	for y := range r.Dy() {
		for x := range r.Dx() {
			ink := depotWhite(img, r.Min.X+x, r.Min.Y+y)
			row := (2*y + 1) * 13 / (2 * r.Dy())
			col := (2*x + 1) * 9 / (2 * r.Dx())
			for d, mask := range depotDigits {
				stroke := mask[row]&(1<<(8-col)) != 0
				if stroke {
					areas[d]++
				}
				if ink {
					areas[d]++
				}
				if stroke && ink {
					common[d]++
				}
			}
		}
	}
	best, second, digit := 0., 0., 0
	for d := range depotDigits {
		if (d == 10) != (r.Dx()*5 > r.Dy()*4) {
			continue
		}
		score := float64(2*common[d]) / float64(areas[d])
		if score > best {
			second, best, digit = best, score, d
		} else if score > second {
			second = score
		}
	}
	return digit, best >= .60 && best-second >= .025
}

// Scan the white text right-to-left, stopping at the dark padding of the
// label. A decimal point is legal only before a fractional 万 suffix.
func permitQuantity(img *image.RGBA, cx, cy int, scale float64) (int, bool) {
	px := func(n int) int { return int(math.Round(float64(n) * scale)) }
	top, bottom := px(cy+28), px(cy+52)
	// The single-digit label has a minimum width and centers the digit.
	right := px(cx + 44)
	gap := px(15)
	value, place, digits := 0, 1, 0
	wan, decimal := false, 0
	for x := right; x >= px(cx-47); {
		r := image.Rect(x, top, x+1, bottom)
		r.Min.Y, r.Max.Y = bottom, top
		for ; x >= px(cx-47); x-- {
			ink := false
			for y := top; y < bottom; y++ {
				if depotWhite(img, x, y) {
					ink = true
					r.Min.Y = min(r.Min.Y, y)
					r.Max.Y = max(r.Max.Y, y+1)
				}
			}
			if !ink {
				break
			}
			r.Min.X = x
		}
		if r.Empty() {
			if right-x >= gap {
				break
			}
			x--
			continue
		}
		right = r.Min.X
		gap = px(6)
		if wan && decimal == 0 && digits > 0 && digits <= 2 && r.Dx() <= px(5) && r.Dy() <= px(5) && r.Min.Y >= px(cy+42) {
			decimal = place
			continue
		}
		if r.Dy() < px(13) || r.Dy() > px(22) || r.Dx() < px(7) || r.Dx() > px(22) {
			return 0, false
		}
		d, ok := depotDigit(img, r)
		if !ok {
			return 0, false
		}
		if d == 10 {
			if wan || digits != 0 {
				return 0, false
			}
			wan = true
			continue
		}
		digits++
		if digits > 4 {
			return 0, false
		}
		value += d * place
		place *= 10
	}
	if value < place/10 || digits == 0 || place == decimal {
		return 0, false
	}
	if wan {
		value = value * 10000 / max(1, decimal)
	}
	return value, value > 0
}
