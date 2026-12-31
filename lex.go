package main

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Pos is a place in the source: which file, which line.
type Pos struct {
	File *Source
	Line int
}

type Source struct {
	Name string // as shown to the user, relative to the main file
	Text string
}

// Err is a mistake in the user's program. The compiler panics with it; compile() catches it.
type Err struct {
	Pos Pos
	Msg string
}

func fail(p Pos, f string, a ...any) { panic(Err{p, fmt.Sprintf(f, a...)}) }

type Kind int

const (
	EOF Kind = iota
	NL
	IDENT
	KEYWORD
	INT
	FLOAT
	STR // Parts holds the pieces
	OP
)

type Token struct {
	Kind  Kind
	Text  string
	Parts []Part
	Pos   Pos
	Space bool // white space in front of it
}

// Part of a string: plain text, or the source of an expression between { }.
type Part struct {
	Text   string
	Expr   string
	Pos    Pos
	Digits string // "2" in {price:.2}
}

var keywords = map[string]bool{}

func init() {
	for _, k := range strings.Fields("fn let mut struct enum impl trait use test if else match while for in return break continue fail assert catch true false nil parallel requires ensures") {
		keywords[k] = true
	}
}

var ops = strings.Fields("... <<= >>= -> => .. == != <= >= && || += -= *= /= %= << >> + - * / % = < > ! ? & | ^ ( ) [ ] { } , : ; .")

type lexer struct {
	src  *Source
	s    string
	i    int
	line int
	out  []Token
	open []byte // brackets that are open: a line break inside ( or [ means nothing
	at   []Pos  // where they are
	deep int    // > 0: in a text inside the { } of another text
}

// mark is in every Go name that Ratel makes itself, so that it never is a name of the program too.
const mark = "ǃ"

func letter(r rune) bool { return r == '_' || unicode.IsLetter(r) && string(r) != mark }

func (l *lexer) pos() Pos { return Pos{l.src, l.line} }

func lex(src *Source, text string, line int) []Token {
	l := &lexer{src: src, s: text, line: line}
	for l.step() {
	}
	l.add(NL, "\n")
	l.add(EOF, "end of file")
	return l.out
}

func (l *lexer) add(k Kind, t string) { l.out = append(l.out, Token{Kind: k, Text: t, Pos: l.pos()}) }

func (l *lexer) step() bool {
	space := false
	for l.i < len(l.s) {
		c := l.s[l.i]
		if c == '\n' {
			if n := len(l.open); n == 0 || l.open[n-1] == '{' {
				if len(l.out) > 0 && l.out[len(l.out)-1].Kind != NL {
					l.add(NL, "\n")
				}
			}
			l.line++
			l.i++
		} else if c == ' ' || c == '\t' || c == '\r' {
			l.i++
		} else if strings.HasPrefix(l.s[l.i:], "\ufeff") {
			l.i += 3
		} else if strings.HasPrefix(l.s[l.i:], "//") {
			for l.i < len(l.s) && l.s[l.i] != '\n' {
				l.i++
			}
		} else if strings.HasPrefix(l.s[l.i:], "/*") {
			end := strings.Index(l.s[l.i+2:], "*/")
			if end < 0 {
				fail(l.pos(), "this comment has no end: */ is missing")
			}
			l.line += strings.Count(l.s[l.i:l.i+2+end], "\n")
			l.i += end + 4
		} else {
			break
		}
		space = true
	}
	if l.i >= len(l.s) {
		if n := len(l.open); n > 0 {
			fail(l.at[n-1], "this %q is never closed", l.open[n-1])
		}
		return false
	}
	p, start, c := l.pos(), l.i, l.s[l.i]
	r, size := utf8.DecodeRuneInString(l.s[l.i:])
	emit := func(k Kind) {
		l.out = append(l.out, Token{Kind: k, Text: l.s[start:l.i], Pos: p, Space: space})
	}
	switch {
	case letter(r):
		for l.i < len(l.s) {
			r, size = utf8.DecodeRuneInString(l.s[l.i:])
			if !letter(r) && !unicode.IsDigit(r) {
				break
			}
			l.i += size
		}
		if keywords[l.s[start:l.i]] {
			emit(KEYWORD)
		} else {
			emit(IDENT)
		}
	case c >= '0' && c <= '9':
		l.number(emit)
	case c == '"':
		l.i++
		parts := l.str()
		l.out = append(l.out, Token{Kind: STR, Text: l.s[start:l.i], Parts: parts, Pos: p, Space: space})
	case c == '`':
		end := strings.IndexByte(l.s[l.i+1:], '`')
		if end < 0 {
			fail(p, "this text has no end: ` is missing")
		}
		t := strings.ReplaceAll(l.s[l.i+1:l.i+1+end], "\r\n", "\n")
		l.i += end + 2
		l.line += strings.Count(t, "\n")
		l.out = append(l.out, Token{Kind: STR, Text: l.s[start:l.i], Parts: []Part{{Text: t, Pos: p}}, Pos: p, Space: space})
	default:
		for _, o := range ops {
			if strings.HasPrefix(l.s[l.i:], o) {
				l.i += len(o)
				emit(OP)
				l.bracket(o, p)
				return true
			}
		}
		fail(p, "I don't know the character %q", r)
	}
	return true
}

