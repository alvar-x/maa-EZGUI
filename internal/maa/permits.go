package maa

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"os"
)

// PermitScanner holds one attempt's templates and the previous grid's samples.
type PermitScanner struct {
	tab      []sample
	items    map[string][]sample
	previous []uint8
}

type sample struct {
	x, y int
	color.RGBA
}

func loadTemplate(root *os.Root, name string) image.Image {
	f, err := root.Open("template/" + name + ".png")
	if err != nil {
		return nil
	}
	defer f.Close()
	const limit = 1 << 20
	cfg, err := png.DecodeConfig(io.LimitReader(f, limit))
	if err != nil || cfg.Width > 256 || cfg.Height > 256 {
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

// NewPermitScanner returns nil if there is no usable permit template or
// we cannot verify the selected All tab before sending swipes.
func NewPermitScanner(resourceDir string) *PermitScanner {
	root, err := os.OpenRoot(resourceDir)
	if err != nil {
		return nil
	}
	defer root.Close()
	tab := loadTemplate(root, "Depot/DepotAllTab")
	if tab == nil {
		return nil
	}
	s := &PermitScanner{items: make(map[string][]sample)}
	// The resource is the inactive tab. The selected tab has white lettering
	// on dark grey. Sample both foreground and background to reject flat areas.
	letters := 0
	for y := 1; y < tab.Bounds().Dy(); y += 3 {
		for x := 1; x < tab.Bounds().Dx(); x += 3 {
			v := color.GrayModel.Convert(tab.At(x, y)).(color.Gray).Y
			if v > 90 && v < 180 {
				continue
			}
			c := uint8(50)
			if v <= 90 {
				c = 240
			}
			point := sample{x, y, color.RGBA{c, c, c, 255}}
			s.tab = append(s.tab, point)
			if c == 240 { // Give the sparse lettering enough weight to reject a flat dark header.
				s.tab = append(s.tab, point)
				letters++
			}
		}
	}
	if letters < 10 || letters*10 < len(s.tab) || letters*3 > len(s.tab) {
		return nil
	}
	for _, id := range []string{"7003", "7004"} {
		icon := loadTemplate(root, "items/"+id)
		if icon == nil {
			continue
		}
		masked := ClearBlackBorder(icon)
		w, h := masked.Rect.Dx(), masked.Rect.Dy()
		var points []sample
		// DepotMatchData uses 1066x599. At 720p a 105px template spans
		// 126px. Skip the lower band covered by the quantity and its shadow.
		for y := 2; y < h*2/3; y += 4 {
			for x := 2; x < w; x += 4 {
				c := color.RGBA(masked.NRGBAAt(x, y))
				if c.A < 240 {
					continue
				}
				points = append(points, sample{
					int(math.Round(float64(x-w/2) * 1280 / 1066)),
					int(math.Round(float64(y-h/2) * 720 / 599)), c})
			}
		}
		if len(points) >= 100 {
			s.items[id] = points
		}
	}
	if len(s.items) == 0 {
		return nil
	}
	return s
}

// match searches for the minimum masked mean absolute RGB error. Partial
// sums can reject most locations without visiting the entire template.
func match(img *image.RGBA, points []sample, area image.Rectangle, step, limit int) (image.Point, bool) {
	best := limit * 3 * len(points)
	var pos image.Point
	found := false
	for y := area.Min.Y; y < area.Max.Y; y += step {
		for x := area.Min.X; x < area.Max.X; x += step {
			sum := 0
			for _, p := range points {
				c := img.RGBAAt(x+p.x, y+p.y)
				sum += diff(c.R, p.R) + diff(c.G, p.G) + diff(c.B, p.B)
				if sum >= best {
					break
				}
			}
			if sum < best {
				best, pos, found = sum, image.Pt(x, y), true
			}
		}
	}
	return pos, found
}

func diff(a, b uint8) int { return int(max(a, b) - min(a, b)) }

func (s *PermitScanner) unchanged(img *image.RGBA) bool {
	// Ignore the header, clocks and small animations between screenshots.
	var grid []uint8
	for y := 135; y < 630; y += 12 {
		for x := 60; x < 1230; x += 12 {
			grid = append(grid, img.RGBAAt(x, y).G)
		}
	}
	last := s.previous
	s.previous = grid
	if last == nil {
		return false
	}
	changed := 0
	for i, v := range grid {
		if diff(last[i], v) > 24 {
			changed++
		}
	}
	return changed*100 < len(grid)*3
}

// Scan returns the verified All tab width (zero for an unknown screen)
// and whether more pages are needed. The final page still has a width.
func (s *PermitScanner) Scan(f io.ReadSeeker, counts map[string]int) (int, bool) {
	src := decodeScreen(f)
	if src == nil {
		return 0, false
	}
	img, ok := src.(*image.RGBA)
	if !ok {
		img = image.NewRGBA(src.Bounds())
		draw.Draw(img, img.Bounds(), src, image.Point{}, draw.Src)
	}
	width := img.Bounds().Dx()
	scale := float64(width) / 1280
	// Normalize the search, but read thin digit strokes at native resolution.
	grid := img
	if width != 1280 {
		grid = image.NewRGBA(image.Rect(0, 0, 1280, 720))
		for y := range 720 {
			for x := range 1280 {
				grid.SetRGBA(x, y, img.RGBAAt(int(float64(x)*scale), int(float64(y)*scale)))
			}
		}
	}
	if _, ok := match(grid, s.tab, image.Rect(455, 16, 680, 34), 1, 36); !ok {
		return 0, false
	}
	if s.unchanged(grid) {
		return width, false
	}
	more := false
	for id, points := range s.items {
		if _, found := counts[id]; found {
			continue
		}
		// DepotBaseRect has a 190px row pitch. Horizontal scroll can stop
		// anywhere, so search the full width including the last column.
		for _, y := range []int{190, 380, 570} {
			p, found := match(grid, points, image.Rect(58, y-4, 1223, y+5), 2, 45)
			if !found {
				continue
			}
			p, found = match(grid, points, image.Rect(p.X-2, p.Y-2, p.X+3, p.Y+3), 1, 29)
			if !found {
				continue
			}
			if n, ok := permitQuantity(img, p.X, y, scale); ok {
				counts[id] = n
				break
			}
		}
		if _, found := counts[id]; !found {
			more = true
		}
	}
	return width, more
}
