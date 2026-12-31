package glass

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Only on a real screen (a test one too): what is shown is really there, and gone afterwards.
func TestPane(t *testing.T) {
	if os.Getenv("DISPLAY") == "" {
		t.Skip("no screen here")
	}
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	p, err := d.Pane()
	if err != nil {
		t.Fatal(err)
	}
	const w, h = 700, 300 // more than fits in one request
	px := make([]byte, 4*w*h)
	for n := range px {
		px[n] = []byte{0, 0, 255, 255}[n%4]
	}
	if err := p.Put(px, w, h, 50, 40); err != nil {
		t.Fatal(err)
	}
	color := func(x, y string) string {
		if err := d.Ok(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
		out, _ := exec.Command("sh", "-c", "maim -u | magick - -crop 1x1+"+x+"+"+y+" -format '%[hex:p{0,0}]' info:").Output()
		return strings.TrimSpace(string(out))
	}
	before := color("700", "330")
	p.Show(1)
	if c := color("700", "330"); !strings.HasPrefix(c, "FF0000") {
		t.Error("the corner is", c)
	}
	if out, _ := exec.Command("xdotool", "mousemove", "100", "100", "getmouselocation").Output(); strings.Contains(string(out), "window:"+itoa(p.id)) {
		t.Error("it takes the mouse")
	}
	p.Close()
	if c := color("700", "330"); c != before {
		t.Error("it stays:", c, "was", before)
	}
}

func itoa(n uint32) string {
	s := ""
	for ; n > 0; n /= 10 {
		s = string(rune('0'+n%10)) + s
	}
	return s
}

func TestFont(t *testing.T) {
	f, err := NewFont(15, 480)
	if err != nil {
		if os.Getenv("DISPLAY") == "" {
			t.Skip(err)
		}
		t.Fatal(err)
	}
	defer f.Close()
	if a, b := f.Width("Nova"), f.Width("Nova Nova"); a < 15 || a > 80 || b <= 2*a {
		t.Error("widths", a, b)
	}
	if n := f.Fits("Nova Nova", f.Width("Nova")); n != 4 {
		t.Error("fits", n)
	}
	if n := f.Tall(); n < 5 || n > 13 {
		t.Error("tall", n)
	}
	ink := 0
	for _, b := range f.Cover("Nova", 60, 20, 2, 15) {
		ink += int(b)
	}
	if ink < 5000 {
		t.Error("ink", ink)
	}
}
