// Package speech turns speech into text on this computer, in 25 European languages that it tells apart by itself.
// It needs a few words for that: a single short word, such as "ja", often comes out in another language.
package speech

import (
	"errors"
	"io"
	"math"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"ratel.app/addon/mic"
	"ratel.app/addon/native"
)

const (
	second = 16000  // numbers in a second of sound
	window = 512    // the voice detector looks at 32 ms at once
	margin = second // the model hears a word better with a second of the background before and after it
)

// The structs of c-api.h of sherpa-onnx 2.0.4, the same on Windows and Linux. What is not used here stays zero.
type recognizer struct {
	rate, features           int32
	encoder, decoder, joiner *byte
	_                        [9]uintptr
	tokens                   *byte
	threads, debug           int32
	provider, kind           *byte
	_                        [51]uintptr
	method                   *byte
	_                        [11]uintptr
}

type detector struct {
	model                      *byte
	threshold, silence, speech float32
	window                     int32
	longest                    float32
	_                          int32
	rate, threads              int32
	provider                   *byte
	debug                      int32
	_                          [4]uintptr
}

type result struct{ text *byte } // and more

var once sync.Once
var c struct {
	newModel                   func(*recognizer) uintptr
	newStream                  func(model uintptr) uintptr
	accept                     func(stream uintptr, rate int32, sound []float32, n int32)
	decode                     func(model, stream uintptr)
	result                     func(stream uintptr) *result
	freeResult                 func(*result)
	newVoice                   func(*detector, float32) uintptr
	hear                       func(voice uintptr, sound []float32, n int32)
	detected                   func(voice uintptr) int32
	clear, reset               func(voice uintptr)
	freeModel, free, freeVoice func(uintptr)
}

// Ear turns speech into text.
type Ear struct {
	lock  sync.Mutex
	model uintptr
	voice *byte // the file of the voice detector
}

// Load opens the model. That takes about 5 seconds and 1 GB of memory, so do it once.
func Load() (*Ear, error) {
	_, lib, err := native.Engine("speech")
	if err != nil {
		return nil, err
	}
	var files [5]*byte
	for i, f := range []string{"encoder.int8.onnx", "decoder.int8.onnx", "joiner.int8.onnx", "tokens.txt", "silero_vad.onnx"} {
		at, err := native.Path("speech", f)
		if err != nil {
			return nil, err
		}
		files[i] = text(at)
	}
	once.Do(func() {
		lib.Func(&c.newModel, "SherpaOnnxCreateOfflineRecognizer")
		lib.Func(&c.freeModel, "SherpaOnnxDestroyOfflineRecognizer")
		lib.Func(&c.newStream, "SherpaOnnxCreateOfflineStream")
		lib.Func(&c.free, "SherpaOnnxDestroyOfflineStream")
		lib.Func(&c.accept, "SherpaOnnxAcceptWaveformOffline")
		lib.Func(&c.decode, "SherpaOnnxDecodeOfflineStream")
		lib.Func(&c.result, "SherpaOnnxGetOfflineStreamResult")
		lib.Func(&c.freeResult, "SherpaOnnxDestroyOfflineRecognizerResult")
		lib.Func(&c.newVoice, "SherpaOnnxCreateVoiceActivityDetector")
		lib.Func(&c.freeVoice, "SherpaOnnxDestroyVoiceActivityDetector")
		lib.Func(&c.hear, "SherpaOnnxVoiceActivityDetectorAcceptWaveform")
		lib.Func(&c.detected, "SherpaOnnxVoiceActivityDetectorDetected")
		lib.Func(&c.clear, "SherpaOnnxVoiceActivityDetectorClear")
		lib.Func(&c.reset, "SherpaOnnxVoiceActivityDetectorReset")
	})
	e := &Ear{voice: files[4], model: c.newModel(&recognizer{
		rate: second, features: 128, encoder: files[0], decoder: files[1], joiner: files[2], tokens: files[3],
		threads: 4, provider: text("cpu"), kind: text("nemo_transducer"), method: text("greedy_search"),
	})}
	if e.model == 0 {
		return nil, errors.New("the speech model does not open. Delete the folder speech in the folder that ratel get shows, and get it again with: ratel get speech")
	}
	runtime.SetFinalizer(e, (*Ear).Close)
	return e, nil
}

func text(s string) *byte { return unsafe.StringData(s + "\x00") }

