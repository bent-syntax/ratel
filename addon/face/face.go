// Package face finds faces in a picture and tells who it is. Everything happens on this computer.
//
// A photo of somebody, or a phone with that photo, passes just as well as the person. So use it to say hello, and not as a lock.
package face

import (
	"bytes"
	"cmp"
	"errors"
	"math"
	"slices"
	"sync"

	"ratel.app/addon/camera"
)

// Face is a face in a picture. A part of the box can be outside the picture.
type Face struct {
	X, Y, W, H int
	Score      float64 // how sure, up to 1
	Points     []Point // the eye on the left in the picture, the other eye, the nose, the corner of the mouth on the left, the other corner
}

type Point struct{ X, Y float64 }

var finder = sync.OnceValues(func() (*model, error) {
	b, err := read("face_detection_yunet_2023mar.onnx")
	if err != nil {
		return nil, err
	}
	// The file says that a picture is 640 x 640, but the model works for every size: change those two numbers into names.
	b = bytes.Replace(b, []byte("\x0a\x03\x08\x80\x05\x0a\x03\x08\x80\x05"), []byte("\x0a\x03\x12\x01h\x0a\x03\x12\x01w"), 1)
	return load(b, "input", "cls_8", "cls_16", "cls_32", "obj_8", "obj_16", "obj_32", "bbox_8", "bbox_16", "bbox_32", "kps_8", "kps_16", "kps_32")
})

var coder = sync.OnceValues(func() (*model, error) {
	b, err := read("face_recognition_sface_2021dec.onnx")
	if err != nil {
		return nil, err
	}
	return load(b, "data", "fc1")
})

func check(p *camera.Picture) error {
	if p == nil || p.W < 1 || p.H < 1 || len(p.Pix)/3/p.W < p.H {
		return errors.New("this picture is empty")
	}
	return nil
}

