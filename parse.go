package main

import (
	"strings"
	"unicode"
)

type parser struct {
	t      []Token
	i      int
	noLit  bool // in the head of if, while, for and match a { starts the block
	source *Source
}

func (p *parser) cur() Token { return p.t[p.i] }
func (p *parser) peek(n int) Token {
	if p.i+n >= len(p.t) {
		return p.t[len(p.t)-1]
	}
	return p.t[p.i+n]
}
func (p *parser) next() Token {
	t := p.t[p.i]
	if t.Kind != EOF {
		p.i++
	}
	return t
}

// is: the next token is this operator or keyword.
func (p *parser) is(text string) bool {
	t := p.cur()
	return (t.Kind == OP || t.Kind == KEYWORD) && t.Text == text
}
func (p *parser) got(text string) bool {
	if p.is(text) {
		p.next()
		return true
	}
	return false
}
func (p *parser) lines() {
	for p.cur().Kind == NL || p.is(";") {
		p.next()
	}
}

// after skips line breaks when the next real token is one of these, as in "}\nelse {".
func (p *parser) after(texts ...string) bool {
	n := 0
	for p.peek(n).Kind == NL {
		n++
	}
	t := p.peek(n)
	for _, x := range texts {
		if (t.Kind == OP || t.Kind == KEYWORD) && t.Text == x {
			p.i += n
			return true
		}
	}
	return false
}

func show(t Token) string {
	switch t.Kind {
	case NL:
		return "the end of the line"
	case EOF:
		return "the end of the file"
	}
	return "`" + t.Text + "`"
}

func (p *parser) want(text, where string) Token {
	if !p.is(text) {
		fail(p.cur().Pos, "`%s` expected %s, but here is %s", text, where, show(p.cur()))
	}
	return p.next()
}

func (p *parser) name(what string) Token {
	t := p.cur()
	if t.Kind == KEYWORD {
		fail(t.Pos, "%s expected, but `%s` is a word of the language", what, t.Text)
	}
	if t.Kind != IDENT {
		fail(t.Pos, "%s expected, but here is %s", what, show(t))
	}
	return p.next()
}

func (p *parser) endOfStmt() {
	if p.cur().Kind == NL || p.is(";") || p.cur().Kind == EOF {
		p.lines()
	} else if !p.is("}") {
		fail(p.cur().Pos, "I expected the end of the line, but here is %s", show(p.cur()))
	}
}

// list reads items up to the closing bracket, with commas (and line breaks) in between.
func (p *parser) list(end string, item func()) {
	p.lines()
	for !p.got(end) {
		item()
		p.lines()
		if !p.got(",") && !p.is(end) {
			fail(p.cur().Pos, "`,` or `%s` expected, but here is %s", end, show(p.cur()))
		}
		p.lines()
	}
}

// ---------- the outside of a program ----------

