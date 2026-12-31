package camera

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif" // Load also reads it
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Picture is one picture: W times H points of 3 bytes, red, green and blue, row by row from the top.
// Its methods give a new picture and leave this one as it is.
type Picture struct {
	W, H int
	Pix  []byte
}

const most = 100_000_000 // points in a picture, so that a strange file or size does not take all memory

// Load reads an image file: jpg, png or gif.
func Load(file string) (*Picture, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("there is no file %q that I can read", file)
	}
	p, err := Decode(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return p, nil
}

// Decode makes a picture of the bytes of a jpg, png or gif file.
func Decode(b []byte) (*Picture, error) {
	size, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, errors.New("this is not a jpg, png or gif. Other kinds: camera.open(file) and then next()")
	}
	if size.Width*size.Height > most || size.Width*size.Height < 1 {
		return nil, fmt.Errorf("a picture of %d x %d is too big", size.Width, size.Height)
	}
	m, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("this picture is damaged: %w", err)
	}
	c := image.NewRGBA(image.Rect(0, 0, m.Bounds().Dx(), m.Bounds().Dy()))
	draw.Draw(c, c.Rect, m, m.Bounds().Min, draw.Src)
	p := blank(c.Rect.Dx(), c.Rect.Dy())
	for i := range p.W * p.H {
		copy(p.Pix[3*i:3*i+3], c.Pix[4*i:])
	}
	if o := orientation(b); o >= 2 && o <= 8 { // a phone saves a photo as the sensor saw it, and says how to turn it
		p = p.Turn([]int{0, 2, 2, 1, 1, 3, 3}[o-2])
		if o == 2 || o == 4 || o == 5 || o == 7 {
			p = p.Mirror()
		}
	}
	return p, nil
}

// orientation finds the tag 0x112 in the first list of the Exif data of a jpg. 0 is: not there.
func orientation(jpg []byte) uint16 {
	_, t, _ := bytes.Cut(jpg[:min(len(jpg), 1<<16)], []byte("Exif\x00\x00"))
	if len(t) < 8 || !bytes.HasPrefix(jpg, []byte{0xff, 0xd8}) {
		return 0
	}
	var o binary.ByteOrder = binary.BigEndian
	if t[0] == 'I' {
		o = binary.LittleEndian
	}
	at := int(o.Uint32(t[4:]))
	if at+2 > len(t) {
		return 0
	}
	for t, n := t[at+2:], o.Uint16(t[at:]); n > 0 && len(t) >= 12; t, n = t[12:], n-1 {
		if o.Uint16(t) == 0x112 {
			return o.Uint16(t[8:])
		}
	}
	return 0
}

func blank(w, h int) *Picture { return &Picture{w, h, make([]byte, 3*w*h)} }

// whole says if there is something in p and nothing is missing.
func (p *Picture) whole() bool {
	return p.W > 0 && p.H > 0 && p.W <= most && p.H <= most && len(p.Pix) == 3*p.W*p.H
}

func (p *Picture) image() image.Image {
	m := image.NewRGBA(image.Rect(0, 0, p.W, p.H))
	for i := range p.W * p.H {
		copy(m.Pix[4*i:], p.Pix[3*i:3*i+3])
		m.Pix[4*i+3] = 255
	}
	return m
}

// Save writes p to a file: jpg or png, as the name says.
func (p *Picture) Save(file string) error {
	var b bytes.Buffer
	switch strings.ToLower(filepath.Ext(file)) {
	case ".jpg", ".jpeg":
		b.Write(p.Jpeg())
	case ".png":
		if p.whole() {
			if err := png.Encode(&b, p.image()); err != nil {
				return err
			}
		}
	default:
		return fmt.Errorf("the name of a picture must end in .jpg or .png, not %q", file)
	}
	if b.Len() == 0 {
		return errors.New("this picture is empty, or too big for this kind of file")
	}
	return os.WriteFile(file, b.Bytes(), 0o644)
}

// Jpeg gives the bytes of a jpg file, or nothing when p is empty or bigger than a jpg can be (65535).
func (p *Picture) Jpeg() []byte {
	var b bytes.Buffer
	if !p.whole() || jpeg.Encode(&b, p.image(), &jpeg.Options{Quality: 90}) != nil {
		return nil
	}
	return b.Bytes()
}

