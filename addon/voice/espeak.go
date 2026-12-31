package voice

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"ratel.app/addon/native"
	"ratel.app/addon/purego"
)

// This file asks espeak-ng for the sounds of a text. espeak-ng is one machine with one voice at a time, so all calls go through one lock.

var espeak struct {
	sync.Mutex
	initialize func(output, buffer int32, path string, options int32) int32
	setVoice   func(name string) int32
	sounds     func(text *unsafe.Pointer, kind, how int32) string // moves text to the end of the clause; nil is the end
	named      map[string]bool                                    // for each language: does it say the name of "…"?
}

var start = sync.OnceValue(func() error {
	at, err := native.Path("voice", library)
	if err != nil {
		return err
	}
	data := filepath.Join(filepath.Dir(at), "espeak-ng-data")
	for _, c := range data {
		if c > 126 || len(data) > 150 { // it opens its files with old functions of Windows; the place is at most 160 bytes there
			return fmt.Errorf("espeak-ng cannot read from the folder %s: the name is too long, or has other letters than a to z. Put a folder ratel-addons next to the program", data)
		}
	}
	find, err := open(at)
	if err != nil {
		return err
	}
	for name, f := range map[string]any{"espeak_Initialize": &espeak.initialize, "espeak_SetVoiceByName": &espeak.setVoice, "espeak_TextToPhonemes": &espeak.sounds} {
		p, err := find(name)
		if err != nil {
			return err
		}
		purego.RegisterFunc(f, p)
	}
	espeak.named = map[string]bool{}
	if espeak.initialize(2, 0, data, 0x8000) < 0 { // 2: no loudspeaker; 0x8000: a mistake does not end the program
		return errors.New("espeak-ng cannot read its files. Get them again with: ratel get voice")
	}
	return nil
})

var switches = regexp.MustCompile(`\([^)]+\)`) // (en) around a word of another language

// phonemize gives the sounds of a text, a list for each sentence. The same as phonemize_espeak.py of Piper.
func phonemize(language, text string) ([][]rune, error) {
	if err := start(); err != nil {
		return nil, err
	}
	espeak.Lock()
	defer espeak.Unlock()
	if espeak.setVoice(language) != 0 {
		return nil, fmt.Errorf("espeak-ng does not know the language %s", language)
	}
	language, _, _ = strings.Cut(language, "-")
	if _, ok := espeak.named[language]; !ok {
		espeak.named[language] = false
		clauses(language, "a … a.", func(sounds string, _ int) { // with its name the first clause is longer than "a"
			espeak.named[language] = espeak.named[language] || len(strings.Fields(sounds)) > 1
		})
	}
	var all [][]rune
	var sentence []rune
	clauses(language, strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", ""), func(sounds string, end int) {
		sounds = switches.ReplaceAllString(sounds, "") + marks[end]
		if end&sentenceEnd == 0 {
			sounds += " "
		}
		sentence = append(sentence, []rune(decompose.Replace(sounds))...)
		if end&sentenceEnd != 0 {
			all = append(all, sentence)
			sentence = nil
		}
	})
	if len(sentence) > 0 {
		all = append(all, sentence)
	}
	return all, nil
}

// newer writes the sounds as the espeak-ng in Python's Piper does. That one is a little newer, and since then a sound does not look at the sounds before it
// when it chooses its letter. Two of the sounds that espeak-ng 1.52 does not show tell where that makes a difference: there are two characters 1 in a row then.
func newer(language, sounds string) string {
	sounds = strings.ReplaceAll(sounds, "\x01\x01r", "\x01ɾ") // the r of "%" and "Ingrid"
	if language != "nl" {                                     // there it is only the place where two words became one
		sounds = glide.ReplaceAllString(glide.ReplaceAllString(sounds, "${1}ʲ$2"), "${1}ʲ$2") // "studio"; twice, for two in a row
	}
	if language == "de" {
		sounds = flap.ReplaceAllString(sounds, "r$1") // "drei"
	}
	return strings.ReplaceAll(sounds, "\x01", "")
}

const vowel = "(\x01[ˈˌ]?[aɐɑɒæeəɛɜɪiɔoʊuʌyøœɚʏɵ])"

var glide, flap = regexp.MustCompile("([iɪ]ː?\x01)" + vowel), regexp.MustCompile("ɾ" + vowel)

