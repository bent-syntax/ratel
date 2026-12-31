package glass

import "strings"

// Canvas is a picture in memory to draw on, for Pane.Put. Colours are 0xBBGGRR, as on Windows. What falls outside is not drawn.
type Canvas struct {
	W, H int
	Px   []byte
}

// NewCanvas makes a black one.
func NewCanvas(w, h int) *Canvas {
	c := &Canvas{w, h, make([]byte, 4*w*h)}
	c.Fill(0, 0, w, h, 0)
	return c
}

func (c *Canvas) dot(x, y, color, much int) {
	if x < 0 || y < 0 || x >= c.W || y >= c.H {
		return
	}
	p := c.Px[4*(y*c.W+x):][:4]
	for i := range 3 {
		p[i] = byte((int(p[i])*(255-much) + color>>(16-8*i)&255*much + 127) / 255)
	}
	p[3] = 255
}

// Fill gives a rectangle one colour.
func (c *Canvas) Fill(x, y, w, h, color int) {
	for b := max(y, 0); b < min(y+h, c.H); b++ {
		for a := max(x, 0); a < min(x+w, c.W); a++ {
			copy(c.Px[4*(b*c.W+a):], []byte{byte(color >> 16), byte(color >> 8), byte(color), 255})
		}
	}
}

// Frame draws the edge of a rectangle, so many points wide, with corners of a circle of size round. Only inside the rectangle of clip (x, y, w, h).
func (c *Canvas) Frame(x, y, w, h, wide, round, color int, clip []int) {
	in := func(a, b, x, y, w, h, r int) bool { // the point is in this rectangle with round corners
		if a < x || b < y || a >= x+w || b >= y+h {
			return false
		}
		dx, dy := max(x+r-a, a-(x+w-1-r), 0), max(y+r-b, b-(y+h-1-r), 0)
		return dx == 0 || dy == 0 || dx*dx+dy*dy <= r*r
	}
	r := round / 2
	for b := y; b < y+h; b++ {
		for a := x; a < x+w; a++ {
			if len(clip) == 4 && (a < clip[0] || b < clip[1] || a >= clip[0]+clip[2] || b >= clip[1]+clip[3]) {
				continue
			}
			if in(a, b, x, y, w, h, r) && !in(a, b, x+wide, y+wide, w-2*wide, h-2*wide, max(r-wide, 0)) {
				c.dot(a, b, color, 255)
			}
		}
	}
}

// Image puts a picture of w by h on it: red, green, blue.
func (c *Canvas) Image(rgb []byte, w, h, x, y int) {
	for b := range h {
		for a := range w {
			if p := 3 * (b*w + a); p+2 < len(rgb) && x+a >= 0 && y+b >= 0 && x+a < c.W && y+b < c.H {
				copy(c.Px[4*((y+b)*c.W+x+a):], []byte{rgb[p+2], rgb[p+1], rgb[p], 255})
			}
		}
	}
}

// Text writes in a rectangle: from the top left over as many lines as needed, or on one line in the middle.
func (c *Canvas) Text(f *Font, text string, x, y, w, h, color int, middle bool) {
	if f == nil || w < 1 || h < 1 {
		return
	}
	lines, tall := []string{text}, f.px*27/20
	if middle {
		x += (w - f.Width(text)) / 2
		y += (h - tall) / 2
	} else {
		lines = lines[:0]
		for _, part := range strings.Split(text, "\n") {
			line := ""
			for _, word := range strings.Fields(part) {
				if longer := strings.TrimSpace(line + " " + word); line == "" || f.Width(longer) <= w {
					line = longer
				} else {
					lines = append(lines, line)
					line = word
				}
			}
			lines = append(lines, line)
		}
	}
	for i, line := range lines {
		if !middle && i > 0 && (i+1)*tall > h+tall/3 {
			break
		}
		wide := f.Width(line) + 4
		for n, much := range f.Cover(line, wide, tall+4, 0, f.px*21/20) {
			if a := n % wide; much > 0 && (middle || a < w) {
				c.dot(x+a, y+i*tall+n/wide, color, int(much))
			}
		}
	}
}
