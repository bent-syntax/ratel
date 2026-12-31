package speech

import (
	"encoding/binary"
	"io"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"unsafe"
)

// The numbers are those of clang with c-api.h, for x86_64-pc-windows-msvc and for x86_64-unknown-linux-gnu.
func TestLayout(t *testing.T) {
	var r recognizer
	var d detector
	for i, p := range [][2]uintptr{
		{unsafe.Sizeof(r), 640}, {unsafe.Offsetof(r.encoder), 8}, {unsafe.Offsetof(r.tokens), 104}, {unsafe.Offsetof(r.threads), 112},
		{unsafe.Offsetof(r.provider), 120}, {unsafe.Offsetof(r.kind), 128}, {unsafe.Offsetof(r.method), 544},
		{unsafe.Sizeof(d), 88}, {unsafe.Offsetof(d.threshold), 8}, {unsafe.Offsetof(d.window), 20}, {unsafe.Offsetof(d.longest), 24},
		{unsafe.Offsetof(d.rate), 32}, {unsafe.Offsetof(d.threads), 36}, {unsafe.Offsetof(d.provider), 40}, {unsafe.Offsetof(d.debug), 48},
	} {
		if p[0] != p[1] {
			t.Errorf("check %d: %d, must be %d", i, p[0], p[1])
		}
	}
}

func wav(t *testing.T, file string) []float32 {
	b, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	x := make([]float32, (len(b)-44)/2)
	for i := range x {
		x[i] = float32(int16(binary.LittleEndian.Uint16(b[44+2*i:]))) / 32768
	}
	return x
}

func TestSpeech(t *testing.T) {
	e, err := Load()
	if err != nil {
		t.Skip(err)
	}
	defer e.Close()
	const dutch, english = "Eén bom is ontploft buiten het kantoor", "For the Springboks, it ended"
	nl, en, quiet := wav(t, "dutch.wav"), wav(t, "english.wav"), make([]float32, 3*second)
	both := slices.Concat(quiet, nl, quiet, en, quiet)

	var wait sync.WaitGroup
	for range 2 { // at once
		wait.Add(1)
		go func() {
			defer wait.Done()
			if s, err := e.Text(both); err != nil || !strings.HasPrefix(s, dutch) || !strings.Contains(s, english) {
				t.Errorf("text: %q %v", s, err)
			}
		}()
	}
	wait.Wait()
	for _, x := range [][]float32{nil, {0.1}, quiet} {
		if s, err := e.Text(x); s != "" || err != nil {
			t.Errorf("nobody speaks in %d numbers: %q %v", len(x), s, err)
		}
	}
	if _, err := e.Text([]float32{float32(math.NaN())}); err == nil {
		t.Error("NaN is not sound")
	}

	next := func() ([]float32, error) { // a microphone
		if len(both) == 0 {
			return nil, io.EOF
		}
		p := both[:min(len(both), 1280)]
		both = both[len(p):]
		return p, nil
	}
	for i, want := range []string{"", dutch, english, ""} {
		if s, err := e.listen(next, []float64{1, 9, 9, 0.5}[i]); err != nil || !strings.HasPrefix(s, want) || want == "" && s != "" {
			t.Errorf("listen %d: %q %v", i, s, err)
		}
	}
	if s, err := e.listen(next, 9); s != "" || err != io.EOF {
		t.Errorf("the end: %q %v", s, err)
	}

	e.Close()
	if _, err := e.Text(nl); err == nil {
		t.Error("a closed ear hears")
	}
}
