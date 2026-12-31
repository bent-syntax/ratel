package face

import (
	"fmt"
	"image/jpeg"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"ratel.app/addon/camera"
)

func photo(t *testing.T, name string) *camera.Picture {
	if _, err := finder(); err != nil {
		t.Skip(err)
	}
	f, err := os.Open("testdata/" + name + ".jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	p := &camera.Picture{W: m.Bounds().Dx(), H: m.Bounds().Dy()}
	for i := range p.W * p.H {
		r, g, b, _ := m.At(i%p.W, i/p.W).RGBA()
		p.Pix = append(p.Pix, byte(r>>8), byte(g>>8), byte(b>>8))
	}
	return p
}

// paste gives a grey picture of w x h with p in it at x, y.
func paste(p *camera.Picture, w, h, x, y int) *camera.Picture {
	out := &camera.Picture{W: w, H: h, Pix: []byte(strings.Repeat("\x60", w*h*3))}
	for i := range p.W * p.H {
		if c, r := x+i%p.W, y+i/p.W; c >= 0 && r >= 0 && c < w && r < h {
			copy(out.Pix[(r*w+c)*3:][:3], p.Pix[i*3:])
		}
	}
	return out
}

// one looks for exactly one face, at this place.
func one(t *testing.T, p *camera.Picture, box [4]float64, far float64) Face {
	t.Helper()
	faces, err := Find(p)
	if err != nil || len(faces) != 1 {
		t.Fatal("not one face:", faces, err)
	}
	f := faces[0]
	for i, v := range []int{f.X, f.Y, f.W, f.H} {
		if math.Abs(float64(v)-box[i]) > far {
			t.Fatal("the box is", f, "and must be", box)
		}
	}
	return f
}

// The numbers are what OpenCV 5.1 says of the same files, with the same models.
func TestLikeOpenCV(t *testing.T) {
	var codes [][]float32
	for i, name := range []string{"jemison1987", "jemison1992", "collins1998"} {
		p := photo(t, name)
		f := one(t, p, [][4]float64{{79, 78.9, 48.4, 62.7}, {118.9, 46.2, 41.7, 56.2}, {81.3, 47.8, 42.8, 52.4}}[i], 1.5)
		for k, q := range []Point{{90.6, 101.9}, {112.9, 101.7}, {101.9, 114.3}, {94.4, 125.6}, {113.5, 123.7}} {
			if i == 0 && math.Hypot(f.Points[k].X-q.X, f.Points[k].Y-q.Y) > 1 {
				t.Error("point", k, "is", f.Points[k], "and must be", q)
			}
		}
		c, err := Code(p, f)
		if err != nil || len(c) != 128 || math.Abs(Same(c, c)-1) > 1e-6 {
			t.Fatal(c, err)
		}
		codes = append(codes, c)
	}
	for i, want := range []float64{.766, .179, .232} { // 0 and 1 are the same woman
		if got := Same(codes[i], codes[(i+1)%3]); math.Abs(got-want) > .03 {
			t.Errorf("%d and %d: %.3f and must be %.3f", i, (i+1)%3, got, want)
		}
	}
}

func TestSizes(t *testing.T) {
	p := photo(t, "jemison1987")
	small := shrink(p, 153, 191)                                                                     // a face of 31 x 40
	one(t, paste(small, 1440, 1080, 1200, 700), [4]float64{1250, 750, 31, 40}, 5)                    // far to the right: turned colours, rows and columns would show
	one(t, paste(p, 60, 76, -73, -73), [4]float64{6, 6, 48, 63}, 6)                                  // the face is the whole picture
	one(t, grow(paste(p, 60, 76, -73, -73), 20), [4]float64{6 * 20, 6 * 20, 48 * 20, 63 * 20}, 6*20) // the same, 1200 x 1520
}

// grow makes every point n x n points.
func grow(p *camera.Picture, n int) *camera.Picture {
	out := &camera.Picture{W: p.W * n, H: p.H * n}
	for i := range out.W * out.H {
		out.Pix = append(out.Pix, p.Pix[(i/out.W/n*p.W+i%out.W/n)*3:][:3]...)
	}
	return out
}

func TestStrange(t *testing.T) {
	p := photo(t, "jemison1987")
	for _, q := range []*camera.Picture{nil, {}, {W: 10, H: 10}, {W: 1 << 62, H: 1 << 62, Pix: make([]byte, 30)}, {W: -1, H: -1, Pix: make([]byte, 3)}} {
		if _, err := Find(q); err == nil {
			t.Error("no error for an empty picture")
		}
		if _, err := Code(q, Face{}); err == nil {
			t.Error("no error for an empty picture")
		}
	}
	for _, size := range [][2]int{{1, 1}, {3, 2}, {5000, 1}, {1, 5000}, {33, 31}} {
		if f, err := Find(paste(p, size[0], size[1], 0, 0)); err != nil || len(f) != 0 {
			t.Error(size, f, err)
		}
	}
	nan := math.NaN()
	for _, points := range [][]Point{nil, make([]Point, 4), make([]Point, 5), {{nan, 1}, {2, 3}, {4, 5}, {6, 7}, {8, 8}}, {{math.Inf(1), 1}, {2, 3}, {4, 5}, {6, 7}, {8, 8}}} {
		if _, err := Code(p, Face{Points: points}); err == nil {
			t.Error("no error for the points", points)
		}
	}
	if _, err := Code(p, Face{Points: []Point{{1e300, 1}, {-1e300, 3}, {4, 5e18}, {6, 7}, {8, 8}}}); err != nil {
		t.Log(err)
	}
	if s := Same(nil, nil) + Same([]float32{1}, nil) + Same([]float32{0}, []float32{0}) + Same([]float32{float32(nan)}, []float32{1}); s != 0 {
		t.Error(s)
	}
}

func TestBook(t *testing.T) {
	jemison, later, collins := photo(t, "jemison1987"), photo(t, "jemison1992"), photo(t, "collins1998")
	file := filepath.Join(t.TempDir(), "people.json")
	b, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	who := func(p *camera.Picture, want string) {
		t.Helper()
		faces, _ := Find(p)
		if got, err := b.Who(p, faces[0]); got != want || err != nil {
			t.Errorf("%q, must be %q, %v", got, want, err)
		}
	}
	who(later, "")
	var all sync.WaitGroup
	for range 7 { // more at once, and more than the book keeps
		all.Add(1)
		go func() {
			defer all.Done()
			if err := b.Learn("Mae", jemison); err != nil {
				t.Error(err)
			}
			who(later, "Mae")
		}()
	}
	all.Wait()
	who(collins, "")
	two := paste(jemison, 480, 300, 0, 0)
	for y := range 300 {
		copy(two.Pix[(y*480+240)*3:], collins.Pix[y*240*3:][:240*3])
	}
	for _, err := range []error{b.Learn(" ", jemison), b.Learn("X", nil), b.Learn("X", &camera.Picture{W: 9, H: 9, Pix: make([]byte, 243)}), b.Learn("X", two), b.Forget("X")} {
		if t.Log(err); err == nil {
			t.Error("no error")
		}
	}
	if b, err = Open(file); err != nil || fmt.Sprint(b.Names()) != "[Mae]" || len(b.codes["Mae"]) != 5 {
		t.Fatal(err, b)
	}
	who(later, "Mae")
	if err := b.Learn("Eileen", collins); err != nil || fmt.Sprint(b.Names()) != "[Eileen Mae]" {
		t.Error(err, b.Names())
	}
	if err := b.Forget("Mae"); err != nil {
		t.Error(err)
	}
	who(later, "")
	if left, _ := os.ReadDir(filepath.Dir(file)); len(left) != 1 {
		t.Error("rubbish is left:", left)
	}
	for _, bad := range []string{"", "{", "[]", `{"An":[[1,2]]}`} {
		os.WriteFile(file, []byte(bad), 0o600)
		if _, err := Open(file); err == nil {
			t.Errorf("%q is no book", bad)
		}
	}
	if _, err := Open(filepath.Join(file, "no", "folder")); err == nil {
		t.Error("no error for a folder that is not there")
	}
}

// Most wrong numbers in the table of functions crash or fail in the tests above. These are the ones that would go wrong in silence.
// Not tested: ort.tell. Without it, warnings appear when another addon opened ONNX Runtime first.
func TestFunctions(t *testing.T) {
	p := photo(t, "jemison1987")
	m, _ := finder()
	if _, err := m.run(make([]float32, 5), 1, 3, 32, 32); err == nil || !strings.Contains(err.Error(), "space") {
		t.Error("message:", err)
	}
	if _, err := m.run(make([]float32, 5), 5); err == nil || !strings.Contains(err.Error(), "ank") {
		t.Error("message:", err)
	}
	if _, err := load([]byte("no model"), "x", "y"); err == nil {
		t.Error("this is no model")
	}
	measure := func() (threads, mb int) {
		out, err := exec.Command("powershell", "-NoProfile", "-c", fmt.Sprintf("$p = Get-Process -Id %d; $p.Threads.Count; [int]($p.PrivateMemorySize64/1MB)", os.Getpid())).Output()
		if err != nil {
			t.Skip("only on Windows: ", err)
		}
		fmt.Sscan(string(out), &threads, &mb)
		return
	}
	Find(p)
	t0, mb0 := measure()
	b, _ := read("face_detection_yunet_2023mar.onnx")
	for range 10 { // without the right function for threads each of them starts one for every processor
		if _, err := load(b, "input", "cls_8"); err != nil {
			t.Fatal(err)
		}
	}
	t1, mb1 := measure()
	for range 300 { // 170 MB of answers, and 100 MB of messages
		Find(p)
	}
	for range 200000 {
		m.run(make([]float32, 5), 1, 3, 32, 32)
	}
	for range 200000 {
		var options uintptr
		ort.newOptions(&options)
		ort.releaseOptions(options)
	}
	t2, mb2 := measure()
	t.Log("threads", t0, t1, t2, "MB", mb0, mb1, mb2)
	if t1-t0 > 9 {
		t.Error("models start threads")
	}
	if mb2-mb1 > 40 {
		t.Error("memory is not given back")
	}
}
