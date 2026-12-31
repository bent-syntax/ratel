package camera

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPicture(t *testing.T) {
	p := blank(300, 200) // the left half is red, with a white corner at the top
	for y := range p.H {
		for x := range 150 {
			p.Pix[3*(y*p.W+x)] = 200
			if x < 60 && y < 60 {
				copy(p.Pix[3*(y*p.W+x):], "\xff\xff\xff")
			}
		}
	}
	at := func(p *Picture, x, y int) string { return fmt.Sprint(p.Pix[3*(y*p.W+x) : 3*(y*p.W+x)+3]) }
	for _, c := range []struct {
		name         string
		p            *Picture
		w, h         int
		x, y         int // here is the white corner
		redX, redY   int
		darkX, darkY int
	}{
		{"mirror", p.Mirror(), 300, 200, 299, 0, 200, 199, 0, 0},
		{"turn 1", p.Turn(1), 200, 300, 199, 0, 0, 100, 0, 299},
		{"turn 2", p.Turn(-2), 300, 200, 299, 199, 200, 0, 0, 0},
		{"turn 3", p.Turn(7), 200, 300, 0, 299, 199, 200, 0, 0},
		{"smaller", p.Size(30, 0), 30, 20, 0, 0, 12, 19, 29, 19},
		{"bigger", p.Size(0, 400), 600, 400, 0, 0, 250, 399, 599, 0},
		{"cut", p.Cut(50, -10, 1000, 210), 250, 200, 0, 0, 80, 100, 249, 0},
	} {
		if c.p.W != c.w || c.p.H != c.h || at(c.p, c.x, c.y) != "[255 255 255]" || at(c.p, c.redX, c.redY) != "[200 0 0]" || at(c.p, c.darkX, c.darkY) != "[0 0 0]" {
			t.Errorf("%s: %d x %d, %s %s %s", c.name, c.p.W, c.p.H, at(c.p, c.x, c.y), at(c.p, c.redX, c.redY), at(c.p, c.darkX, c.darkY))
		}
	}
	lines := blank(100, 1) // black and white by turns: the average is grey, the nearest is not
	for i := 0; i < 100; i += 2 {
		copy(lines.Pix[3*i:], "\xff\xff\xff")
	}
	if g := lines.Size(10, 1).Brightness(); g < 120 || g > 135 {
		t.Error("average", g)
	}
	for _, e := range []*Picture{p.Cut(300, 0, 5, 5), p.Cut(0, 0, -5, 5), p.Size(-1, 5), p.Size(1<<40, 1<<40), p.Size(99_999_999, 1), {W: 5, H: 5}, {}} {
		if e.Size(3, 3).W != 0 || e.Turn(1).W != 0 || e.Mirror().W != 0 || e.Cut(0, 0, 1, 1).W != 0 || e.Jpeg() != nil || e.Brightness() != 0 || e.Save(filepath.Join(t.TempDir(), "x.png")) == nil {
			t.Error("an empty picture", e.W, e.H)
		}
	}
	for _, name := range []string{"a.PNG", "a.jpg"} {
		file := filepath.Join(t.TempDir(), name)
		if err := p.Save(file); err != nil {
			t.Fatal(err)
		}
		q, err := Load(file)
		if err != nil || q.W != 300 || q.H != 200 || q.Brightness()-p.Brightness() > 1 || p.Brightness()-q.Brightness() > 1 {
			t.Error(name, err)
		}
	}
	if p.Save("x.bmp") == nil {
		t.Error("bmp")
	}
	jpg := p.Jpeg()
	for o, corner := range []string{1: "0 0", 2: "299 0", 3: "299 199", 4: "0 199", 5: "0 0", 6: "199 0", 7: "199 299", 8: "0 299"} {
		if o == 0 {
			continue
		}
		exif := "\xff\xe1\x00\x22Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00" + string(rune(o)) + "\x00\x00\x00\x00\x00\x00"
		q, err := Decode([]byte("\xff\xd8" + exif + string(jpg[2:])))
		if err != nil {
			t.Fatal(o, err)
		}
		var x, y int
		fmt.Sscan(corner, &x, &y)
		if (q.W == 300) != (o < 5) || q.Pix[3*(y*q.W+x)+1] < 200 {
			t.Error("orientation", o, q.W, q.H)
		}
	}
	for i := range len(jpg) { // a damaged file is an error, not a crash
		if i < 700 || i%97 == 0 {
			Decode(jpg[:i])
		}
	}
	if _, err := Decode([]byte("GIF89a\xff\xff\xff\xff\x00\x00\x00")); err == nil {
		t.Error("4 thousand million points")
	}
}

