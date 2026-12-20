package maa

import (
	"image"
	"image/draw"
)

// ClearBlackBorder masks only edge-connected black pixels in a copy of an item template.
func ClearBlackBorder(src image.Image) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(b)
	draw.Draw(dst, b, src, b.Min, draw.Src)
	var stack []image.Point
	visit := func(x, y int) {
		c := dst.NRGBAAt(x, y)
		if c.A == 0 || c.R|c.G|c.B != 0 {
			return
		}
		c.A = 0
		dst.SetNRGBA(x, y, c)
		stack = append(stack, image.Pt(x, y))
	}
	for x := b.Min.X; x < b.Max.X; x++ {
		visit(x, b.Min.Y)
		visit(x, b.Max.Y-1)
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		visit(b.Min.X, y)
		visit(b.Max.X-1, y)
	}
	for len(stack) > 0 {
		i := len(stack) - 1
		p := stack[i]
		stack = stack[:i]
		visit(p.X-1, p.Y)
		visit(p.X+1, p.Y)
		visit(p.X, p.Y-1)
		visit(p.X, p.Y+1)
	}
	return dst
}