// Find gives the faces in a picture, the most sure one first. A face must be about 3% of the longest side (40 points in a picture of 1440 x 1080);
// of the public set WIDER FACE it finds 9 of 10 of that size, and 1 in 50 of what it finds is no face.
func Find(p *camera.Picture) ([]Face, error) {
	if err := check(p); err != nil {
		return nil, err
	}
	m, err := finder()
	if err != nil {
		return nil, err
	}
	var all, faces []Face
	small := p
	// The model sees faces of about 10 to 300 points, so the second look is for a face that fills the picture: 640 alone finds half of those that are a bit too big for it.
	for _, long := range []int{640, 160} {
		if k := float64(long) / float64(max(p.W, p.H)); k < 1 {
			small = shrink(small, max(1, int(float64(p.W)*k+.5)), max(1, int(float64(p.H)*k+.5)))
		}
		if all, err = m.look(small, float64(p.W)/float64(small.W), float64(p.H)/float64(small.H), all); err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(all, func(a, b Face) int { return cmp.Compare(b.Score, a.Score) })
	for _, f := range all {
		if !slices.ContainsFunc(faces, func(g Face) bool { return overlap(f, g) > .3 }) {
			faces = append(faces, f)
		}
	}
	return faces, nil
}

// look adds what YuNet sees in p to faces. kx and ky are how much bigger the real picture is.
func (m *model) look(p *camera.Picture, kx, ky float64, faces []Face) ([]Face, error) {
	w, h := (p.W+31)/32*32, (p.H+31)/32*32 // the model makes a picture 32 times smaller; what is added stays black
	x := make([]float32, 3*w*h)            // all blue, then all green, then all red
	for i := range p.W * p.H {
		for c := range 3 {
			x[(2-c)*w*h+i/p.W*w+i%p.W] = float32(p.Pix[i*3+c])
		}
	}
	out, err := m.run(x, 1, 3, int64(h), int64(w))
	if err != nil {
		return nil, err
	}
	for i, size := range []int{8, 16, 32} { // the model looks in squares of 8, 16 and 32 points
		sure, there, box, points := out[i], out[i+3], out[i+6], out[i+9]
		for n := range sure {
			score := math.Sqrt(float64(sure[n]) * float64(there[n]))
			if score < .7 {
				continue
			}
			sx, sy := float64(size)*kx, float64(size)*ky
			col, row, b := float64(n%(w/size)), float64(n/(w/size)), box[n*4:]
			fw, fh := math.Exp(float64(b[2]))*sx, math.Exp(float64(b[3]))*sy
			f := Face{X: round((col+float64(b[0]))*sx - fw/2), Y: round((row+float64(b[1]))*sy - fh/2), W: round(fw), H: round(fh), Score: score}
			for k := range 5 {
				f.Points = append(f.Points, Point{(col + float64(points[n*10+k*2])) * sx, (row + float64(points[n*10+k*2+1])) * sy})
			}
			faces = append(faces, f)
		}
	}
	return faces, nil
}

func round(x float64) int { return int(math.Round(x)) }

// overlap is the part that two boxes share, from 0 to 1.
func overlap(a, b Face) float64 {
	w, h := min(a.X+a.W, b.X+b.W)-max(a.X, b.X), min(a.Y+a.H, b.Y+b.H)-max(a.Y, b.Y)
	if w <= 0 || h <= 0 {
		return 0
	}
	return float64(w*h) / float64(a.W*a.H+b.W*b.H-w*h)
}

// shrink makes a picture smaller. A new point is the average of what was in its place, also of parts of points.
func shrink(p *camera.Picture, w, h int) *camera.Picture {
	out := &camera.Picture{W: w, H: h, Pix: make([]byte, 0, w*h*3)}
	sum, all := make([]int, p.W*3), p.W*p.H
	for y := range h {
		clear(sum)
		for j := y * p.H / h; j*h < (y+1)*p.H; j++ {
			part := min((y+1)*p.H, (j+1)*h) - max(y*p.H, j*h)
			row := p.Pix[j*p.W*3:][:len(sum)]
			for i := range sum {
				sum[i] += part * int(row[i])
			}
		}
		for x := range w {
			r, g, b := all/2, all/2, all/2
			for j := x * p.W / w; j*w < (x+1)*p.W; j++ {
				part, c := min((x+1)*p.W, (j+1)*w)-max(x*p.W, j*w), sum[j*3:][:3]
				r += part * c[0]
				g += part * c[1]
				b += part * c[2]
			}
			out.Pix = append(out.Pix, byte(r/all), byte(g/all), byte(b/all))
		}
	}
	return out
}

// Where the five points must be in the picture of 112 x 112 that SFace knows, and their middle.
var places = [5]Point{{38.2946, 51.6963}, {73.5318, 51.5014}, {56.0252, 71.7366}, {41.5493, 92.3655}, {70.7299, 92.2041}}

const middleX, middleY = 56.0262, 71.9008

// Code gives 128 numbers, together of length 1, that say whose face it is. f is a face that Find saw in p. Compare codes with Same.
// The face must be more or less upright: when it leans more than about 20 degrees the code says little.
func Code(p *camera.Picture, f Face) ([]float32, error) {
	if err := check(p); err != nil {
		return nil, err
	}
	x, err := upright(p, f)
	if err != nil {
		return nil, err
	}
	m, err := coder()
	if err != nil {
		return nil, err
	}
	out, err := m.run(x, 1, 3, 112, 112)
	if err != nil {
		return nil, err
	}
	sum := 0.
	for _, v := range out[0] {
		sum += float64(v) * float64(v)
	}
	for i := range out[0] {
		out[0][i] /= float32(math.Sqrt(sum))
	}
	return out[0], nil
}

// upright turns, moves and scales a face to 112 x 112, as alignCrop of OpenCV: all red, then all green, then all blue.
func upright(p *camera.Picture, f Face) ([]float32, error) {
	bad := errors.New("this face has no good points: use a face that face.find gave for this picture")
	if len(f.Points) != 5 {
		return nil, bad
	}
	var mx, my, size, a, b float64
	for _, q := range f.Points {
		mx += q.X / 5
		my += q.Y / 5
	}
	for i, q := range f.Points { // least squares: which turn and scale (a, -b; b, a) / size brings the points nearest to their places?
		x, y, u, v := q.X-mx, q.Y-my, places[i].X-middleX, places[i].Y-middleY
		size += x*x + y*y
		a += u*x + v*y
		b += v*x - u*y
	}
	k := size / (a*a + b*b)
	if !(k > 0) || math.IsInf(k, 0) { // all points in one place, or no numbers
		return nil, bad
	}
	a, b = a*k, b*k // and now the way back: from the small picture to p
	out := make([]float32, 3*112*112)
	for i := range 112 * 112 {
		u, v := float64(i%112)-middleX, float64(i/112)-middleY
		x, y := mx+a*u+b*v, my-b*u+a*v
		if !(x > -1 && y > -1 && x < float64(p.W) && y < float64(p.H)) {
			continue // black
		}
		left, top := math.Floor(x), math.Floor(y)
		for n := range 4 { // the four points around it, the nearest one counts most
			col, row := int(left)+n%2, int(top)+n/2
			if col < 0 || row < 0 || col >= p.W || row >= p.H {
				continue
			}
			part := float32((1 - math.Abs(x-float64(col))) * (1 - math.Abs(y-float64(row))))
			for c := range 3 {
				out[c*112*112+i] += part * float32(p.Pix[(row*p.W+col)*3+c])
			}
		}
	}
	return out, nil
}

// Same tells how much two codes look alike, from -1 to 1. Above .363 it is the same person, says OpenCV. On 2000 pairs of the public set Labeled Faces in the Wild
// that is so for 98.6% of the pairs of one person and for none of the 1000 pairs of two people. But of all pairs of 2373 people 1 in 1000 is above it, and above .5 1 in 250000:
// so in a book with many people a stranger sometimes gets a name.
func Same(a, b []float32) float64 {
	if len(a) != len(b) {
		return 0
	}
	var ab, aa, bb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		ab, aa, bb = ab+x*y, aa+x*x, bb+y*y
	}
	if s := ab / math.Sqrt(aa*bb); s == s {
		return s
	}
	return 0 // empty, or not numbers
}
