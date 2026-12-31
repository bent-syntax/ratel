package wake

import (
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unsafe"

	"ratel.app/addon/native"
)

// As long as it has heard nothing, the library forgets everything after every 1.5 seconds of silence, and then it is deaf for the
// word that starts just there: one in five of all sayings. After the first hit it does not do that any more. So every new stream
// first hears this: "purple elephant", made with the voice en_US-ljspeech-medium of Piper, which is public domain.
//
//go:embed start.wav
var start []byte

// spotter is the keyword spotter of sherpa-onnx, for phrases in words.
type spotter struct {
	cuts          map[int]string // the pieces of every phrase; -1 is the one of start.wav
	model, stream uintptr
	age           int // how much sound this stream has had
	last, lastAt  int // the last phrase and its age

	fresh           func(uintptr, string) uintptr
	accept          func(uintptr, int32, *float32, int32)
	ready           func(uintptr, uintptr) int32
	decode          func(uintptr, uintptr)
	result          func(uintptr, uintptr) *result
	forget          func(*result)
	drop, dropModel func(uintptr)
}

// config is SherpaOnnxKeywordSpotterConfig. Fields without a name are for other kinds of models.
type config struct {
	rate, dim                int32
	encoder, decoder, joiner *byte
	_                        [3]*byte
	tokens                   *byte
	threads                  int32
	provider                 *byte
	debug                    int32
	_                        [4]*byte
	_                        int32
	_                        [3]*byte
	paths, blanks            int32
	score, threshold         float32
	file, words              *byte
	size                     int32
}

// result is the start of SherpaOnnxKeywordResult.
type result struct{ keyword *byte }

func newSpotter(phrases map[int]string, strict float64) (*spotter, error) {
	_, lib, err := native.Engine("wake")
	if err != nil {
		return nil, err
	}
	var at [5]string
	for i, f := range []string{"encoder-epoch-12-avg-2-chunk-16-left-64.int8.onnx", "decoder-epoch-12-avg-2-chunk-16-left-64.onnx", "joiner-epoch-12-avg-2-chunk-16-left-64.int8.onnx", "tokens.txt", "bpe.model"} {
		if at[i], err = native.Path("wake", f); err != nil {
			return nil, err
		}
	}
	damaged := fmt.Errorf("the files in %s are damaged. Delete that folder and get them again with: ratel get wake", filepath.Dir(at[4]))
	b, err := os.ReadFile(at[4])
	if err != nil {
		return nil, err
	}
	scores := pieces(b)
	if len(scores) == 0 {
		return nil, damaged
	}
	s := &spotter{cuts: map[int]string{}}
	s.cuts[-1], _ = cut("purple elephant", scores)
	for i, p := range phrases {
		if s.cuts[i], err = cut(p, scores); err != nil {
			return nil, err
		}
	}
	var create func(*config) uintptr
	lib.Func(&create, "SherpaOnnxCreateKeywordSpotter")
	lib.Func(&s.fresh, "SherpaOnnxCreateKeywordStreamWithKeywords")
	lib.Func(&s.accept, "SherpaOnnxOnlineStreamAcceptWaveform")
	lib.Func(&s.ready, "SherpaOnnxIsKeywordStreamReady")
	lib.Func(&s.decode, "SherpaOnnxDecodeKeywordStream")
	lib.Func(&s.result, "SherpaOnnxGetKeywordResult")
	lib.Func(&s.forget, "SherpaOnnxDestroyKeywordResult")
	lib.Func(&s.drop, "SherpaOnnxDestroyOnlineStream")
	lib.Func(&s.dropModel, "SherpaOnnxDestroyKeywordSpotter")
	// The words are in the stream, so that Strict can change them without loading the model again. The model itself wants a list too: an empty line.
	s.model = create(&config{rate: 16000, dim: 80, encoder: cstring(at[0]), decoder: cstring(at[1]), joiner: cstring(at[2]), tokens: cstring(at[3]), threads: 1, provider: cstring("cpu"), paths: 16, words: cstring("\n"), size: 1})
	if s.renew(strict); s.stream == 0 {
		s.dropModel(s.model) // does nothing for 0
		return nil, damaged
	}
	return s, nil
}