func video(t *testing.T, args ...string) string {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	file := filepath.Join(t.TempDir(), "-i %d 'a.mkv")
	if b, err := exec.Command("ffmpeg", append(append([]string{"-v", "error"}, args...), "file:"+file)...).CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	return file
}

func TestFile(t *testing.T) {
	t.Parallel()
	file := video(t, "-f", "lavfi", "-i", "color=black:s=2500x500:r=25,geq=lum=5*N:cb=128:cr=128", "-frames:v", "40", "-c:v", "ffv1")
	c, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	last := -1.0
	for i := range 40 {
		p, err := c.Next()
		if err != nil || p.W != 1920 || p.H != 384 || p.Brightness() < last || i > 5 && p.Brightness() == last {
			t.Fatal(i, err, p)
		}
		last = p.Brightness()
	}
	if _, err := c.Next(); err == nil || !strings.Contains(err.Error(), "the end of") {
		t.Error(err)
	}
	c.Close()
	c.Close()
	if c, err = Open(file); err != nil { // close in the middle, while somebody waits
		t.Fatal(err)
	}
	go c.Close()
	for err == nil {
		_, err = c.Next()
	}
	if !strings.Contains(err.Error(), "closed") {
		t.Error(err)
	}
	sound := video(t, "-f", "lavfi", "-i", "sine", "-t", "0.1")
	for _, what := range []string{sound, "camera.go", "no such camera", "http://127.0.0.1:1/x", "http://user:secret@127.0.0.1:1/x", "-version", "video=x:audio=y"} {
		if _, err := Open(what); err == nil || strings.Contains(err.Error(), "secret") {
			t.Error(what, err)
		} else {
			t.Log(err)
		}
	}
}

// A live address: the newest picture for a slow program, and no waiting for ever.
func TestLive(t *testing.T) {
	t.Parallel()
	video(t, "-f", "lavfi", "-i", "color", "-frames:v", "1")
	begin := time.Now()
	shade := func() int { return int(time.Since(begin).Milliseconds()/20) % 256 }
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := multipart.NewWriter(w)
		w.Header().Set("Content-Type", "multipart/x-mixed-replace;boundary="+m.Boundary())
		for i := 0; r.Context().Err() == nil; i++ {
			p := &Picture{64, 48, bytes.Repeat([]byte{byte(shade())}, 64*48*3)}
			part, _ := m.CreatePart(textproto.MIMEHeader{"Content-Type": {"image/jpeg"}})
			part.Write(p.Jpeg())
			w.(http.Flusher).Flush()
			time.Sleep(33 * time.Millisecond)
			if r.URL.Path == "/stop" && i == 100 {
				<-r.Context().Done()
			}
		}
	}))
	defer s.Close()
	c, err := Open(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	t.Log("open", time.Since(begin))
	for range 6 {
		time.Sleep(300 * time.Millisecond)
		p, err := c.Next()
		if err != nil {
			t.Fatal(err)
		}
		late := (shade() - int(p.Brightness()+0.5) + 256) % 256 * 20
		t.Log("late", late, "ms")
		if late > 400 {
			t.Error("this is an old picture")
		}
	}
	d, err := Open(s.URL + "/stop")
	if err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, err = d.Next()
	}
	t.Log(err)
	if !strings.Contains(err.Error(), "sends nothing") {
		t.Error(err)
	}
}
