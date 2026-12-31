package wake

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"sync"
)

// A file such as wake.bin is a small network that was trained for one phrase. It works on the features of openWakeWord: two models
// make 96 numbers of every 80 ms of sound, and the network looks at the last 16 times 96.

const step, before = 1280, 480 // new numbers of sound in each step, and old ones that the first model needs

var features = sync.OnceValues(func() (m [2]*model, err error) {
	if m[0], err = open("melspectrogram.onnx", "input", "output"); err == nil {
		m[1], err = open("embedding_model.onnx", "input_1", "conv2d_19")
	}
	return
})

// net is one trained network.
type net struct {
	phrase                  int
	mean, scale, w1, b1, w2 []float32
	b2, limit               float32
	rest                    int // steps without an answer after a hit: the word is still in what it looks at
}

func readNet(file string, phrase int) (*net, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	bad := fmt.Errorf("%s is not a network for a wake word", file)
	if len(b) < 8 || len(b)%4 != 0 || binary.LittleEndian.Uint32(b) != 1536 {
		return nil, bad
	}
	h := int(binary.LittleEndian.Uint32(b[4:]))
	f := make([]float32, len(b)/4-2)
	for i := range f {
		if f[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[8+4*i:])); f[i]-f[i] != 0 { // not a number, or endless
			return nil, bad
		}
	}
	if h < 1 || h > 1<<20 || len(f) != 1536*(2+h)+2*h+2 {
		return nil, bad
	}
	take := func(n int) []float32 { p := f[:n]; f = f[n:]; return p }
	n := &net{phrase: phrase, mean: take(1536), scale: take(1536), w1: take(1536 * h), b1: take(h), w2: take(h), b2: f[0], limit: f[1]}
	if n.limit <= 0 || n.limit >= 1 {
		return nil, bad
	}
	return n, nil
}

// hit tells if the phrase was just said. x is 16 times 96 numbers, the oldest first.
func (n *net) hit(x []float32, strict float64) bool {
	if n.rest--; n.rest > 0 {
		return false
	}
	h := len(n.b1)
	sums := make([]float32, h)
	copy(sums, n.b1)
	for i, v := range x {
		v = (v - n.mean[i]) / n.scale[i]
		for j, w := range n.w1[i*h : (i+1)*h] {
			sums[j] += v * w
		}
	}
	z := n.b2
	for j, s := range sums {
		z += max(s, 0) * n.w2[j]
	}
	l := float64(n.limit)
	if float64(z) < math.Log(l/(1-l))+4*(strict-.5) {
		return false
	}
	n.rest = 16
	return true
}

// nets are the networks of one ear, with the sound and the numbers that they look at.
type nets struct {
	all    []*net
	models [2]*model
	sound  []float32 // the last numbers before this step, and what there is of the step
	mel    []float32 // 76 rows of 32
	last   []float32 // 16 times 96
}

func newNets(all []*net) (*nets, error) {
	m, err := features()
	if err != nil {
		return nil, err
	}
	s := &nets{all: all, models: m, sound: make([]float32, before, before+step), mel: make([]float32, 76*32), last: make([]float32, 16*96)}
	for i := range s.mel {
		s.mel[i] = 1
	}
	return s, s.hear(make([]float32, 25*step), 0, func(int) {}) // first 2 seconds of silence, so that everything it looks at is real
}

func (s *nets) hear(sound []float32, strict float64, said func(phrase int)) error {
	for len(sound) > 0 {
		n := min(len(sound), before+step-len(s.sound))
		for _, x := range sound[:n] {
			s.sound = append(s.sound, x*32768) // what the first model learned with
		}
		if sound = sound[n:]; len(s.sound) < before+step {
			break
		}
		rows, err := s.models[0].run(s.sound, 1, before+step)
		if err != nil {
			return err
		}
		if len(rows) != 8*32 {
			return errors.New("melspectrogram.onnx is another version than the addon wake knows")
		}
		s.sound = s.sound[:copy(s.sound, s.sound[step:])]
		for i, x := range rows {
			rows[i] = x/10 + 2
		}
		copy(s.mel, s.mel[len(rows):])
		copy(s.mel[len(s.mel)-len(rows):], rows)
		e, err := s.models[1].run(s.mel, 1, 76, 32, 1)
		if err != nil {
			return err
		}
		copy(s.last, s.last[96:])
		copy(s.last[15*96:], e)
		for _, n := range s.all {
			if n.hit(s.last, strict) {
				said(n.phrase)
			}
		}
	}
	return nil
}