// decompose is Unicode's NFD for the letters that espeak-ng and people write.
// ponytail: only Latin letters up to U+017F, all others have no id in a voice of espeak-ng.
var decompose = strings.NewReplacer(strings.Fields("À À Á Á Â Â Ã Ã Ä Ä Å Å Ç Ç È È É É Ê Ê Ë Ë Ì Ì Í Í Î Î Ï Ï Ñ Ñ Ò Ò Ó Ó Ô Ô Õ Õ Ö Ö Ù Ù Ú Ú Û Û Ü Ü Ý Ý à à á á â â ã ã ä ä å å ç ç è è é é ê ê ë ë ì ì í í î î ï ï ñ ñ ò ò ó ó ô ô õ õ ö ö ù ù ú ú û û ü ü ý ý ÿ ÿ Ā Ā ā ā Ă Ă ă ă Ą Ą ą ą Ć Ć ć ć Ĉ Ĉ ĉ ĉ Ċ Ċ ċ ċ Č Č č č Ď Ď ď ď Ē Ē ē ē Ĕ Ĕ ĕ ĕ Ė Ė ė ė Ę Ę ę ę Ě Ě ě ě Ĝ Ĝ ĝ ĝ Ğ Ğ ğ ğ Ġ Ġ ġ ġ Ģ Ģ ģ ģ Ĥ Ĥ ĥ ĥ Ĩ Ĩ ĩ ĩ Ī Ī ī ī Ĭ Ĭ ĭ ĭ Į Į į į İ İ Ĵ Ĵ ĵ ĵ Ķ Ķ ķ ķ Ĺ Ĺ ĺ ĺ Ļ Ļ ļ ļ Ľ Ľ ľ ľ Ń Ń ń ń Ņ Ņ ņ ņ Ň Ň ň ň Ō Ō ō ō Ŏ Ŏ ŏ ŏ Ő Ő ő ő Ŕ Ŕ ŕ ŕ Ŗ Ŗ ŗ ŗ Ř Ř ř ř Ś Ś ś ś Ŝ Ŝ ŝ ŝ Ş Ş ş ş Š Š š š Ţ Ţ ţ ţ Ť Ť ť ť Ũ Ũ ũ ũ Ū Ū ū ū Ŭ Ŭ ŭ ŭ Ů Ů ů ů Ű Ű ű ű Ų Ų ų ų Ŵ Ŵ ŵ ŵ Ŷ Ŷ ŷ ŷ Ÿ Ÿ Ź Ź ź ź Ż Ż ż ż Ž Ž ž ž")...)

// ---------- the end of a clause ----------
//
// Python's Piper has a newer espeak-ng, that tells how a clause ended. The official one does not, so this does the same as ReadClause of
// espeak-ng 1.52 (readclause.c, GPL-3) and only gives the end. It keeps the place in the text too: when that is not where espeak-ng is, one of the two is wrong.

const ( // the numbers of espeak-ng: pause, tone, kind
	sentenceEnd = 0x80000
	noSpace     = 0x8000 // no space needed behind it
	inWord      = 0x100000
	speakName   = 0x200000
	none        = 0x4000
	paragraph   = 70 | sentenceEnd
	eof         = 40 | sentenceEnd | 0x10000
	period      = 40 | sentenceEnd
	question    = 40 | 0x2000 | sentenceEnd
	exclamation = 45 | 0x3000 | sentenceEnd
	comma       = 20 | 0x1000 | 0x40000
	colon       = 30 | 0x40000
	semicolon   = 30 | 0x1000 | 0x40000
)

var marks = map[int]string{period: ".", question: "?", exclamation: "!", comma: ",", colon: ":", semicolon: ";"}