// renew starts a new stream.
func (s *spotter) renew(strict float64) {
	lines := s.cuts[-1] + " :0.1 #0.3 @0"
	for i, c := range s.cuts {
		if i >= 0 {
			bonus, limit := limits(strict, strings.Count(c, " "))
			lines += fmt.Sprintf("\n%s :%.3f #%.3f @%d", c, bonus, limit, i+1)
		}
	}
	stream := s.fresh(s.model, lines)
	if stream == 0 {
		return
	}
	s.drop(s.stream)
	s.stream, s.age, s.last = stream, 0, 0
	x := make([]float32, len(start)/2+12800)
	for i := 22; i < len(start)/2; i++ { // after the 44 bytes in front of a wav file
		x[i] = float32(int16(binary.LittleEndian.Uint16(start[2*i:]))) / 32768
	}
	s.hear(x, strict, func(int) {})
}

// limits gives the two numbers of the library for a phrase: a bonus for each piece that fits, and the least average chance of the pieces.
// They are measured with "hey nova" and "hey jarvis" (5 and 6 pieces), and "computer" and "stop" (3).
// A short word is in a lot of other speech: with the bonus of a long one, "stop" is heard 188 times in an hour of Dutch.
func limits(strict float64, pieces int) (bonus, limit float64) {
	if pieces < 5 {
		return max(.01, .5-strict), .15 + .6*strict // not 0: the library reads that as 1
	}
	return 2 - strict, .01 * math.Pow(25, strict)
}

func (s *spotter) hear(sound []float32, strict float64, said func(phrase int)) {
	if s.age > 3600*16000 { // the library adds up numbers of 32 bits, which get less exact after many hours
		s.renew(strict)
	}
	s.age += len(sound)
	s.accept(s.stream, 16000, &sound[0], int32(len(sound)))
	for s.ready(s.model, s.stream) != 0 {
		s.decode(s.model, s.stream)
		r := s.result(s.model, s.stream)
		if p, i := r.keyword, 0; *p != 0 { // the number of the phrase, as text
			for ; *p != 0; p = (*byte)(unsafe.Add(unsafe.Pointer(p), 1)) {
				i = i*10 + int(*p-'0')
			}
			if i > 0 && (i != s.last || s.age-s.lastAt > 16000) { // twice within a second is one saying
				said(i - 1)
			}
			s.last, s.lastAt = i, s.age
		}
		s.forget(r)
	}
}

// pieces reads the pieces of words that the model knows, with their scores, out of bpe.model: a protobuf of sentencepiece.
func pieces(b []byte) map[string]float64 {
	out := map[string]float64{}
	fields(b, func(n uint64, v []byte) {
		if n == 1 {
			name, score := "", 0.
			fields(v, func(n uint64, v []byte) {
				if n == 1 {
					name = string(v)
				} else if n == 2 && len(v) == 4 {
					score = float64(math.Float32frombits(binary.LittleEndian.Uint32(v)))
				}
			})
			out[name] = score
		}
	})
	return out
}

// fields gives the parts of one protobuf message, and stops where it is damaged.
func fields(b []byte, f func(n uint64, v []byte)) {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return
		}
		b = b[n:]
		size := uint64(0)
		switch key & 7 {
		case 0:
			_, n = binary.Uvarint(b)
			size = uint64(n)
		case 1:
			size = 8
		case 2:
			size, n = binary.Uvarint(b)
			b = b[max(n, 0):]
		case 5:
			size = 4
		}
		if n <= 0 || size > uint64(len(b)) {
			return
		}
		f(key>>3, b[:size])
		b = b[size:]
	}
}

// cut gives the pieces of a phrase as the model learned them: the cut with the highest sum of scores ("unigram" in sentencepiece).
func cut(phrase string, scores map[string]float64) (string, error) {
	s := ""
	for _, w := range strings.Fields(strings.ToUpper(strings.ReplaceAll(phrase, "-", " "))) {
		s += "▁" + w // this is how a piece starts a word
		for _, c := range w {
			if (c < 'A' || c > 'Z') && c != '\'' {
				return "", fmt.Errorf("the model cannot hear %q in %q. Use only the letters a to z, as you would write the sound in English: \"two\" for 2, \"cafe\" for café", string(c), phrase)
			}
		}
	}
	if !strings.ContainsFunc(s, unicode.IsLetter) {
		return "", errors.New(`a phrase without letters cannot be said. Write words, such as wake.load("hey nova")`)
	}
	best, from := make([]float64, len(s)+1), make([]int, len(s)+1)
	for end := 1; end <= len(s); end++ {
		best[end] = math.Inf(-1)
		for i := max(0, end-20); i < end; i++ { // no piece is longer than 20 bytes
			if v, ok := scores[s[i:end]]; ok && best[i]+v > best[end] {
				best[end], from[end] = best[i]+v, i
			}
		}
	}
	out := ""
	for i := len(s); i > 0; i = from[i] {
		out = s[from[i]:i] + " " + out
	}
	return out, nil
}
