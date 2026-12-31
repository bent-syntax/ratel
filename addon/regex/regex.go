// Package regex finds text with patterns, as Python does: also with (?=...), (?!...), (?<=...), (?<!...) and \1, which the package regexp of Go does not have.
// The work is done by regexp2 (engine), copyright Doug Clark, MIT license.
package regex

import (
	"fmt"
	"strings"
	"unicode/utf8"

	regexp2 "ratel.app/addon/regex/engine"
)

// Re is a pattern that is ready. More tasks can use it at once.
type Re struct {
	find, whole, start *regexp2.Regexp
}

// Match is one place where a pattern fits. At and End count bytes, so text[m.at..m.end] is m.text.
type Match struct {
	Text    string
	At, End int
	m       *regexp2.Match
}

// New reads a pattern. A mistake in it stops the program: a pattern belongs to the program, not to what somebody types (use Quote for that).
func New(pattern string) *Re {
	p := strings.NewReplacer(`\\`, `\\`, `(?P<`, `(?<`, `\Z`, `\z`).Replace(pattern) // the few things that Python writes in another way
	flags := ""
	if strings.HasPrefix(p, "(?i)") {
		flags, p = "(?i)", p[4:]
	}
	one := func(p string) *regexp2.Regexp {
		r, err := regexp2.Compile(p, regexp2.None)
		if err != nil {
			panic(fmt.Sprintf("this pattern is not right: %s: %v", pattern, err))
		}
		return r
	}
	return &Re{one(flags + p), one(flags + `\A(?:` + p + `)\z`), one(flags + `\A(?:` + p + `)`)}
}

// Quote makes a pattern that fits exactly this text.
func Quote(text string) string { return regexp2.Escape(text) }

func first(r *regexp2.Regexp, text string) *Match {
	m, err := r.FindStringMatch(text)
	if err != nil {
		panic(err) // only with a time limit, and there is none
	}
	return match(m, text)
}

func match(m *regexp2.Match, text string) *Match {
	if m == nil {
		return nil
	}
	at := place(text, m.Index)
	return &Match{m.String(), at, at + len(m.String()), m}
}

// place turns a number of characters into a number of bytes.
func place(text string, runes int) (at int) {
	for ; runes > 0; runes-- {
		_, n := utf8.DecodeRuneInString(text[at:])
		at += n
	}
	return
}

// Has says if the pattern fits somewhere in the text (re.search).
func (r *Re) Has(text string) bool { return r.First(text) != nil }

// Is says if the pattern fits the whole text (re.fullmatch).
func (r *Re) Is(text string) bool { return r.Full(text) != nil }

// First gives the first place where the pattern fits, or nil (re.search).
func (r *Re) First(text string) *Match { return first(r.find, text) }

// Full gives the match of the whole text, or nil (re.fullmatch).
func (r *Re) Full(text string) *Match { return first(r.whole, text) }

// Start gives the match at the start of the text, or nil (re.match).
func (r *Re) Start(text string) *Match { return first(r.start, text) }

// All gives every place (re.finditer).
func (r *Re) All(text string) []*Match {
	out := []*Match{}
	m, err := r.find.FindStringMatch(text)
	for ; m != nil && err == nil; m, err = r.find.FindNextMatch(m) {
		out = append(out, match(m, text))
	}
	if err != nil {
		panic(err)
	}
	return out
}

// Sub puts another text in every place. $1 or ${name} is a group, $$ is a dollar sign.
func (r *Re) Sub(text, with string) string {
	s, err := r.find.Replace(text, with, -1, -1)
	if err != nil {
		panic(err)
	}
	return s
}

// Swap puts what f gives in every place (re.sub with a function).
func (r *Re) Swap(text string, f func(*Match) string) string {
	var b strings.Builder
	at := 0
	for _, m := range r.All(text) {
		b.WriteString(text[at:m.At])
		b.WriteString(f(m))
		at = m.End
	}
	return b.String() + text[at:]
}

// Split cuts the text at every place (re.split, for a pattern without groups).
func (r *Re) Split(text string) []string {
	out, at := []string{}, 0
	for _, m := range r.All(text) {
		out = append(out, text[at:m.At])
		at = m.End
	}
	return append(out, text[at:])
}

// Group gives the text of group n; "" when it is not in the match.
func (m *Match) Group(n int) string {
	if g := m.m.GroupByNumber(n); g != nil && len(g.Captures) > 0 {
		return g.String()
	}
	return ""
}

// Name gives the text of the group (?<name>...).
func (m *Match) Name(name string) string {
	if g := m.m.GroupByName(name); g != nil && len(g.Captures) > 0 {
		return g.String()
	}
	return ""
}
