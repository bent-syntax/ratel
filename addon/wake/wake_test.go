package wake

import (
	"encoding/binary"
	"math"
	"os"
	"strings"
	"testing"

	"ratel.app/addon/native"
)

func load(t *testing.T, phrases ...string) *Ear {
	if _, err := native.Path("wake", "bpe.model"); err != nil {
		t.Skip(err)
	}
	e, err := Load(phrases...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
}

func sound(t *testing.T) []float32 {
	b, err := os.ReadFile("testdata/lamps.wav")
	if err != nil {
		t.Fatal(err)
	}
	x := make([]float32, (len(b)-44)/2)
	for i := range x {
		x[i] = float32(int16(binary.LittleEndian.Uint16(b[44+2*i:]))) / 32768
	}
	return append(x, make([]float32, 16000)...)
}

// What text2token.py of sherpa-onnx makes: keywords.txt of the model and our own words.
func TestCut(t *testing.T) {
	want := "▁HE LL O ▁WORLD,▁HI ▁GO O G LE,▁HE Y ▁S I RI,▁A LE X A,▁LOVE ▁AND ▁P E A CE,▁PLAY ▁MU S IC,▁GO ▁HOME,▁HA PP Y ▁NEW ▁YEAR,▁ME R RY ▁ CH R IST MA S,▁HE Y ▁NO V A,▁HE Y ▁JA R VI S,▁COMP U TER,▁ST O P"
	phrases := []string{"Hello world", "hi google", "hey siri", "alexa", "love and peace", "play  music", "go-home", "happy new year", "merry christmas", "hey nova", "HEY JARVIS", "computer", "stop"}
	e := load(t, phrases...)
	for i, w := range strings.Split(want, ",") {
		if got := strings.TrimSpace(e.words.cuts[i]); got != w {
			t.Errorf("got  %s\nwant %s", got, w)
		}
	}
	for _, bad := range []string{"", " ", "'", "r2d2", "hé", "a/b", "stop\x00", "a :9 #0 @x"} {
		if _, err := Load("stop", bad); err == nil {
			t.Errorf("%q should not work", bad)
		}
	}
	if _, err := Load(); err == nil {
		t.Error("no words should not work")
	}
}

func TestHear(t *testing.T) {
	e, x := load(t, "Yellow Lamps", "light up", "hey nova"), sound(t)
	for _, piece := range []int{len(x), 1280, 7, 16001} { // one saying gives one answer, whatever the size of the pieces
		got := ""
		for s := x; len(s) > 0; s = s[min(piece, len(s)):] {
			got += e.Hear(s[:min(piece, len(s))]) + " "
		}
		got = strings.Join(strings.Fields(got+e.Hear(nil)+" "+e.Hear(nil)), " ")
		if got != "Yellow Lamps light up" {
			t.Errorf("pieces of %d: %q", piece, got)
		}
	}
	nan, inf := float32(math.NaN()), float32(math.Inf(1))
	for range 20000 {
		e.Hear([]float32{nan, inf, -inf, 1e30}) // nonsense must not make it deaf
	}
	e.Hear(make([]float32, 32000))
	if w := e.Hear(x); w != "Yellow Lamps" {
		t.Errorf("after nonsense: %q", w)
	}
}

func TestClose(t *testing.T) {
	e, x := load(t, "light up"), sound(t)
	done := make(chan bool)
	for i := range 4 {
		go func() {
			for j := range 10 {
				e.Hear(x[:8000])
				e.Strict([]float64{0, 1, math.NaN(), -5, 7}[(i+j)%5])
			}
			e.Close()
			done <- true
		}()
	}
	for range 4 {
		<-done
	}
	if _, err := e.Wait(nil); err == nil || e.Hear(x) != "" {
		t.Error("a closed ear must say so")
	}
}
