// Package voice makes speech of text, with a voice of Piper (a file .onnx with its .onnx.json; https://huggingface.co/rhasspy/piper-voices).
//
//	let v = voice.open("nl_BE-nathalie-medium.onnx")?
//	let sound = v.make("Dag! Hoe gaat het?")?        // [i16], v.rate numbers a second
//
// Text between [[ and ]] is sounds already, in the international alphabet: "een [[skriːnʃɔt]] van je scherm".
//
// The sounds of a text come from espeak-ng 1.52. That is a separate library under the GPL, version 3 (https://github.com/espeak-ng/espeak-ng):
// "ratel get voice" downloads it, it is not in Ratel. But the part "the end of a clause" of espeak.go was written after its source, so that part is under
// the GPL as well: who gives a program with this addon away, has to follow the GPL.
package voice

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"runtime"
	"strings"
	"unicode/utf8"

	"ratel.app/addon/model"
)

// Voice is a voice that is ready. It stays until the program ends. More tasks can use it at once.
type Voice struct {
	Rate                int     // numbers a second in the sound
	Noise, Slow, Rhythm float64 // as the voice was made: how much every try differs, 2 is twice as slow, and how much the length of the sounds differs
	language            string
	speaker             int // -1: this voice has only one
	ids                 map[string][]int
	clusters            map[string]bool // vowels that are one sound for this voice
	longest             int             // of them, in characters
	model               *model.Model
}

// Open makes a voice ready; its settings are in file + ".json".
func Open(file string) (*Voice, error) {
	b, err := os.ReadFile(file + ".json")
	if err != nil {
		return nil, err
	}
	var c struct {
		Audio struct {
			Rate int `json:"sample_rate"`
		}
		Espeak    struct{ Voice string }
		Kind      string           `json:"phoneme_type"`
		Speakers  int              `json:"num_speakers"`
		Speaker   int              `json:"default_speaker_id"`
		Ids       map[string][]int `json:"phoneme_id_map"`
		Clusters  [][]string       `json:"vowel_clusters"`
		Inference struct {
			Noise  float64 `json:"noise_scale"`
			Slow   float64 `json:"length_scale"`
			Rhythm float64 `json:"noise_w"`
		}
	}
	c.Inference.Noise, c.Inference.Slow, c.Inference.Rhythm = 0.667, 1, 0.8
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s.json: %w", file, err)
	}
	if c.Kind != "" && c.Kind != "espeak" {
		return nil, fmt.Errorf("%s: this voice does not get its sounds from espeak-ng, that is not made for Ratel yet", file)
	}
	if c.Audio.Rate <= 0 || len(c.Ids["^"]) == 0 || len(c.Ids["_"]) == 0 || len(c.Ids["$"]) == 0 {
		return nil, fmt.Errorf("%s.json is not of a voice of Piper", file)
	}
	if c.Speakers < 2 {
		c.Speaker = -1
	}
	v := &Voice{Rate: c.Audio.Rate, Noise: c.Inference.Noise, Slow: c.Inference.Slow, Rhythm: c.Inference.Rhythm, language: c.Espeak.Voice, speaker: c.Speaker, ids: c.Ids, clusters: map[string]bool{}}
	for _, x := range c.Clusters {
		v.clusters[strings.Join(x, "")] = true
		v.longest = max(v.longest, len(x))
	}
	if _, err := phonemize(v.language, ""); err != nil {
		return nil, err
	}
	v.model, err = model.Open(file, max(1, runtime.NumCPU()/2))
	return v, err
}

// Sounds gives what espeak-ng makes of a text in a language ("nl", "en-us"), in the international alphabet: a line for each sentence.
func Sounds(language, text string) (string, error) {
	all, err := phonemize(language, text)
	out := make([]string, len(all))
	for i, s := range all {
		out[i] = string(s)
	}
	return strings.Join(out, "\n"), err
}

// Sounds gives the sounds that this voice will say, a line for each sentence.
func (v *Voice) Sounds(text string) string {
	all, _ := v.phonemize(text) // Open tried it already
	out := make([]string, len(all))
	for i, s := range all {
		out[i] = strings.Join(s, "")
	}
	return strings.Join(out, "\n")
}