func (l *lexer) bracket(o string, p Pos) {
	switch o {
	case "(", "[", "{":
		l.open, l.at = append(l.open, o[0]), append(l.at, p)
	case ")", "]", "}":
		n := len(l.open)
		want := map[string]byte{")": '(', "]": '[', "}": '{'}[o]
		if n == 0 {
			fail(p, "this %q closes nothing", o[0])
		}
		if l.open[n-1] != want {
			fail(p, "%q does not match the %q of line %d, that is still open", o[0], l.open[n-1], l.at[n-1].Line)
		}
		l.open, l.at = l.open[:n-1], l.at[:n-1]
	}
}

func (l *lexer) number(emit func(Kind)) {
	digits := func(ok string) {
		for l.i < len(l.s) && (strings.IndexByte(ok, l.s[l.i]) >= 0 || l.s[l.i] == '_') {
			l.i++
		}
	}
	const dec = "0123456789"
	p, k := l.pos(), INT
	if strings.HasPrefix(l.s[l.i:], "0x") || strings.HasPrefix(l.s[l.i:], "0b") {
		l.i += 2
		digits(dec + "abcdefABCDEF")
	} else {
		start := l.i
		digits(dec)
		if l.i-start > 1 && l.s[start] == '0' {
			fail(p, "a number cannot start with 0")
		}
		if l.i+1 < len(l.s) && l.s[l.i] == '.' && l.s[l.i+1] >= '0' && l.s[l.i+1] <= '9' {
			l.i++
			digits(dec)
			k = FLOAT
		}
		if l.i < len(l.s) && (l.s[l.i] == 'e' || l.s[l.i] == 'E') {
			l.i++
			if l.i < len(l.s) && (l.s[l.i] == '-' || l.s[l.i] == '+') {
				l.i++
			}
			digits(dec)
			k = FLOAT
		}
	}
	if l.i < len(l.s) && unicode.IsLetter(rune(l.s[l.i])) {
		fail(p, "a letter right after a number")
	}
	emit(k)
}

// str reads the rest of a "text", with the { } parts in it.
func (l *lexer) str() []Part {
	p, parts, b := l.pos(), []Part{}, strings.Builder{}
	flush := func() {
		if b.Len() > 0 {
			parts = append(parts, Part{Text: b.String(), Pos: l.pos()})
			b.Reset()
		}
	}
	for {
		if l.i >= len(l.s) || l.s[l.i] == '\n' {
			if l.deep > 0 {
				fail(p, "a { in this text is never closed. Write \\{ for the character itself")
			}
			fail(p, "this text has no end: \" is missing (use ` for text of more than one line)")
		}
		c := l.s[l.i]
		l.i++
		switch c {
		case '"':
			flush()
			return parts
		case '\\':
			if l.i >= len(l.s) {
				continue
			}
			e := l.s[l.i]
			l.i++
			at := strings.IndexByte(`nrt0"\{}`, e)
			if at < 0 {
				fail(p, "\\%c is not a known escape (known: \\n \\r \\t \\0 \\\" \\\\ \\{ \\})", e)
			}
			b.WriteByte("\n\r\t\x00\"\\{}"[at])
		case '}':
			fail(p, "a } without {. Write \\} for the character itself")
		case '{':
			flush()
			start, depth := l.i, 1
			for depth > 0 {
				if l.i >= len(l.s) || l.s[l.i] == '\n' {
					fail(p, "a { in this text is never closed. Write \\{ for the character itself")
				}
				switch l.s[l.i] {
				case '{':
					depth++
				case '}':
					depth--
				case '"':
					l.i++
					l.deep++
					l.str()
					l.deep--
					l.i--
				case '`':
					l.i += max(0, strings.IndexByte(l.s[l.i+1:], '`')+1)
				}
				l.i++
			}
			e, digits := l.s[start:l.i-1], ""
			if at := strings.LastIndex(e, ":."); at > 0 && at+2 < len(e) && strings.Trim(e[at+2:], "0123456789") == "" {
				e, digits = e[:at], e[at+2:]
			}
			if strings.TrimSpace(e) == "" {
				fail(p, "nothing between { and }. Write \\{ for the character itself")
			}
			parts = append(parts, Part{Expr: e, Pos: l.pos(), Digits: digits})
		default:
			b.WriteByte(c)
		}
	}
}