func parse(src *Source, prog *Program) {
	p := &parser{t: lex(src, src.Text, 1), source: src}
	for p.lines(); p.cur().Kind != EOF; p.lines() {
		t := p.cur()
		switch {
		case p.got("use"):
			s := p.cur()
			if s.Kind != STR || len(s.Parts) != 1 || s.Parts[0].Expr != "" {
				fail(t.Pos, "use needs a name in quotes, for example: use \"strings\" or use \"./tools.ratel\"")
			}
			p.next()
			prog.Uses = append(prog.Uses, Use{s.Parts[0].Text, t.Pos})
		case p.is("fn"):
			prog.Fns = append(prog.Fns, p.fn(true, true))
		case p.got("struct"):
			s := &Struct{Name: p.name("the name of the struct").Text, Pos: t.Pos}
			p.noGenerics()
			p.want("{", "after the name of the struct")
			s.Fields = p.fields("}")
			prog.Structs = append(prog.Structs, s)
		case p.got("enum"):
			e := &Enum{Name: p.name("the name of the enum").Text, Pos: t.Pos}
			p.noGenerics()
			p.want("{", "after the name of the enum")
			p.list("}", func() {
				n := p.name("the name of a variant")
				v := &Variant{Name: n.Text, Enum: e, Pos: n.Pos}
				if p.got("(") {
					v.Fields = p.fields(")")
				}
				e.Variants = append(e.Variants, v)
			})
			if len(e.Variants) == 0 {
				fail(e.Pos, "an enum needs at least one variant")
			}
			prog.Enums = append(prog.Enums, e)
		case p.got("trait"):
			r := &Trait{Name: p.name("the name of the trait").Text, Pos: t.Pos}
			p.want("{", "after the name of the trait")
			for p.lines(); !p.got("}"); p.lines() {
				f := p.fn(false, false)
				if !f.Self {
					fail(f.Pos, "a function in a trait starts with self: fn %s(self)", f.Name)
				}
				r.Methods = append(r.Methods, f)
			}
			prog.Traits = append(prog.Traits, r)
		case p.got("impl"):
			n := p.name("the name of a struct or enum")
			p.noGenerics()
			p.want("{", "after the name")
			for p.lines(); !p.got("}"); p.lines() {
				f := p.fn(true, false)
				f.Recv = n.Text
				if !f.Self {
					fail(f.Pos, "a function in impl starts with self: fn %s(self). Put a function without self outside impl", f.Name)
				}
				prog.Fns = append(prog.Fns, f)
			}
		case p.is("let"):
			l := p.stmt().(*Let)
			if len(l.Names) != 1 {
				fail(l.Pos, "outside a function, let takes one name")
			}
			prog.Lets = append(prog.Lets, l)
		case p.got("test"):
			s := p.next()
			if s.Kind != STR || len(s.Parts) != 1 || s.Parts[0].Expr != "" {
				fail(t.Pos, "a test needs a name: test \"adding works\" { ... }")
			}
			prog.Tests = append(prog.Tests, &Test{s.Parts[0].Text, p.block("after the name of the test"), t.Pos})
		default:
			fail(t.Pos, "here I expect fn, let, struct, enum, impl, trait, test or use, not %s. Statements belong inside fn main() { ... }", show(t))
		}
		if p.cur().Kind != NL && p.cur().Kind != EOF {
			p.endOfStmt()
		}
	}
}

func (p *parser) noGenerics() {
	if p.is("<") {
		fail(p.cur().Pos, "only functions can have <type names>, not structs or enums (yet)")
	}
}

func (p *parser) fields(end string) (out []Param) {
	p.list(end, func() {
		n := p.name("a name")
		p.want(":", "and then the type, as in name: str")
		for _, f := range out {
			if f.Name == n.Text {
				fail(n.Pos, "%s is in here twice", n.Text)
			}
		}
		out = append(out, Param{Name: n.Text, Type: p.typ(), Pos: n.Pos})
	})
	return
}

func (p *parser) fn(body, generic bool) *Fn {
	f := &Fn{Pos: p.want("fn", "here").Pos}
	f.Name = p.name("the name of the function").Text
	if p.is("<") && !generic {
		fail(f.Pos, "only functions outside impl and trait can have <type names>")
	}
	if p.got("<") {
		p.list(">", func() {
			n, c := p.name("a type name").Text, "any"
			if p.got(":") {
				c = p.name("number, ord, eq or any").Text
			}
			f.Generics = append(f.Generics, [2]string{n, c})
		})
	}
	p.params(f, true)
	if p.got("->") {
		f.Ret = p.result()
	}
	for p.after("requires", "ensures") {
		k := p.next()
		p.want("{", "after "+k.Text)
		p.lines()
		from := p.i
		c := Clause{Cond: p.free(p.expr), Pos: k.Pos}
		c.Text = p.text(from)
		p.lines()
		p.want("}", "after the condition (one condition per "+k.Text+")")
		if k.Text == "requires" {
			f.Requires = append(f.Requires, c)
		} else {
			f.Ensures = append(f.Ensures, c)
		}
	}
	if body {
		p.after("{")
		f.Body = p.block("around the body of the function")
	}
	return f
}