// split makes the sounds of a text: a character each, or some vowels together.
func (v *Voice) split(s []rune) (out []string) {
	for len(s) > 0 {
		n := min(v.longest, len(s))
		for n > 1 && !v.clusters[string(s[:n])] {
			n--
		}
		n = max(n, 1)
		out = append(out, string(s[:n]))
		s = s[n:]
	}
	return
}

var block = regexp.MustCompile(`\[\[.*?\]\]`)

// What people type for sounds, and espeak-ng writes in another way.
var typed = strings.NewReplacer("ʤ", "dʒ", "ʧ", "tʃ", "ʦ", "ts", "ʣ", "dz", "ʥ", "dʑ", "ʨ", "tɕ", "g", "ɡ", "'", "ˈ")

// phonemize is PiperVoice.phonemize: a text in turns with [[sounds]].
func (v *Voice) phonemize(text string) ([][]string, error) {
	var parts []string
	last := 0
	for _, at := range block.FindAllStringIndex(text, -1) {
		parts = append(parts, text[last:at[0]], text[at[0]:at[1]])
		last = at[1]
	}
	parts = append(parts, text[last:])
	var all [][]string
	raw := false
	for i, p := range parts {
		if strings.HasPrefix(p, "[[") {
			raw = true
			if len(all) == 0 {
				all = append(all, nil)
			}
			s := &all[len(all)-1]
			if i > 0 && strings.HasSuffix(parts[i-1], " ") && (len(*s) == 0 || (*s)[len(*s)-1] != " ") {
				*s = append(*s, " ")
			}
			inside := []rune(p)
			*s = append(*s, v.split([]rune(typed.Replace(decompose.Replace(strings.TrimSpace(string(inside[2:max(2, len(inside)-2)]))))))...)
			if i < len(parts)-1 && strings.HasPrefix(parts[i+1], " ") {
				*s = append(*s, " ")
			}
			continue
		}
		more, err := phonemize(v.language, p)
		if err != nil {
			return nil, err
		}
		if raw && len(more) > 0 { // it goes on with the sentence of the sounds before it
			all[len(all)-1] = append(all[len(all)-1], v.split(more[0])...)
			more = more[1:]
		}
		for _, s := range more {
			all = append(all, v.split(s))
		}
		raw = false
	}
	if n := len(all); n > 0 && len(all[n-1]) == 0 {
		all = all[:n-1]
	}
	return all, nil
}

func (v *Voice) numbers(sounds []string) []int {
	ids := append(append([]int{}, v.ids["^"]...), v.ids["_"]...)
	for _, c := range sounds {
		if id, ok := v.ids[c]; ok { // a sound that this voice never learned is left out
			ids = append(append(ids, id...), v.ids["_"]...)
		}
	}
	return append(ids, v.ids["$"]...)
}

// Make says a text: Rate numbers a second, one channel. Every sentence is as loud as it can be. Nothing to say gives an empty list.
func (v *Voice) Make(text string) ([]int16, error) {
	out := []int16{}
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "")
	}
	all, err := v.phonemize(text)
	if err != nil {
		return nil, err
	}
	for _, sounds := range all {
		if len(sounds) == 0 {
			continue
		}
		ids := v.numbers(sounds)
		in := make([]model.Tensor, len(v.model.Inputs))
		for i, name := range v.model.Inputs {
			switch name {
			case "input":
				in[i] = model.Ints(ids, 1, len(ids))
			case "input_lengths":
				in[i] = model.Ints([]int{len(ids)}, 1)
			case "scales":
				in[i] = model.Floats([]float32{float32(v.Noise), float32(v.Slow), float32(v.Rhythm)}, 3)
			case "sid":
				in[i] = model.Ints([]int{max(0, v.speaker)}, 1)
			default:
				return nil, errors.New("this model is not a voice of Piper: it wants " + name)
			}
		}
		res, err := v.model.Run(in...)
		if err != nil {
			return nil, err
		}
		if len(res) == 0 {
			return nil, errors.New("this voice gave no sound")
		}
		most := float32(0)
		for _, x := range res[0].F {
			most = max(most, float32(math.Abs(float64(x))))
		}
		for _, x := range res[0].F {
			if most < 1e-8 {
				x = 0
			} else {
				x /= most
			}
			out = append(out, int16(max(-1, min(1, x))*32767))
		}
	}
	return out, nil
}
