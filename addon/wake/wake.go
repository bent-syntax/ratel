// Package wake waits until somebody says one of your own words. Any English words will do, without training, but do not expect too much
// of that. Measured with Strict at 0.5 on 302 sayings of each phrase by computer voices, a third of them far away in a noisy room, and
// on 2.7 hours of English and 1 hour of Dutch speech:
//
//	"hey nova"    78% heard   0 false alarms an hour in English, 1 in Dutch
//	"computer"    59%         0 and 0
//	"hey jarvis"  58%         0 and 0, but only 29% with Dutch and Flemish voices
//	"stop"        48%         0.4 and 2
//
// It depends a lot on the voice: over the four phrases one voice was heard 73% of the time, another 26%. So try your phrase with your
// own voice. A short word such as "stop" gives more false alarms. A network that was trained for the phrase is much better: 95% for
// "hey nova" on the same sounds. See Load.
package wake

import (
	"errors"
	"runtime"
	"strings"
	"sync"

	"ratel.app/addon/mic"
)

// Ear listens for some phrases.
type Ear struct {
	mu      sync.Mutex
	phrases []string
	words   *spotter // for phrases in words
	nets    *nets    // for phrases with a network of their own
	strict  float64
	heard   []string // said, but not given yet
	part    []float32
	closed  bool
}

// Load makes an ear for one or more phrases, such as "hey nova" and "stop". The name of a file that ends with .bin is a network that was trained for one phrase, which hears much more than words do; Hear then gives that name.
func Load(phrases ...string) (*Ear, error) {
	if len(phrases) == 0 {
		return nil, errors.New(`say which words to wait for, such as wake.load("hey nova")`)
	}
	e := &Ear{phrases: phrases, strict: .5, part: make([]float32, 1600)}
	words := map[int]string{}
	var all []*net
	for i, p := range phrases {
		if !strings.HasSuffix(strings.ToLower(p), ".bin") {
			words[i] = p
			continue
		}
		n, err := readNet(p, i)
		if err != nil {
			return nil, err
		}
		all = append(all, n)
	}
	var err error
	if all != nil {
		if e.nets, err = newNets(all); err != nil {
			return nil, err
		}
	}
	if len(words) > 0 {
		if e.words, err = newSpotter(words, e.strict); err != nil {
			return nil, err
		}
	}
	runtime.SetFinalizer(e, (*Ear).Close)
	return e, nil
}

// Strict is 0 for an ear that is quickly pleased, with more false alarms, and 1 for a very strict one. It starts at 0.5.
// At 0 "hey nova" is heard 88% of the time with 3 false alarms in an hour of Dutch, but "stop" then has 24: only do that with long phrases.
func (e *Ear) Strict(level float64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !(level > 0) {
		level = 0
	}
	e.strict = min(level, 1)
	if e.words != nil && !e.closed {
		e.words.renew(e.strict)
	}
}

// Hear takes the next piece of sound, of any length, and gives the phrase that was said in it or "". When there were more, the next call gives the next one.
func (e *Ear) Hear(sound []float32) string {
	w, _ := e.hear(sound)
	return w
}

func (e *Ear) hear(sound []float32) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", errors.New("this ear is closed: make a new one with wake.load")
	}
	said := func(i int) { e.heard = append(e.heard, e.phrases[i]) }
	for len(sound) > 0 {
		n := copy(e.part, sound)
		sound = sound[n:]
		for i, x := range e.part[:n] {
			if x != x { // not a number: one of these would make the models deaf
				x = 0
			}
			e.part[i] = max(-1, min(x, 1))
		}
		if e.words != nil {
			e.words.hear(e.part[:n], e.strict, said)
		}
		if e.nets != nil {
			if err := e.nets.hear(e.part[:n], e.strict, said); err != nil {
				return "", err
			}
		}
	}
	if len(e.heard) == 0 {
		return "", nil
	}
	w := e.heard[0]
	e.heard = e.heard[1:]
	return w, nil
}

// Wait listens to a microphone until one of the phrases is said.
func (e *Ear) Wait(m *mic.Mic) (string, error) {
	w, err := e.hear(nil)
	for w == "" && err == nil {
		sound, end := m.Next()
		if end != nil {
			if w, err = e.hear(make([]float32, 16000)); w == "" && err == nil { // the end of a file can be too soon after the word: the model needs some silence
				err = end
			}
			break
		}
		w, err = e.hear(sound)
	}
	return w, err
}

// Close gives the memory back. It also happens on its own when nothing uses the ear any more.
func (e *Ear) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.words != nil && !e.closed {
		e.words.drop(e.words.stream)
		e.words.dropModel(e.words.model)
	}
	e.closed = true
}