// Size makes p smaller or bigger. With 0 for w or h the shape stays the same. More than 100 million points gives an empty picture.
func (p *Picture) Size(w, h int) *Picture {
	if !p.whole() {
		return blank(0, 0)
	}
	if h == 0 {
		h = max(1, int(math.Round(float64(w)*float64(p.H)/float64(p.W))))
	} else if w == 0 {
		w = max(1, int(math.Round(float64(h)*float64(p.W)/float64(p.H))))
	}
	if w < 1 || h < 1 || w > most || h > most || w*h > most || w*p.H > most {
		return blank(0, 0)
	}
	return p.wide(w).wide(h)
}

// wide makes p w points wide and swaps rows and columns, so twice wide is the whole job.
// Every new point is the average of the points it covers, the nearest ones count most.
func (p *Picture) wide(w int) *Picture {
	out := blank(p.H, w)
	step := float64(p.W) / float64(w)
	reach := max(1, step)
	for x := range w {
		mid := (float64(x)+0.5)*step - 0.5
		from, to := max(0, int(math.Ceil(mid-reach))), min(p.W-1, int(math.Floor(mid+reach)))
		weights, sum := make([]float32, to-from+1), float32(0)
		for i := range weights {
			weights[i] = float32(reach - math.Abs(float64(from+i)-mid))
			sum += weights[i]
		}
		for y := range p.H {
			var r, g, b float32
			row := p.Pix[3*(y*p.W+from):]
			for i, k := range weights {
				r += k * float32(row[3*i])
				g += k * float32(row[3*i+1])
				b += k * float32(row[3*i+2])
			}
			at := out.Pix[3*(x*p.H+y):]
			at[0], at[1], at[2] = byte(r/sum+0.5), byte(g/sum+0.5), byte(b/sum+0.5)
		}
	}
	return out
}

// Cut gives the piece of w by h with its corner at x, y: what falls outside p is not in it.
func (p *Picture) Cut(x, y, w, h int) *Picture {
	r := image.Rect(x, y, x+max(0, w), y+max(0, h))
	if !p.whole() || r.Intersect(image.Rect(0, 0, p.W, p.H)).Empty() {
		return blank(0, 0)
	}
	r = r.Intersect(image.Rect(0, 0, p.W, p.H))
	return p.from(r.Dx(), r.Dy(), func(x, y int) int { return (y+r.Min.Y)*p.W + x + r.Min.X })
}

// Mirror swaps left and right.
func (p *Picture) Mirror() *Picture {
	return p.from(p.W, p.H, func(x, y int) int { return y*p.W + p.W - 1 - x })
}

// Turn turns p to the right, 1 is a quarter of a circle.
func (p *Picture) Turn(quarters int) *Picture {
	switch quarters & 3 {
	case 1:
		return p.from(p.H, p.W, func(x, y int) int { return (p.H-1-x)*p.W + y })
	case 2:
		return p.from(p.W, p.H, func(x, y int) int { return p.W*p.H - 1 - (y*p.W + x) })
	case 3:
		return p.from(p.H, p.W, func(x, y int) int { return x*p.W + p.W - 1 - y })
	}
	return p.from(p.W, p.H, func(x, y int) int { return y*p.W + x })
}

// from makes a picture out of points of p.
func (p *Picture) from(w, h int, point func(x, y int) int) *Picture {
	if !p.whole() {
		return blank(0, 0)
	}
	out := blank(w, h)
	for y := range h {
		for x := range w {
			copy(out.Pix[3*(y*w+x):3*(y*w+x)+3], p.Pix[3*point(x, y):])
		}
	}
	return out
}

// Brightness is 0 for black to 255 for white.
func (p *Picture) Brightness() float64 {
	if !p.whole() {
		return 0
	}
	sum := 0
	for i := 0; i < len(p.Pix); i += 3 {
		sum += 299*int(p.Pix[i]) + 587*int(p.Pix[i+1]) + 114*int(p.Pix[i+2])
	}
	return float64(sum) / 1000 / float64(p.W*p.H)
}