// text is the source between a token and here, for messages.
func (p *parser) text(from int) string {
	b := strings.Builder{}
	for i, t := range p.t[from:p.i] {
		if t.Space && i > 0 {
			b.WriteByte(' ')
		}
		if t.Kind != NL {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

func (p *parser) params(f *Fn, self bool) {
	p.want("(", "after the name of the function")
	p.list(")", func() {
		mut, n := p.got("mut"), p.name("the name of a parameter")
		if n.Text == "self" && self {
			if len(f.Params) > 0 || f.Self {
				fail(n.Pos, "self comes first, once")
			}
			f.Self, f.MutSelf = true, mut
			return
		}
		p.want(":", "and then the type, as in name: str")
		for _, x := range f.Params {
			if x.Name == n.Text {
				fail(n.Pos, "%s is in here twice", n.Text)
			}
		}
		f.Params = append(f.Params, Param{n.Text, p.typ(), mut, n.Pos})
	})
}

// result is a type behind ->, that can end with ! or be only !.
func (p *parser) result() *Type {
	if t := p.cur(); p.got("!") {
		return &Type{Kind: "none", Fails: true, Pos: t.Pos}
	}
	t := p.typ()
	if p.got("!") {
		t.Fails = true
	}
	return t
}

func (p *parser) typ() *Type {
	t := p.cur()
	switch {
	case p.got("["):
		a := p.typ()
		p.want("]", "after the type of the items")
		return &Type{Kind: "list", A: a, Pos: t.Pos}
	case p.got("{"):
		a := p.typ()
		p.want(":", "between the type of the key and of the value")
		b := p.typ()
		p.want("}", "after the types")
		return &Type{Kind: "map", A: a, B: b, Pos: t.Pos}
	case p.got("&"):
		return &Type{Kind: "ref", A: p.typ(), Pos: t.Pos}
	case p.got("fn"):
		f := &Type{Kind: "fn", Pos: t.Pos}
		p.want("(", "after fn")
		p.list(")", func() { f.Params = append(f.Params, p.typ()) })
		if p.got("->") {
			f.B = p.result()
		}
		return f
	}
	n := p.name("a type").Text
	for p.is(".") {
		p.next()
		n += "." + upper(p.name("a type").Text)
	}
	ty := &Type{Kind: "name", Name: n, Pos: t.Pos}
	if strings.Contains(n, ".") && p.got("<") { // a type of a Go package that needs types: task.Queue<int>
		p.list(">", func() { ty.Params = append(ty.Params, p.typ()) })
	}
	return ty
}

// ---------- statements ----------

func (p *parser) block(where string) *Block {
	p.want("{", where)
	b, keep := &Block{}, p.noLit
	p.noLit = false
	for p.lines(); !p.is("}"); {
		if p.cur().Kind == EOF {
			fail(p.cur().Pos, "`}` is missing")
		}
		b.Stmts = append(b.Stmts, p.stmt())
		p.endOfStmt()
	}
	b.End = p.next().Pos
	p.noLit = keep
	return b
}

// head reads the expression in front of a block; free reads one where { } may be data again.
func (p *parser) head() Expr {
	keep := p.noLit
	p.noLit = true
	e := p.expr()
	p.noLit = keep
	return e
}
func (p *parser) free(f func() Expr) Expr {
	keep := p.noLit
	p.noLit = false
	e := f()
	p.noLit = keep
	return e
}

func (p *parser) stmt() Stmt {
	t := p.cur()
	at := t.Pos
	switch {
	case p.got("let"):
		l := &Let{Pos: at, Mut: p.got("mut")}
		for {
			l.Names = append(l.Names, p.name("a name").Text)
			if !p.got(",") {
				break
			}
		}
		if p.got(":") {
			l.Type = p.typ()
		}
		p.want("=", "after the name: a variable always gets a value")
		p.skipNL()
		l.Val = p.expr()
		return l
	case p.got("return"):
		r := &Return{Pos: at}
		if p.cur().Kind != NL && !p.is("}") && !p.is(";") && !p.is(",") {
			r.X = p.expr()
		}
		return r
	case p.got("break"):
		return &Break{at}
	case p.got("continue"):
		return &Continue{at}
	case p.got("while"):
		return &While{at, p.head(), p.block("after the condition")}
	case p.is("for") || p.is("parallel"):
		f := &For{Pos: at, Parallel: p.got("parallel")}
		p.want("for", "after parallel")
		if p.is("mut") {
			fail(p.cur().Pos, "the name of a loop is a copy of the item. To change the list: for i, x in list { list[i] = ... }")
		}
		f.Name = p.name("a name").Text
		if p.got(",") {
			f.Index, f.Name = f.Name, p.name("a name").Text
		}
		p.want("in", "after the name")
		f.Over = p.head()
		if p.got("..") {
			f.To = p.head()
			if f.Index != "" {
				fail(at, "a range gives one number: for %s in ...", f.Name)
			}
		}
		f.Body = p.block("after what the loop goes over")
		return f
	case p.got("fail"):
		return &Fail{at, p.expr()}
	case p.got("assert"):
		from := p.i
		x := p.expr()
		return &Assert{at, x, p.text(from)}
	case p.is("{") && !p.mapAhead():
		return &Inner{at, p.block("here")}
	case t.Kind == IDENT && (t.Text == "go" || t.Text == "spawn" || t.Text == "async" || t.Text == "defer") && (p.peek(1).Kind == IDENT || p.peek(1).Text == "{"):
		fail(at, "Ratel has no %s. For work in the background: use \"time\" and time.afterFunc(0, fn() { ... }). For many things at once: parallel for", t.Text)
	}
	x := p.expr()
	for _, op := range []string{"=", "+=", "-=", "*=", "/=", "%="} {
		if p.got(op) {
			p.skipNL()
			return &Assign{at, x, op, p.expr()}
		}
	}
	return &ExprStmt{at, x}
}

// mapAhead: the { that comes now starts a map such as {"a": 1}, not a block.
func (p *parser) mapAhead() bool {
	n, depth := 1, 0
	for p.peek(n).Kind == NL {
		n++
	}
	for ; ; n++ {
		t := p.peek(n)
		switch {
		case t.Kind == NL || t.Kind == EOF || t.Kind == KEYWORD && t.Text != "true" && t.Text != "false":
			return false
		case t.Kind != OP:
		case t.Text == "(" || t.Text == "[" || t.Text == "{":
			depth++
		case t.Text == ")" || t.Text == "]" || t.Text == "}":
			if depth--; depth < 0 {
				return false
			}
		case t.Text == ":" && depth == 0:
			return true
		}
	}
}

func (p *parser) skipNL() {
	for p.cur().Kind == NL {
		p.next()
	}
}

// ---------- expressions ----------

var level = map[string]int{"||": 1, "&&": 2, "==": 3, "!=": 3, "<": 3, "<=": 3, ">": 3, ">=": 3,
	"+": 4, "-": 4, "|": 4, "^": 4, "*": 5, "/": 5, "%": 5, "<<": 5, ">>": 5, "&": 5}

func (p *parser) expr() Expr {
	e := p.binary(1)
	for p.after("catch") {
		c := &Catch{Pos: p.next().Pos, X: e, Name: "_"}
		if p.cur().Kind == IDENT {
			c.Name = p.next().Text
		}
		c.Body = p.block("after catch")
		e = c
	}
	return e
}

func (p *parser) binary(min int) Expr {
	l := p.unary()
	for {
		t := p.cur()
		n := level[t.Text]
		if t.Kind != OP || n < min {
			return l
		}
		p.next()
		p.skipNL()
		r := p.binary(n + 1)
		if b, ok := l.(*Binary); ok && n == 3 && level[b.Op] == 3 && !p.paren(b) {
			fail(t.Pos, "two comparisons in a row: write a < b && b < c")
		}
		l = &Binary{t.Pos, t.Text, l, r}
	}
}

var parens = map[Expr]bool{}

func (p *parser) paren(e Expr) bool { return parens[e] }

func (p *parser) unary() Expr {
	t := p.cur()
	for _, op := range []string{"-", "!", "&", "*"} {
		if p.got(op) {
			return &Unary{t.Pos, op, p.unary()}
		}
	}
	return p.postfix(p.primary())
}

func (p *parser) postfix(e Expr) Expr {
	for {
		t := p.cur()
		switch {
		case p.got("("):
			c := &Call{Pos: t.Pos, Fn: e}
			p.free(func() Expr {
				p.list(")", func() {
					if c.Spread {
						fail(p.cur().Pos, "nothing can come behind ...")
					}
					if m := p.cur(); p.got("mut") {
						c.Args = append(c.Args, &MutArg{m.Pos, p.expr()})
					} else {
						c.Args = append(c.Args, p.expr())
						c.Spread = p.got("...")
					}
				})
				return nil
			})
			e = c
		case p.got("["):
			e = p.free(func() Expr {
				var lo Expr
				if !p.is("..") {
					lo = p.expr()
				}
				if p.got("..") {
					var hi Expr
					if !p.is("]") {
						hi = p.expr()
					}
					p.want("]", "after the range")
					return &Slice{t.Pos, e, lo, hi}
				}
				p.want("]", "after the index")
				return &Index{t.Pos, e, lo}
			})
		case p.got("?"):
			e = &Try{t.Pos, e}
		case p.after("."):
			p.next()
			n := p.cur()
			if n.Kind == KEYWORD { // regexp.match and the like
				p.next()
			} else {
				p.name("a name after the dot")
			}
			e = &Field{n.Pos, e, n.Text}
		default:
			return e
		}
	}
}

func (p *parser) primary() Expr {
	t := p.cur()
	switch t.Kind {
	case INT, FLOAT:
		p.next()
		return &Lit{t.Pos, t.Kind, t.Text}
	case STR:
		p.next()
		return p.interp(t)
	case IDENT:
		p.next()
		if p.is("{") && p.noLit && p.peek(1).Kind == IDENT && p.peek(2).Kind == OP && p.peek(2).Text == ":" {
			fail(t.Pos, "put ( ) around %s{ ... } here, because a { starts the block", t.Text)
		}
		if p.is("{") && !p.noLit {
			return p.structLit(&Type{Kind: "name", Name: t.Text, Pos: t.Pos})
		}
		if p.is(".") && p.peek(1).Kind == IDENT && p.peek(2).Text == "{" && p.peek(2).Kind == OP && !p.noLit {
			p.next()
			return p.structLit(&Type{Kind: "name", Name: t.Text + "." + upper(p.next().Text), Pos: t.Pos})
		}
		return &Ident{t.Pos, t.Text}
	}
	switch {
	case p.is("true") || p.is("false") || p.is("nil"):
		p.next()
		return &Lit{t.Pos, KEYWORD, t.Text}
	case p.got("("):
		e := p.free(p.expr)
		p.want(")", "here")
		parens[e] = true
		return e
	case p.got("["):
		l := &List{Pos: t.Pos}
		p.free(func() Expr { p.list("]", func() { l.Items = append(l.Items, p.expr()) }); return nil })
		return l
	case p.is("{") && !p.noLit:
		p.next()
		m := &Map{Pos: t.Pos}
		p.free(func() Expr {
			p.list("}", func() {
				m.Keys = append(m.Keys, p.expr())
				p.want(":", "between key and value")
				p.skipNL()
				m.Vals = append(m.Vals, p.expr())
			})
			return nil
		})
		return m
	case p.got("if"):
		e := &If{Pos: t.Pos, Cond: p.head()}
		e.Then = p.block("after the condition")
		if p.after("else") {
			p.next()
			if p.is("if") {
				at := p.cur().Pos
				e.Else = &Block{Stmts: []Stmt{&ExprStmt{at, p.primary()}}, End: at}
			} else {
				e.Else = p.block("after else")
			}
		}
		return e
	case p.got("match"):
		m := &Match{Pos: t.Pos, X: p.head()}
		p.want("{", "after the value")
		p.free(func() Expr { p.arms(m); return nil })
		return m
	case p.got("fn"):
		f := &Fn{Pos: t.Pos, Name: "fn"}
		p.params(f, false)
		for _, x := range f.Params {
			if x.Mut {
				fail(x.Pos, "a function without a name cannot have a mut parameter")
			}
		}
		if p.got("->") {
			f.Ret = p.result()
		}
		f.Body = p.block("around the body of the function")
		return &Lambda{t.Pos, f}
	}
	if p.is("{") && p.mapAhead() {
		fail(t.Pos, "put ( ) around the map here, because a { starts the block")
	}
	fail(t.Pos, "a value expected, but here is %s", show(t))
	return nil
}

// arms reads the arms of a match: pattern | pattern => value or block. A block needs no comma.
func (p *parser) arms(m *Match) {
	for p.lines(); !p.got("}"); {
		a := Arm{Pos: p.cur().Pos}
		for {
			t := p.cur()
			if t.Kind == IDENT && t.Text == "_" {
				p.next()
				if len(a.Pats) > 0 || p.is("|") {
					fail(t.Pos, "_ stands alone: it fits everything")
				}
				break
			}
			a.Pats = append(a.Pats, p.binaryPattern())
			if !p.got("|") {
				break
			}
			p.skipNL()
		}
		p.want("=>", "after the pattern")
		p.skipNL()
		if p.is("{") && !p.mapAhead() {
			a.Body = p.block("here")
		} else {
			s := p.stmt()
			a.Body = &Block{Stmts: []Stmt{s}, End: s.At()}
			if !p.is(",") && !p.is("}") && p.cur().Kind != NL {
				p.endOfStmt()
			}
		}
		p.got(",")
		p.lines()
		m.Arms = append(m.Arms, a)
	}
}

func (p *parser) binaryPattern() Expr {
	t := p.cur()
	if p.got("-") {
		x := p.primary()
		if l, ok := x.(*Lit); !ok || l.Kind != INT && l.Kind != FLOAT {
			fail(t.Pos, "a number expected after -")
		}
		return &Unary{t.Pos, "-", x}
	}
	keep := p.noLit
	p.noLit = true
	e := p.postfix(p.primary())
	p.noLit = keep
	switch x := e.(type) {
	case *Lit, *Ident:
		return e
	case *Call:
		if _, ok := x.Fn.(*Ident); ok {
			for _, a := range x.Args {
				if _, ok := a.(*Ident); !ok {
					fail(a.At(), "only names between the ( ) of a pattern, as in Circle(r)")
				}
			}
			return e
		}
	}
	fail(t.Pos, "a pattern is a variant like Circle(r), a number, a text or _")
	return nil
}

func (p *parser) structLit(t *Type) Expr {
	s := &StructLit{Pos: t.Pos, Type: t}
	p.want("{", "here")
	p.free(func() Expr {
		p.list("}", func() {
			n := p.name("the name of a field")
			var v Expr = &Ident{n.Pos, n.Text} // Point{x, y} is short for Point{x: x, y: y}
			if p.got(":") {
				p.skipNL()
				v = p.expr()
			}
			s.Names, s.Vals = append(s.Names, n.Text), append(s.Vals, v)
		})
		return nil
	})
	return s
}

func (p *parser) interp(t Token) Expr {
	if len(t.Parts) == 0 {
		return &Lit{t.Pos, STR, ""}
	}
	if len(t.Parts) == 1 && t.Parts[0].Expr == "" {
		return &Lit{t.Pos, STR, t.Parts[0].Text}
	}
	s := &Interp{Pos: t.Pos}
	for _, x := range t.Parts {
		if x.Expr == "" {
			s.Parts, s.Digits = append(s.Parts, &Lit{x.Pos, STR, x.Text}), append(s.Digits, "")
			continue
		}
		in := &parser{t: lex(p.source, x.Expr, x.Pos.Line), source: p.source}
		e := in.expr()
		if in.lines(); in.cur().Kind != EOF {
			fail(x.Pos, "I do not understand %s inside { } in this text", show(in.cur()))
		}
		s.Parts, s.Digits = append(s.Parts, e), append(s.Digits, x.Digits)
	}
	return s
}

// upper gives the name in Go: only names with a capital can be seen by Go's own packages.
func upper(s string) string {
	r := []rune(s)
	if r[0] = unicode.ToUpper(r[0]); !unicode.IsUpper(r[0]) {
		return "X" + mark + s
	}
	return string(r)
}
