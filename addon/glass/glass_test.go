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
	file, _ := exec.Command("fc-match", "-f", "%{file} %{style}", "sans:medium").Output()
	for _, px := range []int{13, 15, 24} {
		g, err := NewFont(px, 480)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789éë?!" { // every letter shows
			ink = 0
			for _, b := range g.Cover(string(c), 2*px, 2*px, 4, px+px/2) {
				ink += int(b)
			}
			if ink < 255 {
				g.each(string(c), true, func(x int, slot uintptr) {
					t.Errorf("%s, %d points: %c has ink %d, rows %d wide %d pitch %d buffer %x kind %d left %d top %d", file, px, c, ink, at[uint32](slot, 152), at[uint32](slot, 156),
						at[int32](slot, 160), at[uintptr](slot, 168), at[uint8](slot, 178), at[int32](slot, 192), at[int32](slot, 196))
				})
			}
		}
		g.Close()
	}
}

func TestCanvas(t *testing.T) {
	c := NewCanvas(40, 30)
	c.Fill(-5, -5, 100, 100, 0x010203)
	c.Frame(10, 10, 20, 10, 2, 8, 0xFFFFFF, []int{0, 0, 20, 30})
	c.Image([]byte{9, 8, 7}, 1, 1, 0, 0)
	c.Image([]byte{9, 8, 7}, 1, 1, 40, 30)
	at := func(x, y int) [4]byte { return [4]byte(c.Px[4*(y*40+x):]) }
	if at(0, 0) != [4]byte{7, 8, 9, 255} || at(5, 5) != [4]byte{1, 2, 3, 255} || at(15, 10)[0] != 255 || at(15, 12)[0] != 1 || at(10, 10)[0] != 1 || at(25, 10)[0] != 1 {
		t.Error(at(0, 0), at(5, 5), at(15, 10), at(15, 12), at(10, 10), at(25, 10))
	}
}

func TestWindow(t *testing.T) {
	d, err := Open()
	if err != nil {
		t.Skip(err)
	}
	defer d.Close()
	p, err := d.Window("Ratel één", 300, 200)
	if err != nil {
		t.Fatal(err)
	}
	c := NewCanvas(300, 200)
	f, err := NewFont(15, 400)
	if err != nil {
		t.Fatal(err)
	}
	c.Text(f, "one two three four five six seven", 10, 10, 60, 100, 0xFFFFFF, false)
	light := func(from, to int) (n int) {
		for i := from * 300; i < to*300; i++ {
			if c.Px[4*i] > 128 {
				n++
			}
		}
		return n
	}
	if light(10, 30) == 0 || light(30, 60) == 0 || light(150, 200) != 0 {
		t.Error("the text is not in its lines")
	}
	p.Put(c.Px, 300, 200, 0, 0)
	p.Show(1)
	time.Sleep(700 * time.Millisecond)
	out, err := exec.Command("sh", "-c", `w=$(xdotool search --name 'Ratel één') && xdotool windowfocus --sync $w; xdotool mousemove --window $w 40 50 click 1 key Tab && wmctrl -c 'Ratel één'`).CombinedOutput()
	if err != nil {
		t.Skip("no xdotool: ", err, string(out))
	}
	var got []Event
	for len(got) == 0 || got[len(got)-1].Kind != "close" {
		e := d.Next(3)
		if e.Kind == "" || e.Kind == "gone" {
			break
		}
		if e.Kind != "draw" {
			got = append(got, e)
		}
	}
	want := []Event{{Kind: "down", X: 40, Y: 50}, {Kind: "up", X: 40, Y: 50}, {Kind: "key", X: 40, Y: 50, Key: 9}, {Kind: "close"}}
	if len(got) != 4 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
		t.Errorf("%+v", got)
	}
}