var ends = func() map[rune]int {
	m := map[rune]int{}
	for _, x := range []struct {
		chars string
		end   int
	}{
		{"\U000e0021!\u0703\u07f9\u1944\u203c\ufe15\ufe57\U0001e95e\u2755\u2757\u2762\u2763", exclamation},
		{"\U000e002c\U0001f101\U0001f102\U0001f103\U0001f104\U0001f105\U0001f106\U0001f107\U0001f108\U0001f109\U0001f10a,\u055d\u060c\u0702\u07f8\u0f14\u1363\u1802\u1808\u2e32\u2e34\u2e41\ua4fe\ua60d\ua6f5\ufe10\ufe11\ufe50\ufe51\uff64\U0001144d\U0001da87", comma},
		{"\U000e002e\u2488\u2489\u248a\u248b\u248c\u248d\u248e\u248f\u2490\u2491\u2492\u2493\u2494\u2495\u2496\u2497\u2498\u2499\u249a\u249b\U0001f100.\u06d4\u0701\u0704\u1362\u166e\u1803\u1809\u2cf9\u2cfe\u2e33\u2e3c\ua4ff\ua60e\ua6f3\ufe12\ufe52\uff61\U00016af5\U0001bc9f\U0001da88", period},
		{"\U000e003a:\u0706\u0707\u1365\u1366\u1804\ua6f4\ufe13\ufe55\U00012471\U00012472\U0001da8a\u2982", colon},
		{"\U000e003b;\u0387\u061b\u0708\u1364\u204f\u2e35\ua6f6\ufe14\ufe54\U0001da89", semicolon},
		{"\U000e003f?\u037e\u061f\u0709\u1367\u1945\u2047\u2cfa\u2cfb\ua60f\ua6f7\ufe16\ufe56\U00011143\U0001e95f\u2753\u2754", question},
		{"\u0eaf\u1801…\ufe19\u22ee\u22ef\u22f0\u22f1", semicolon | speakName | noSpace},
		{"–—\u2e3a\u2e3b\ufe31\ufe32", semicolon},
		{"¡", semicolon | noSpace},
		{"¿", semicolon | noSpace},
		{"\u055b\u055c", exclamation | inWord},
		{"\u055e", question | inWord},
		{"\u0589\u0964\u0df4\u0f0d\u3002\uff0e", period | noSpace},
		{"\u0700\u0965\u0f0e\u10fb\u1368\u2029", paragraph},
		{"\u3001\uff0c", comma | noSpace},
		{"\uff01", exclamation | noSpace},
		{"\uff1a", colon | noSpace},
		{"\uff1b", semicolon | noSpace},
		{"\uff1f", question | noSpace},
	} {
		for _, c := range x.chars {
			m[c] = x.end
		}
	}
	return m
}()

func endOf(c rune) int {
	if e, ok := ends[c]; ok {
		return e
	}
	return none
}

// reader is where ReadClause is in the text.
type reader struct {
	text string // with the 0 of C at the end, which counts as a character
	at   int
}

var kept rune // a character that was read too early. It stays for the next clause, and for the next text, as in espeak-ng

var drift int // how many times the place in the text was not the same as in espeak-ng; for the test

func (r *reader) done() bool { return kept == 0 && r.at >= len(r.text) }

func (r *reader) next() rune {
	if c := kept; c != 0 {
		kept = 0
		return c
	}
	if r.at >= len(r.text) {
		return 0xFFFD
	}
	c, n := utf8.DecodeRuneInString(r.text[r.at:])
	r.at += n
	if c == 0xFFFD {
		return 0x1A
	}
	return c
}

// clauses gives use the sounds and the end of every clause.
func clauses(language, text string, use func(sounds string, end int)) {
	b := append([]byte(text), 0)
	r := reader{text: string(b)}
	for at := unsafe.Pointer(&b[0]); at != nil; {
		sounds := newer(language, espeak.sounds(&at, 0, 2|1<<8)) // 0: UTF-8; 2: in the international alphabet, with a character 1 between the sounds
		end := r.clause(language)
		here := len(b)
		if at != nil {
			here = int(uintptr(at) - uintptr(unsafe.Pointer(&b[0])))
		}
		if here != r.at {
			drift++
			r.at = here
		}
		use(sounds, end&0xFFFFF)
	}
	runtime.KeepAlive(b)
}