// Close gives the memory back.
func (e *Ear) Close() {
	e.lock.Lock()
	defer e.lock.Unlock()
	if e.model != 0 {
		c.freeModel(e.model)
		e.model = 0
	}
}

// Text gives what is said in a sound of 16000 numbers a second, "" when nobody speaks.
func (e *Ear) Text(sound []float32) (string, error) {
	h, err := e.hearing(func() ([]float32, error) {
		if len(sound) == 0 {
			return nil, io.EOF
		}
		p := sound[:min(len(sound), window)]
		sound = sound[len(p):]
		return p, nil
	}, 2)
	if err != nil {
		return "", err
	}
	defer c.freeVoice(h.voice)
	var out []string
	for {
		t, err := h.turn(math.Inf(1))
		if err == io.EOF {
			return strings.Join(out, " "), nil
		}
		if err != nil {
			return "", err
		}
		out = append(out, t)
	}
}

// Listen waits at most so many seconds until somebody starts to talk, and gives what is said until a silence of a second.
// "" when nobody talks. After 20 seconds of talking it stops at the first breath: the next Listen gives the rest.
func (e *Ear) Listen(m *mic.Mic, seconds float64) (string, error) { return e.listen(m.Next, seconds) }

func (e *Ear) listen(next func() ([]float32, error), seconds float64) (string, error) {
	h, err := e.hearing(next, 1)
	if err != nil {
		return "", err
	}
	defer c.freeVoice(h.voice)
	return h.turn(seconds)
}

// hearing cuts sound that comes in pieces into turns: what somebody says between two silences.
type hearing struct {
	ear   *Ear
	next  func() ([]float32, error)
	pause int // so many windows of silence end a turn
	voice uintptr
	sound []float32
	done  int // so much of sound went to the voice detector
}

func (e *Ear) hearing(next func() ([]float32, error), pause float64) (*hearing, error) {
	v := c.newVoice(&detector{model: e.voice, threshold: 0.5, silence: 0.1, speech: 0.1, window: window, longest: 20, rate: second, threads: 1, provider: text("cpu")}, 40)
	if v == 0 {
		return nil, errors.New("the voice detector does not open. Get it again with: ratel get speech")
	}
	return &hearing{ear: e, next: next, voice: v, pause: int(pause * second / window), sound: make([]float32, margin), done: margin}, nil
}

// turn gives the text of the next turn, or "" when nobody starts to talk within so many seconds.
func (h *hearing) turn(seconds float64) (string, error) {
	talking, quiet := false, 0 // so many windows
	for waited := 0.0; talking || waited < seconds; {
		piece, err := h.next()
		if err != nil && !talking {
			return "", err
		}
		for _, x := range piece {
			if !(x > -10 && x < 10) {
				return "", errors.New("this is not sound: it must be numbers from -1 to 1")
			}
		}
		h.sound = append(h.sound, piece...)
		ended := err != nil
		for ; !ended && h.done+window <= len(h.sound); h.done += window {
			c.hear(h.voice, h.sound[h.done:], window)
			c.clear(h.voice) // it keeps a copy of every turn
			quiet++
			if c.detected(h.voice) != 0 {
				talking, quiet = true, 0
			}
			waited += window / float64(second)
			ended = talking && (quiet >= h.pause || len(h.sound) > 20*second && quiet > 0 || len(h.sound) > 30*second)
		}
		if !ended {
			if old := h.done - margin; !talking && old > 0 {
				h.sound, h.done = h.sound[old:], margin
			}
			continue
		}
		said := append(h.sound, make([]float32, margin)...)[:h.done-quiet*window+margin]
		h.sound, h.done = make([]float32, margin), margin
		c.reset(h.voice)
		t, err := h.ear.words(said)
		if t != "" || err != nil {
			return t, err
		}
		talking = false // it was a cough
	}
	return "", nil
}

// words gives the text of one turn.
func (e *Ear) words(sound []float32) (string, error) {
	e.lock.Lock()
	defer e.lock.Unlock()
	if e.model == 0 {
		return "", errors.New("this ear is closed: open a new one with speech.load()")
	}
	s := c.newStream(e.model)
	defer c.free(s)
	c.accept(s, second, sound, int32(len(sound)))
	c.decode(e.model, s)
	r := c.result(s)
	if r == nil {
		return "", errors.New("the speech model gives no answer")
	}
	defer c.freeResult(r)
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(r.text), n)) != 0 {
		n++
	}
	return strings.TrimSpace(strings.Clone(unsafe.String(r.text, n))), nil // a copy: freeResult takes the text away
}
