// Package whisper writes out speech with whisper.cpp: on an NVIDIA card (Windows), otherwise on the processor.
// The sound goes through the encoder once, and is then written out in every language that you ask for, each with its own hint, with several guesses and a score for each.
package whisper

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"ratel.app/addon/native"
	"ratel.app/addon/purego"
)

var threads = int32(max(1, runtime.NumCPU()/2)) // only matters without a graphics card

const (
	Large  = "ggml-large-v3-q5_0.bin"       // the best one: 1.7 GB on the card
	Small  = "ggml-small-q8_0.bin"          // for quick checks: 0.5 GB
	Turbo  = "ggml-large-v3-turbo-q5_0.bin" // when the card is nearly full: 0.9 GB, as fast, a bit more mistakes with noise
	window = 15 * 16000                     // whisper itself takes 30 s; half of it is much faster and gives the same words
	most   = 224                            // tokens that it may write
)

// Ask is a language to write out ("nl", "en") with words that may come: names, commands. A hint of "" is no hint.
type Ask struct{ Lang, Hint string }

// Guess is one way to write it down. Score is the mean log probability of its tokens (0 is certain). Spoken is how likely this language is compared with the others that were asked, 0 to 1.
// Quiet is how likely it is that nobody says anything in this sound.
type Guess struct {
	Lang, Text           string
	Score, Spoken, Quiet float64
}

// Model is a model that is ready. It stays until the program ends. More tasks can use it, one at a time.
type Model struct {
	lock  sync.Mutex
	ctx   uintptr
	rank  map[string]int32 // the pieces of words that it knows; a lower number was found earlier by its makers, so goes first
	piece []string
}

var c struct {
	open                                   func(file string) uintptr
	close                                  func(ctx uintptr)
	quiet                                  func(callback, data uintptr)
	nothing                                uintptr
	loadAll                                func(dir string)
	mel, setMel                            func(ctx uintptr, data *float32, n, k int32) int32 // k: threads, mel bands
	encode                                 func(ctx uintptr, offset, threads int32) int32
	decode                                 func(ctx uintptr, tokens *int32, n, past, threads int32) int32
	logits                                 func(ctx uintptr) *float32
	vocab, mels, eot, sot, prev, not, nosp func(ctx uintptr) int32
	transcribe                             func(ctx uintptr) int32
	langID                                 func(lang string) int32
	lang                                   func(ctx uintptr, id int32) int32
	text                                   func(ctx uintptr, token int32) string
	params                                 func(strategy int32) unsafe.Pointer
	freeParams                             func(unsafe.Pointer)
	full                                   func(ctx uintptr, params unsafe.Pointer, samples uintptr, n int32) int32
}

var start = sync.OnceValue(func() error {
	at, err := native.Path("engine-whisper-"+runtime.GOOS, library)
	if err != nil {
		return fmt.Errorf("the addon whisper is not on this computer yet. Get it once with: ratel get whisper")
	}
	dir := filepath.Dir(at)
	if err := load(dir); err != nil {
		return err
	}
	// It tells a lot on the screen. The callback may come from its own threads, where Go cannot run: so a C function that looks at nothing and does nothing.
	if os.Getenv("RATEL_WHISPER_LOG") == "" {
		c.quiet(c.nothing, 0)
	}
	c.loadAll(dir)
	return nil
})

func functions(find func(ggml bool, name string) (uintptr, error)) error {
	for name, f := range map[string]any{
		"init_from_file": &c.open, "free": &c.close, "log_set": &c.quiet, "pcm_to_mel": &c.mel, "set_mel": &c.setMel, "encode": &c.encode, "decode": &c.decode, "get_logits": &c.logits,
		"n_vocab": &c.vocab, "model_n_mels": &c.mels, "token_eot": &c.eot, "token_sot": &c.sot, "token_prev": &c.prev, "token_not": &c.not, "token_nosp": &c.nosp, "token_transcribe": &c.transcribe,
		"lang_id": &c.langID, "token_lang": &c.lang, "token_to_str": &c.text, "full_default_params_by_ref": &c.params, "free_params": &c.freeParams, "full": &c.full,
	} {
		at, err := find(false, "whisper_"+name)
		if err != nil {
			return fmt.Errorf("whisper_%s: %w", name, err)
		}
		purego.RegisterFunc(f, at)
	}
	at, err := find(true, "ggml_backend_load_all_from_path")
	if err != nil {
		return err
	}
	purego.RegisterFunc(&c.loadAll, at)
	c.nothing, err = find(false, "whisper_lang_max_id")
	return err
}