// clause reads to the end of the clause and says how it ended.
func (r *reader) clause(language string) int {
	var c1, before, c2, ahead rune = ' ', ' ', 0, 0
	size, letters, stressed := 0, false, false
	if !r.done() {
		c2 = r.next()
	}
	for !r.done() {
		before2 := before
		before, c1 = c1, c2
		if c2 = ' '; !r.done() {
			c2 = r.next()
		}
		if c1 == 0xAD || c1 == 0x200C && language != "fa" || c1 == 0x640 && language == "fa" { // it does not see these
			continue
		}
		if wordy(c1) {
			letters = true
		} else if stressed {
			stressed = false
			kept, c1, c2 = c2, 0x2C8, ' '
		}
		if c1 == '\n' {
			lines := 0
			for !r.done() && space(c2) {
				if c2 == '\n' {
					lines++
				}
				c2 = r.next()
			}
			if lines > 0 {
				kept = c2
				return paragraph - 30 + 30*min(lines, 3)
			}
		}
		if c1 == '.' && c2 == '.' {
			for !r.done() {
				if ahead = r.next(); ahead != '.' {
					break
				}
				c1, c2 = '…', ' '
			}
			if c1 == '…' {
				c2 = ahead
			} else {
				kept = ahead
			}
		}
		end := endOf(c1)
		if end != none {
			if end&(question|exclamation) != 0 { // of ?!? only the first one counts
				for !r.done() && endOf(c2)&(question|exclamation) != 0 {
					c2 = r.next()
				}
			}
			if end&inWord != 0 {
				stressed = true
				continue
			}
			stop := space(c2) || end&noSpace != 0 || bracket(c2) || c2 == '?' || r.done() || c2 == 1
			if end&speakName != 0 && espeak.named[language] {
				size += 10
				end &^= 0x7000
			}
			if stop {
				lines := 0
				if ahead = c2; space(ahead) {
					for !r.done() && space(ahead) {
						if ahead == '\n' {
							lines++
						}
						ahead = r.next()
					}
				}
				if lines == 0 {
					if c1 == ',' && before == '.' && language == "hu" && digit(before2) && (digit(ahead) || lower(ahead)) {
						c1, stop = 0x2C8, false
					}
					if c1 == '.' {
						if ahead == '\'' && r.peek() == 's' { // u.s.a.'s
							stop = false
						}
						if ordinals[language] && (digit(before) || roman(before) && (roman(before2) || space(before2))) && (!digit(before) || lower(ahead) || ahead == '-') {
							stop = false
						}
						if lower(ahead) && language != "vi" { // the dot of an abbreviation
							stop = false
						}
					}
					if !letters {
						stop = false
						if c1 == '.' {
							c1 = ' '
						}
					}
				}
				if stop {
					kept = ahead
					if lines > 1 {
						if end == question || end == exclamation {
							return end + 35
						}
						return paragraph
					}
					return end
				}
				if !r.done() && space(c2) {
					kept = ahead
				}
			}
		}
		size += utf8.RuneLen(c1)
		if size > 725 && !alpha(c1) && !digit(c1) || size >= 796 { // its buffer is full
			kept = c2
			return none
		}
	}
	return eof
}

func (r *reader) peek() rune {
	if r.at >= len(r.text) {
		return 0
	}
	c, _ := utf8.DecodeRuneInString(r.text[r.at:])
	return c
}

// The languages in which a dot behind a number means "the 2nd".
var ordinals = map[string]bool{"da": true, "de": true, "fi": true, "fo": true, "hu": true, "kl": true, "lt": true, "lv": true, "nl": true, "nb": true, "sl": true}

func roman(c rune) bool { return c == 'I' || c == 'V' || c == 'X' || c == 'L' }
func digit(c rune) bool { return c >= '0' && c <= '9' }
func lower(c rune) bool { return unicode.Is(unicode.Ll, c) || unicode.Is(unicode.Other_Lowercase, c) }
func wordy(c rune) bool {
	return unicode.IsLetter(c) || unicode.IsNumber(c) || unicode.Is(unicode.Other_Alphabetic, c)
}
func alpha(c rune) bool {
	return wordy(c) && !unicode.Is(unicode.Nd, c) && !unicode.Is(unicode.No, c) || c >= 0x300 && c <= 0x36F || c >= 0x3041 && c <= 0xA700
}
func space(c rune) bool {
	return unicode.IsSpace(c) && c != 0xA0 && c != 0x2007 && c != 0x202F
}
func bracket(c rune) bool {
	return c >= 0x2014 && c <= 0x201F || strings.ContainsRune("()[]{}<>\"'`\u00ab\u00bb\u300a\u300b\ue03c", c)
}
