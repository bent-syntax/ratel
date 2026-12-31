package whisper

import (
	"encoding/binary"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"unsafe"
)

func wav(t *testing.T, file string) []float32 {
	b, err := os.ReadFile("../speech/testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	x := make([]float32, (len(b)-44)/2)
	for i := range x {
		x[i] = float32(int16(binary.LittleEndian.Uint16(b[44+2*i:]))) / 32768
	}
	return x
}

func TestFollow(t *testing.T) {
	l := make([]float32, 50364) // 50257 is the end, what comes after it are times and languages
	l[50300], l[1], l[220], l[1000], l[1001], l[50257] = 9, 9, 9, 5, 4, 8
	got := follow(l, path{}, 50257, 2)
	if len(got) != 2 || got[0].tokens[0] != 1000 || got[1].tokens[0] != 1001 || got[0].score >= 0 || math.Abs(got[0].score-got[1].score-1) > 1e-5 {
		t.Error("start:", got)
	}
	got = follow(l, got[0], 50257, 3)
	if got[0].tokens[1] != 220 || got[1].tokens[1] != 50257 || math.Abs(got[1].score-got[2].score-(8-5/1.05)) > 1e-5 { // 1000 again costs a bit
		t.Error("after 1000:", got)
	}
	if m := got[1].mean(50257); m != got[1].score { // one word and the end
		t.Error(m)
	}
}

// A made-up model that says 1000 to 1007 and then stops, and at every step finds stopping the second best idea. With one sentence left in the beam,
// five of those ends once took all places: "the meeting moves to Friday" became "the meeting moves".
func TestWhole(t *testing.T) {
	old := c
	defer func() { c = old }()
	id := func(n int32) func(uintptr) int32 { return func(uintptr) int32 { return n } }
	c.eot, c.sot, c.transcribe, c.not, c.vocab = id(50257), id(50258), id(50359), id(50363), id(51866)
	c.langID, c.lang = func(string) int32 { return 0 }, func(uintptr, int32) int32 { return 50259 }
	var read []int32
	var l []float32
	c.logits = func(uintptr) *float32 { return &l[0] }
	c.decode = func(_ uintptr, tokens *int32, n, past, _ int32) int32 {
		read = append(read[:past:past], unsafe.Slice(tokens, n)...)
		l = make([]float32, 51866*int(n)) // a row for every token; the last one counts
		row := l[len(l)-51866:]
		for i := range row {
			row[i] = -30
		}
		row[50257] = 5
		if said := len(read) - 4; said < 8 {
			row[1000+said] = 10
		}
		return 0
	}
	m := &Model{piece: make([]string, 50257)}
	for i := range 8 {
		m.piece[1000+i] = string(rune('a' + i))
	}
	s := search{m: m, beam: 5, margin: .4, best: math.Inf(-1)}
	if gs, err := s.write(Ask{Lang: "en"}); err != nil || len(gs) == 0 || gs[0].Text != "abcdefgh" {
		t.Error(gs, err)
	}
}

// On the processor, with the small model: the card may be busy.
func TestHear(t *testing.T) {
	os.Setenv("CUDA_VISIBLE_DEVICES", "-1")
	m, err := Open(Small)
	if err != nil {
		t.Skip(err)
	}
	// the same pieces as tokenizers of Hugging Face gives with the tokenizer of large-v3
	if got := m.tokens(" Leg je gsm weg, Australië?"); !slices.Contains(got, 15101) || m.piece[got[0]] != " Leg" {
		t.Error(got)
	}
	asks := []Ask{{"nl", "Zet het licht uit. Hey Nova."}, {"en", "Turn the lights off. Hey Nova."}}
	for file, want := range map[string][2]string{"dutch.wav": {"nl", "ontploft"}, "english.wav": {"en", "ended a five"}} {
		x := wav(t, file)
		full, err := m.Hear(x, asks, 3, .3, 100)
		if err != nil {
			t.Fatal(err)
		}
		worth := func(gs []Guess) Guess {
			return slices.MaxFunc(gs, func(a, b Guess) int {
				if a.Score+.3*a.Spoken < b.Score+.3*b.Spoken {
					return -1
				}
				return 1
			})
		}
		best := worth(full)
		t.Logf("%+v", full)
		if len(full) != 6 || best.Lang != want[0] || !strings.Contains(best.Text, want[1]) || best.Quiet > .5 || best.Spoken < .5 || best.Score > 0 || best.Score < -1 {
			t.Errorf("%s: %+v", file, full)
		}
		fast, err := m.Hear(x, asks, 3, .3, .4)
		if err != nil || len(fast) == 0 || worth(fast).Text != best.Text || len(fast) > len(full) {
			t.Errorf("%s with a margin: %+v %v", file, fast, err)
		}
		one, err := m.Hear(x, asks[:1], 1, 0, 100)
		if err != nil || len(one) != 1 || one[0].Lang != "nl" || one[0].Spoken != 1 {
			t.Errorf("%s, one guess: %+v %v", file, one, err)
		}
	}
	if gs, err := m.Hear(nil, asks, 5, 0, 1); err != nil || len(gs) != 0 {
		t.Error("no sound:", gs, err)
	}
	if _, err := m.Hear(make([]float32, 100), []Ask{{"zz", ""}}, 1, 0, 1); err == nil {
		t.Error("a language that does not exist")
	}
	m.Close()
	m.Close()
	if _, err := m.Hear(make([]float32, 100), asks, 1, 0, 1); err == nil {
		t.Error("a closed model")
	}
	if _, err := Open(Small + "x"); err == nil {
		t.Error("a model that does not exist")
	}
}