// Open makes a model ready: whisper.large, whisper.small, or the whole name of another ggml file.
func Open(model string) (*Model, error) {
	if err := start(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(model) {
		at, err := native.Path("whisper", model)
		if err != nil {
			return nil, err
		}
		model = at
	}
	m := &Model{ctx: c.open(model), rank: map[string]int32{}}
	if m.ctx == 0 {
		return nil, fmt.Errorf("%s: this model does not open. Is there enough memory (on the graphics card)?", model)
	}
	for i := range c.eot(m.ctx) {
		m.piece = append(m.piece, c.text(m.ctx, i))
		m.rank[m.piece[i]] = i
	}
	if filepath.Base(model) != Turbo { // that one says everything twice with half a window
		if err := m.half(); err != nil {
			c.close(m.ctx)
			return nil, err
		}
	}
	return m, nil
}

// Close gives the memory back. After it the model cannot be used.
func (m *Model) Close() {
	m.lock.Lock()
	defer m.lock.Unlock()
	if m.ctx != 0 {
		c.close(m.ctx)
		m.ctx = 0
	}
}

var words = regexp.MustCompile(`'s|'t|'re|'ve|'m|'ll|'d| ?\pL+| ?\pN+| ?[^\s\pL\pN]+|\s+`)

// tokens cuts text in the pieces that the model knows, as OpenAI does. (whisper_tokenize takes the longest piece first; that gives other ones than the model has learned with.)
func (m *Model) tokens(text string) (out []int32) {
	for _, w := range words.FindAllString(text, -1) {
		parts := make([]string, len(w))
		for i := range parts {
			parts[i] = w[i : i+1]
		}
		for len(parts) > 1 {
			best, at := int32(math.MaxInt32), 0
			for i := range parts[1:] {
				if r, ok := m.rank[parts[i]+parts[i+1]]; ok && r < best {
					best, at = r, i
				}
			}
			if best == math.MaxInt32 {
				break
			}
			parts[at] += parts[at+1]
			parts = slices.Delete(parts, at+1, at+2)
		}
		for _, p := range parts {
			if r, ok := m.rank[p]; ok {
				out = append(out, r)
			}
		}
	}
	return
}

// Hear writes out at most 15 seconds of sound (16000 numbers a second, -1 to 1; the rest is left out) in every language of asks. It gives at most beam guesses for each language, best first.
// Two numbers save time: lean is how much more a guess is worth to you in the language that is spoken (worth = Score + lean * Spoken),
// and a guess that is worth more than margin less than the best one may be left out. With margin 100 nothing is left out.
func (m *Model) Hear(audio []float32, asks []Ask, beam int, lean, margin float64) ([]Guess, error) {
	m.lock.Lock()
	defer m.lock.Unlock()
	if m.ctx == 0 {
		return nil, errors.New("this model is closed")
	}
	if len(audio) == 0 || len(asks) == 0 || beam < 1 {
		return nil, nil
	}
	audio = audio[:min(len(audio), window)]
	if c.mel(m.ctx, &audio[0], int32(len(audio)), threads) != 0 || c.encode(m.ctx, 0, threads) != 0 {
		return nil, errors.New("whisper could not listen to this sound")
	}
	spoken, all := make([]float64, len(asks)), 0.0
	l, err := m.next([]int32{c.sot(m.ctx)}, 0)
	if err != nil {
		return nil, err
	}
	top := slices.Max(l)
	for i, a := range asks {
		id := c.langID(a.Lang)
		if id < 0 {
			return nil, fmt.Errorf("whisper does not know the language %q", a.Lang)
		}
		spoken[i] = math.Exp(float64(l[c.lang(m.ctx, id)] - top))
		all += spoken[i]
	}
	quiet, sum := math.Exp(float64(l[c.nosp(m.ctx)]-top)), 0.0
	for _, x := range l {
		sum += math.Exp(float64(x - top))
	}
	order := make([]int, len(asks)) // the most likely language first: then the other one is done soon
	for i := range order {
		order[i] = i
		if all > 0 {
			spoken[i] /= all
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return -cmp.Compare(spoken[a], spoken[b]) })
	var out []Guess
	s := search{m: m, beam: beam, margin: margin, best: math.Inf(-1)}
	for _, i := range order {
		s.extra = lean * spoken[i]
		gs, err := s.write(asks[i])
		if err != nil {
			return nil, err
		}
		for _, g := range gs {
			g.Spoken, g.Quiet = spoken[i], quiet/sum
			out = append(out, g)
		}
	}
	return out, nil
}

// next reads tokens behind the first past ones and gives the numbers for what comes after them. They stay right until the next call.
func (m *Model) next(tokens []int32, past int) ([]float32, error) {
	reads++
	if c.decode(m.ctx, &tokens[0], int32(len(tokens)), int32(past), threads) != 0 {
		return nil, errors.New("whisper could not write this out")
	}
	n := int(c.vocab(m.ctx))
	return unsafe.Slice(c.logits(m.ctx), n*len(tokens))[n*(len(tokens)-1):], nil
}

type path struct {
	tokens []int32
	score  float64 // the sum
}

// mean is the score as CTranslate2 counts it: the end does not count as a token.
func (p path) mean(eot int32) float64 {
	n := len(p.tokens)
	if p.tokens[n-1] == eot {
		n--
	}
	return p.score / float64(max(1, n))
}

// sure: when every word of the first way through is at least this likely (a logarithm), the other guesses are not worked out. They cost most of the time: whisper.cpp does them one after the other.
var sure = math.Log(.35)

var reads int // how often the model was asked: that is what costs time

// search writes out one sound in more languages.
type search struct {
	m             *Model
	beam          int
	margin, extra float64           // extra: what a guess in this language is worth more
	best          float64           // what the best sentence so far is worth, in any language
	long          int               // and how many tokens it has
	prompt        []int32           // of this language
	read          []int32           // what the model has read behind it
	known         map[string][]path // what can follow the sentences that it has read
}

// after gives the most likely ways to go on after p, best first.
// whisper.cpp remembers one sentence only, so the sentences go one after the other, and each reads again what differs from the one before it.
func (s *search) after(p path) ([]path, error) {
	key := fmt.Sprint(p.tokens)
	if ps, ok := s.known[key]; ok {
		return ps, nil
	}
	tokens, past := s.prompt, 0
	if len(p.tokens) > 0 {
		same := 0
		for same < len(p.tokens)-1 && same < len(s.read) && s.read[same] == p.tokens[same] {
			same++
		}
		tokens, past, s.read = p.tokens[same:], len(s.prompt)+same, p.tokens
	}
	l, err := s.m.next(tokens, past)
	if err != nil {
		return nil, err
	}
	s.known[key] = follow(l, p, c.eot(s.m.ctx), 2*s.beam)
	return s.known[key], nil
}

// hopeless says that p can not get worth enough any more, when it gets about as long as the best one.
func (s *search) hopeless(p path) bool {
	return p.score/float64(max(1, len(p.tokens), s.long))+s.extra < s.best-s.margin
}

func (s *search) done(p path, eot int32) {
	if w := p.mean(eot) + s.extra; w > s.best {
		s.best, s.long = w, len(p.tokens)-1
	}
}

// write is the beam search of CTranslate2 (faster-whisper), so the guesses and scores are the same: it goes on until beam sentences are ready.
// Before it, the most likely token is taken every time. That costs nothing extra, because the beam search passes there too, and then it is known early which sentences are hopeless.
func (s *search) write(a Ask) ([]Guess, error) {
	m := s.m
	eot := c.eot(m.ctx)
	s.prompt, s.read, s.known = nil, nil, map[string][]path{}
	if a.Hint != "" {
		h := m.tokens(" " + a.Hint)
		s.prompt = append([]int32{c.prev(m.ctx)}, h[:min(len(h), 200)]...)
	}
	s.prompt = append(s.prompt, c.sot(m.ctx), c.lang(m.ctx, c.langID(a.Lang)), c.transcribe(m.ctx), c.not(m.ctx))
	live, ready, first := []path{{}}, []path(nil), []path(nil)
	weakest := 0.0 // of the words of the first way through
	for p := (path{}); len(p.tokens) < most && !s.hopeless(p); {
		more, err := s.after(p)
		if err != nil {
			return nil, err
		}
		weakest = min(weakest, more[0].score-p.score)
		if p = more[0]; p.tokens[len(p.tokens)-1] == eot {
			s.done(p, eot)
			first = []path{p}
			break
		}
	}
	if len(first) > 0 && s.margin < 100 && weakest > sure { // a sentence that differs would have to win where this one already has a good chance
		live, ready = nil, first
	}
	for step := 1; len(live) > 0 && len(ready) < s.beam; step++ {
		var more []path
		for _, p := range live {
			if s.hopeless(p) {
				continue
			}
			ps, err := s.after(p)
			if err != nil {
				return nil, err
			}
			more = append(more, ps...)
		}
		slices.SortStableFunc(more, func(a, b path) int { return -cmp.Compare(a.score, b.score) })
		live = live[:0:0]
		for i, p := range more[:min(len(more), 2*s.beam)] {
			end := p.tokens[len(p.tokens)-1] == eot
			switch {
			case i < s.beam && (end || step == most):
				if p.mean(eot)+s.extra >= s.best-s.margin { // an end halfway must not take the place of the whole sentence
					ready = append(ready, p)
					s.done(p, eot)
				}
			case !end && len(live) < s.beam:
				live = append(live, p)
			}
		}
	}
	if len(ready) == 0 { // the beam lost it, and found nothing else that is good enough
		ready = first
	}
	var out []Guess
	for _, p := range ready {
		text := ""
		for _, t := range p.tokens {
			if t < eot {
				text += m.piece[t]
			}
		}
		out = append(out, Guess{a.Lang, strings.TrimSpace(strings.ToValidUTF8(text, "")), p.mean(eot), 0, 0})
	}
	slices.SortStableFunc(out, func(a, b Guess) int { return -cmp.Compare(a.Score, b.Score) })
	return out[:min(len(out), s.beam)], nil
}

// follow gives the n most likely ways to go on after p. l: a number for every token.
func follow(l []float32, p path, eot int32, n int) (out []path) {
	l = slices.Clone(l)
	never := float32(math.Inf(-1))
	for i, t := range p.tokens { // saying the same again costs a bit
		if !slices.Contains(p.tokens[:i], t) {
			if l[t] < 0 {
				l[t] *= 1.05
			} else {
				l[t] /= 1.05
			}
		}
	}
	for _, t := range silent {
		l[t] = never
	}
	for t := int(eot) + 1; t < len(l); t++ { // times and languages
		l[t] = never
	}
	if len(p.tokens) == 0 { // not empty, and no space first
		l[220], l[eot] = never, never
	}
	top := slices.Max(l)
	sum := 0.0
	type one struct {
		t int
		l float32
	}
	var best []one // the best n, best first
	for t, x := range l {
		if x == never {
			continue
		}
		if x > top-20 { // the rest is nothing together, and an exponent takes time
			sum += math.Exp(float64(x - top))
		}
		if len(best) < n || x > best[n-1].l {
			at := len(best)
			for at > 0 && best[at-1].l < x {
				at--
			}
			best = slices.Insert(best, at, one{t, x})
			best = best[:min(len(best), n)]
		}
	}
	for _, b := range best {
		out = append(out, path{append(slices.Clone(p.tokens), int32(b.t)), p.score + float64(b.l-top) - math.Log(sum)})
	}
	return
}

// silent are signs that nobody says, such as brackets and music notes: suppress_ids in the settings of the model. For all models with more languages.
var silent = []int32{1, 2, 7, 8, 9, 10, 14, 25, 26, 27, 28, 29, 31, 58, 59, 60, 61, 62, 63, 90, 91, 92, 93, 359, 503, 522, 542, 873, 893, 902, 918, 922, 931, 1350, 1853, 1982, 2460, 2627, 3246, 3253, 3268, 3536, 3846, 3961, 4183, 4667, 6585, 6647, 7273, 9061, 9383, 10428, 10929, 11938, 12033, 12331, 12562, 13793, 14157, 14635, 15265, 15618, 16553, 16604, 18362, 18956, 20075, 21675, 22520, 26130, 26161, 26435, 28279, 29464, 31650, 32302, 32470, 36865, 42863, 47425, 49870, 50254}
