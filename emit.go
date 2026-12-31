package main

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// The compiler writes Go: one Ratel statement becomes one or more Go statements, each with a //line comment,
// so that Go's own errors and crashes point at the Ratel source. Go checks the types.

type variable struct {
	mut, ptr bool   // ptr: a mut parameter, a pointer in Go
	name     string // in Go
	typ      *Type  // nil: only Go knows it
	val      any    // known while compiling: int64, float64, string, bool; else nil
	par      int    // how many parallel loops are around its let
	how      string // let, parameter, loop, match, catch: where the name comes from
	changes  string // a function without a name that changes this variable outside it
}

type loop struct {
	label          string
	used, parallel bool
	matches        int // open matches inside the loop: Go's break would only leave the match
}

// context is what return and ? need to know about the function around them.
type context struct {
	ret      *Type
	parallel bool // the body of a parallel for: no way out
}

type gen struct {
	out      *strings.Builder
	prog     *Program
	fast     bool
	names    map[string]Pos // everything outside functions
	fns      map[string]*Fn
	structs  map[string]*Struct
	enums    map[string]*Enum
	traits   map[string]*Trait
	variants map[string]*Variant
	uses     map[string]string // name: Go package
	methods  map[string]*Fn    // Player.Win
	mutating map[string]bool   // names of methods that have mut self, in some type at least
	scopes   []map[string]*variable
	ctx      context
	loops    []*loop
	par, n   int
	dead     int    // > 0: in code that never runs
	noHoist  string // why ? and catch cannot be used here
	called   bool   // a call that is not done yet stands in front of this place in the statement
	mayFail  bool   // the call that comes now has ? or catch behind it
	web      bool   // http_get is used
	guard    bool   // Go gets the function that comes now, and may call it in the background
	lambdas  []*lambdaInfo
	changed  string // what the last lambda changes outside itself
	old      []string
	generics map[string]bool
	rest     []Expr // what is written behind the place that a call changes; that must not change which place it is
}

type lambdaInfo struct {
	base    int // the first scope inside it
	changes string
}

var goWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`type func range var map chan select switch case default package interface defer go goto const fallthrough import
		string float64 float32 int int8 int16 int32 int64 uint uint8 uint16 uint32 uint64 uintptr byte rune bool error any nil true false iota comparable complex64 complex128
		len cap append panic make copy new print println min max clear close complex real imag delete recover rt web leak init main struct if else for return break continue`) {
		goWords[w] = true
	}
}

func goName(n string) string {
	if goWords[n] || strings.HasPrefix(n, "rt_") {
		return n + mark
	}
	return n
}

var basic = map[string]string{"int": "int", "float": "float64", "str": "string", "bool": "bool", "byte": "byte", "any": "any", "error": "error",
	"i8": "int8", "i16": "int16", "i32": "int32", "i64": "int64", "u8": "uint8", "u16": "uint16", "u32": "uint32", "u64": "uint64", "f32": "float32"}

// builtin functions. pure: does nothing but give a value. fails: gives an error too.
type builtin struct {
	goName      string
	min, max    int
	pure, fails bool
	none        bool // gives no value
}

var builtins = map[string]builtin{
	"print": {"rt.Print", 0, 999, false, false, true}, "input": {"rt.Input", 0, 1, false, true, false},
	"len": {"len", 1, 1, true, false, false}, "bytes": {"[]byte", 1, 1, true, false, false}, "copy": {"rt.Copy", 1, 1, true, false, false}, "equal": {"rt.Equal", 2, 2, true, false, false},
	"get": {"rt.Get", 3, 3, true, false, false}, "has": {"rt.Has", 2, 2, true, false, false}, "keys": {"rt.Keys", 1, 1, true, false, false},
	"contains": {"rt.Contains", 2, 2, true, false, false}, "sort": {"rt.Sort", 1, 1, true, false, false}, "sort_by": {"rt.SortBy", 2, 2, false, false, false},
	"map": {"rt.Map", 2, 2, false, false, false}, "filter": {"rt.Filter", 2, 2, false, false, false}, "sum": {"rt.Sum", 1, 1, true, false, false},
	"min": {"min", 2, 999, true, false, false}, "max": {"max", 2, 999, true, false, false}, "abs": {"rt.Abs", 1, 1, true, false, false},
	"chars": {"rt.Chars", 1, 1, true, false, false}, "str": {"rt.S", 1, 1, true, false, false},
	"parse_int": {"rt.ParseInt", 1, 1, true, true, false}, "parse_float": {"rt.ParseFloat", 1, 1, true, true, false},
	"read_file": {"rt.ReadFile", 1, 1, false, true, false}, "write_file": {"rt.WriteFile", 2, 2, false, true, true}, "list_dir": {"rt.ListDir", 1, 1, false, true, false},
	"exists": {"rt.Exists", 1, 1, false, false, false}, "run": {"rt.Run", 1, 999, false, true, false}, "http_get": {"web.HTTPGet", 1, 1, false, true, false},
	"to_json": {"rt.ToJSON", 1, 1, true, true, false}, "from_json": {"rt.FromJSON", 2, 2, false, true, true},
	"args": {"rt.Args", 0, 0, true, false, false}, "env": {"rt.Env", 1, 1, true, false, false}, "os_name": {"rt.OSName", 0, 0, true, false, false},
	"sleep": {"rt.Sleep", 1, 1, false, false, true}, "now": {"rt.Now", 0, 0, false, false, false}, "random": {"rt.Random", 1, 1, false, false, false},
	"exit": {"rt.Exit", 1, 1, false, false, true},
	"push": {"", 2, 2, false, false, true}, "pop": {"rt.Pop", 1, 1, false, false, false}, "delete": {"delete", 2, 2, false, false, true},
}

var goPath = regexp.MustCompile(`^[a-z0-9][A-Za-z0-9._~-]*(/[A-Za-z0-9._~-]+)*$`)

// mode: run, test, leaks (run and look for leaks) or testleaks (repeat every test, also when it reaches outside).
func generate(prog *Program, fast bool, mode string) string {
	g := &gen{out: &strings.Builder{}, prog: prog, fast: fast, names: map[string]Pos{}, fns: map[string]*Fn{}, structs: map[string]*Struct{}, enums: map[string]*Enum{},
		traits: map[string]*Trait{}, variants: map[string]*Variant{}, uses: map[string]string{}, methods: map[string]*Fn{}, mutating: map[string]bool{}}
	g.collect()
	for i, u := range prog.Uses {
		if n := useName(u.Path); !slices.ContainsFunc(prog.Uses[:i], func(o Use) bool { return o.Path == u.Path }) { // two files can use the same package
			if addons[u.Path] != "" {
				u.Path = "ratel.app/addon/" + u.Path
			}
			g.w(u.Pos, "import %s %q", n, u.Path)
		}
	}
	for _, s := range prog.Structs {
		g.structDecl(goName(s.Name), s.Name, s.Fields, s.Pos)
	}
	for _, e := range prog.Enums {
		g.enumDecl(e)
	}
	for _, t := range prog.Traits {
		g.w(t.Pos, "type %s interface {", goName(t.Name))
		for _, f := range t.Methods {
			if len(f.Requires)+len(f.Ensures) > 0 {
				fail(f.Pos, "requires and ensures belong at the function itself, not in a trait")
			}
			ps, _ := g.params(f.Params)
			g.w(f.Pos, "%s(%s) %s", upper(f.Name), ps, g.result(f.Ret))
		}
		g.w(t.Pos, "}")
	}
	g.scopes = []map[string]*variable{{}}
	for _, l := range prog.Lets { // known to every function, also the ones above it
		g.scopes[0][l.Names[0]] = &variable{mut: l.Mut, name: goName(l.Names[0]), typ: l.Type, how: "let"}
	}
	for _, l := range prog.Lets {
		g.noHoist = "outside a function"
		g.called = false
		if needsBlock(l.Val) {
			fail(l.Pos, "outside a function, a value cannot come from if, match or catch")
		}
		v, x, typ := g.scopes[0][l.Names[0]], g.expr(l.Val, l.Type), ""
		if v.typ == nil {
			v.typ = g.typeOf(l.Val)
		}
		if l.Type != nil {
			typ = g.goType(l.Type)
		}
		if v.typ != nil && !constant(l.Val) { // main has not started, so a crash here needs its own guard
			typ = g.goType(v.typ)
			x = fmt.Sprintf("func() %s { defer rt.Guard(); return %s }()", typ, x)
		}
		g.w(l.Pos, "var %s %s = %s", v.name, typ, x)
		if !l.Mut {
			v.val = keep(g.eval(l.Val), l.Type)
		}
	}
	g.noHoist = ""
	for _, f := range prog.Fns {
		g.fn(f)
	}
	var list []string
	for i, t := range prog.Tests { // always, so that their mistakes are found; without ratel test nothing calls them and they are not in the program
		f := &Fn{Name: fmt.Sprintf("rt_test%d", i), Ret: &Type{Kind: "none", Fails: true}, Body: t.Body, Pos: t.Pos}
		g.w(t.Pos, "func %s() error {", f.Name)
		g.body(f)
		g.w(t.Body.End, "}")
		list = append(list, fmt.Sprintf("{%q, %s, %v}", t.Name, f.Name, g.reaches(t.Body, map[any]bool{})))
	}
	if mode == "test" || mode == "testleaks" {
		if len(list) == 0 {
			fail(Pos{}, "there are no tests in here: test \"name\" { assert 1 + 1 == 2 }")
		}
		var globals []string
		for _, l := range prog.Lets {
			if !constant(l.Val) || l.Mut {
				globals = append(globals, fmt.Sprintf("{%q, %q, &%s}", l.Names[0], l.Pos, goName(l.Names[0])))
			}
		}
		fmt.Fprintf(g.out, "//line ratel.go:1\nfunc init() { leak.Globals = []leak.Global{%s} }\n", strings.Join(globals, ", "))
		fmt.Fprintf(g.out, "func main() { leak.Tests([]rt.Test{%s}, %v) }\n", strings.Join(list, ", "), mode == "testleaks")
	} else if m := g.fns["main"]; m == nil && mode == "check" {
		fmt.Fprintf(g.out, "//line ratel.go:1\nfunc main() { rt.Exit(0) }\n") // a file with functions for other files
	} else if m == nil {
		fail(Pos{}, "there is no fn main() { ... }: that is where a program starts")
	} else if len(m.Params) > 0 || len(m.Generics) > 0 || m.Ret != nil && m.Ret.Kind != "none" {
		fail(m.Pos, "main is fn main() or fn main() -> !. The words behind the command are in args()")
	} else if mode == "leaks" {
		call := goName("main") + "()"
		if m.Ret != nil {
			call = "rt.Done(" + call + ")"
		}
		fmt.Fprintf(g.out, "//line ratel.go:1\nfunc main() { defer rt.Crash(); leak.Watch(); %s }\n", call)
	} else if m.Ret != nil {
		fmt.Fprintf(g.out, "//line ratel.go:1\nfunc main() { defer rt.Crash(); rt.Done(%s()) }\n", goName("main"))
	} else {
		fmt.Fprintf(g.out, "//line ratel.go:1\nfunc main() { defer rt.Crash(); %s() }\n", goName("main"))
	}
	head := "// Code written by ratel. DO NOT EDIT.\npackage main\n\nimport \"ratel.app/rt\"\n"
	if mode != "run" && mode != "check" {
		head += "import \"ratel.app/leak\"\n"
	}
	if g.web {
		head += "import \"ratel.app/web\"\n"
	}
	return head + g.out.String()
}

// world: a package that does things outside the program. A test must not do those a hundred times.
func world(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return first == "os" || first == "net" || first == "syscall" || first == "database" || path == "io/ioutil" || path == "camera" || path == "mic" || path == "dll" || path == "crypto/tls" || path == "log/syslog"
}

// reaches: this block, or a function that it uses, uses such a package.
func (g *gen) reaches(b any, seen map[any]bool) (yes bool) {
	use := func(f *Fn) {
		if f != nil && !seen[f] {
			seen[f] = true
			yes = yes || g.reaches(f.Body, seen)
		}
	}
	inside(b, func(n any) bool {
		switch n := n.(type) {
		case *Ident:
			yes = yes || world(g.uses[n.Name])
			use(g.fns[n.Name])
			for _, l := range g.prog.Lets {
				if l.Names[0] == n.Name && !seen[l] {
					seen[l] = true
					yes = yes || g.reaches(l.Val, seen)
				}
			}
		case *StructLit:
			pkg, _, _ := strings.Cut(n.Type.Name, ".")
			yes = yes || world(g.uses[pkg])
		case *Field:
			for _, f := range g.prog.Fns {
				if f.Recv != "" && upper(f.Name) == upper(n.Name) {
					use(f)
				}
			}
		}
		return !yes
	})
	return
}

func useName(path string) string {
	parts := strings.Split(path, "/")
	n := parts[len(parts)-1]
	if len(parts) > 1 && regexp.MustCompile(`^v\d+$`).MatchString(n) {
		n = parts[len(parts)-2]
	}
	return strings.NewReplacer("-", "_", ".", "_", "~", "_").Replace(n)
}

func (p Pos) String() string {
	if p.File == nil {
		return "?"
	}
	return fmt.Sprintf("%s:%d", p.File.Name, p.Line)
}

func (g *gen) collect() {
	declare := func(n string, p Pos) {
		if at, ok := g.names[n]; ok {
			fail(p, "%s already exists (%s)", n, at)
		}
		if n == "_" || n == "self" || n == "result" || n == "old" || basic[n] != "" {
			fail(p, "%s already means something in Ratel, take another name", n)
		}
		g.names[n] = p
	}
	fields := func(fs []Param) {
		seen := map[string]string{}
		for _, f := range fs {
			u := upper(f.Name)
			if u == "String" {
				fail(f.Pos, "%s cannot be the name of a field, take another one", f.Name)
			}
			if seen[u] != "" {
				fail(f.Pos, "%s and %s differ only in the first letter: that is too much alike", seen[u], f.Name)
			}
			seen[u] = f.Name
		}
	}
	for _, u := range g.prog.Uses {
		if !goPath.MatchString(u.Path) {
			fail(u.Pos, "%q is not the name of a Go package. A Ratel file starts with ./ and ends with .ratel", u.Path)
		}
		if strings.Contains(strings.Split(u.Path, "/")[0], ".") {
			fail(u.Pos, "only packages that come with Go work for now, not %s", u.Path)
		}
		n := useName(u.Path)
		if g.uses[n] == u.Path {
			continue // two files that use the same package
		}
		declare(n, u.Pos)
		g.uses[n] = u.Path
	}
	for _, s := range g.prog.Structs {
		declare(s.Name, s.Pos)
		fields(s.Fields)
		g.structs[s.Name] = s
	}
	for _, e := range g.prog.Enums {
		declare(e.Name, e.Pos)
		g.enums[e.Name] = e
		for _, v := range e.Variants {
			declare(v.Name, v.Pos)
			fields(v.Fields)
			g.variants[v.Name] = v
		}
	}
	for _, t := range g.prog.Traits {
		declare(t.Name, t.Pos)
		g.traits[t.Name] = t
	}
	for _, l := range g.prog.Lets {
		declare(l.Names[0], l.Pos)
	}
	for _, f := range g.prog.Fns {
		if f.Recv == "" {
			declare(f.Name, f.Pos)
			g.fns[f.Name] = f
			continue
		}
		if g.structs[f.Recv] == nil && g.enums[f.Recv] == nil {
			fail(f.Pos, "impl %s: there is no struct or enum with that name", f.Recv)
		}
		k := f.Recv + "." + upper(f.Name)
		if g.methods[k] != nil {
			fail(f.Pos, "%s has two functions with the name %s", f.Recv, f.Name)
		}
		g.methods[k] = f
		g.mutating[upper(f.Name)] = g.mutating[upper(f.Name)] || f.MutSelf
		if s := g.structs[f.Recv]; s != nil {
			for _, x := range s.Fields {
				if upper(x.Name) == upper(f.Name) {
					fail(f.Pos, "%s has a field and a function with the name %s", f.Recv, f.Name)
				}
			}
		}
	}
}

// w writes one line of Go that belongs to a place in the source.
func (g *gen) w(p Pos, f string, a ...any) {
	if p.File != nil {
		fmt.Fprintf(g.out, "//line ratel.src/%s:%d\n", strings.ReplaceAll(p.File.Name, "../", "up__/"), p.Line)
	}
	fmt.Fprintf(g.out, f, a...)
	g.out.WriteByte('\n')
}

// apart collects what f writes instead of writing it.
func (g *gen) apart(f func()) string {
	keep := g.out
	g.out = &strings.Builder{}
	f()
	s := g.out.String()
	g.out = keep
	return s
}

func (g *gen) tmp(s string) string { g.n++; return fmt.Sprintf("rt_%s%d", s, g.n) }

// ---------- types ----------

func (g *gen) goType(t *Type) string {
	switch t.Kind {
	case "none":
		return ""
	case "list":
		return "[]" + g.goType(t.A)
	case "map":
		return "map[" + g.goType(t.A) + "]" + g.goType(t.B)
	case "ref":
		return "*" + g.goType(t.A)
	case "fn":
		var ps []string
		for _, p := range t.Params {
			ps = append(ps, g.goType(p))
		}
		return "func(" + strings.Join(ps, ", ") + ") " + g.result(t.B)
	}
	if b := basic[t.Name]; b != "" {
		return b
	}
	if pkg, _, ok := strings.Cut(t.Name, "."); ok {
		if g.uses[pkg] == "" {
			fail(t.Pos, "I don't know %s. Is use %q missing?", pkg, pkg)
		}
		var ps []string
		for _, p := range t.Params {
			ps = append(ps, g.goType(p))
		}
		if ps != nil {
			return t.Name + "[" + strings.Join(ps, ", ") + "]"
		}
		return t.Name
	}
	if g.generics[t.Name] || g.structs[t.Name] != nil || g.enums[t.Name] != nil || g.traits[t.Name] != nil {
		return goName(t.Name)
	}
	if v := g.variants[t.Name]; v != nil {
		fail(t.Pos, "%s is one variant. The type is %s", t.Name, v.Enum.Name)
	}
	fail(t.Pos, "I don't know the type %s%s", t.Name, g.guess(t.Name, true))
	return ""
}

func (g *gen) result(t *Type) string {
	if t == nil {
		return ""
	}
	if !t.Fails {
		return g.goType(t)
	}
	if t.Kind == "none" {
		return "error"
	}
	return "(" + g.goType(t) + ", error)"
}

// known: the type can be written down here (it has no type names of another function in it).
func (g *gen) known(t *Type, f *Fn) *Type {
	var has func(*Type) bool
	has = func(t *Type) bool {
		if t == nil {
			return false
		}
		for _, x := range f.Generics {
			if t.Kind == "name" && t.Name == x[0] {
				return true
			}
		}
		for _, p := range t.Params {
			if has(p) {
				return true
			}
		}
		return has(t.A) || has(t.B)
	}
	if has(t) {
		return nil
	}
	return t
}

func (g *gen) params(ps []Param) (string, []string) {
	var a, names []string
	for i, p := range ps {
		star := ""
		if p.Mut && !g.isTrait(p.Type) {
			star = "*"
		}
		n := g.paramName(i, p.Name)
		a, names = append(a, n+" "+star+g.goType(p.Type)), append(names, n)
	}
	return strings.Join(a, ", "), names
}

func (g *gen) paramName(i int, n string) string {
	if n == "_" {
		return fmt.Sprintf("rt_p%d", i)
	}
	if g.names[n].File != nil { // the type or function with that name stays within reach
		return n + mark + "p"
	}
	return goName(n)
}

// isTrait: a mut parameter with a trait as its type is no pointer in Go, because the value in it is one already.
func (g *gen) isTrait(t *Type) bool { return t != nil && t.Kind == "name" && g.traits[t.Name] != nil }

func (g *gen) structDecl(name, shown string, fields []Param, p Pos) {
	g.w(p, "type %s struct {", name)
	var show []string
	for _, f := range fields {
		g.w(f.Pos, "%s %s `json:%q`", upper(f.Name), g.goType(f.Type), f.Name)
		show = append(show, fmt.Sprintf("%q, rt_s.%s", f.Name, upper(f.Name)))
	}
	g.w(p, "}")
	if g.methods[shown+".String"] == nil {
		g.w(p, "func (rt_s %s) String() string { return rt.S(rt_s) }", name)
		g.w(p, "func (rt_s %s) Show%s() (string, bool, []any) { return %q, %v, []any{%s} }", name, mark, shown, g.variants[shown] != nil, strings.Join(show, ", "))
	}
}

// loose: == works for this type. An enum with a list in it would only crash on it while the program runs.
func (g *gen) loose(t *Type, seen map[string]bool) bool {
	if t.Kind != "name" {
		return t.Kind == "ref"
	}
	if seen[t.Name] {
		return true
	}
	seen[t.Name] = true
	var fs []Param
	if s := g.structs[t.Name]; s != nil {
		fs = s.Fields
	}
	if e := g.enums[t.Name]; e != nil {
		for _, v := range e.Variants {
			fs = append(fs, v.Fields...)
		}
	}
	for _, f := range fs {
		if !g.loose(f.Type, seen) {
			return false
		}
	}
	return true
}

func (g *gen) enumDecl(e *Enum) {
	n := goName(e.Name)
	never, v := "", "V"+mark
	if !g.loose(&Type{Kind: "name", Name: e.Name}, map[string]bool{}) {
		never = "_ [0]func(); "
	}
	g.w(e.Pos, "type %s struct { %s%s any }", n, never, v)
	if g.methods[e.Name+".String"] == nil {
		g.w(e.Pos, "func (rt_s %s) String() string { return rt.S(rt_s) }", n)
		g.w(e.Pos, "func (rt_s %s) Show%s() (string, bool, []any) { return rt.Variant(rt_s.%s) }", n, mark, v)
	}
	var all []string
	for _, x := range e.Variants {
		all = append(all, e.Name+mark+x.Name+"{}")
	}
	g.w(e.Pos, "func (rt_s %s) MarshalJSON() ([]byte, error) { return rt.EnumJSON(rt_s.%s) }", n, v)
	g.w(e.Pos, "func (rt_s *%s) UnmarshalJSON(b []byte) error { v, err := rt.JSONEnum(b, %q, %s); if err == nil { rt_s.%s = v }; return err }", n, e.Name, strings.Join(all, ", "), v)
	for _, v := range e.Variants {
		t := e.Name + mark + v.Name
		g.structDecl(t, v.Name, v.Fields, v.Pos)
		if len(v.Fields) == 0 {
			g.w(v.Pos, "var %s = %s{V%s: %s{}}", goName(v.Name), n, mark, t)
			continue
		}
		ps, names := g.params(v.Fields)
		g.w(v.Pos, "func %s(%s) %s { return %s{V%s: %s{%s}} }", goName(v.Name), ps, n, n, mark, t, strings.Join(names, ", "))
	}
}

// ---------- functions ----------

func (g *gen) fn(f *Fn) {
	g.generics = map[string]bool{}
	var gen, inst []string
	for _, x := range f.Generics {
		c := map[string]string{"any": "any", "eq": "comparable", "ord": "rt.Ord", "number": "rt.Number"}[x[1]]
		if c == "" {
			fail(f.Pos, "%s: %s must be number, ord, eq or any", x[0], x[1])
		}
		if g.generics[x[0]] || g.names[x[0]].Line > 0 || basic[x[0]] != "" {
			fail(f.Pos, "%s already exists, take another type name", x[0])
		}
		g.generics[x[0]] = true
		gen, inst = append(gen, goName(x[0])+" "+c), append(inst, goName(x[0]))
	}
	head := func(name string) string {
		if len(gen) > 0 {
			return fmt.Sprintf("func %s[%s]", name, strings.Join(gen, ", "))
		}
		if f.Recv == "" {
			return "func " + name
		}
		star := ""
		if f.MutSelf {
			star = "*"
		}
		return fmt.Sprintf("func (self %s%s) %s", star, goName(f.Recv), name)
	}
	name := goName(f.Name)
	if f.Recv != "" {
		name = upper(f.Name)
	}
	ps, names := g.params(f.Params)
	res := g.result(f.Ret)
	if len(f.Ensures) > 0 {
		// the checks stand around the function, so that every return passes them
		inner := strings.TrimSuffix(name, mark) + mark + "body"
		call := inner
		if len(inst) > 0 {
			call += "[" + strings.Join(inst, ", ") + "]"
		}
		if f.Recv != "" {
			call = "self." + inner
		}
		call += "(" + strings.Join(names, ", ") + ")"
		value, fails := f.Ret != nil && f.Ret.Kind != "none", f.Ret != nil && f.Ret.Fails
		var outs, vars []string
		if value {
			outs, vars = append(outs, "rt_result "+g.goType(f.Ret)), append(vars, "rt_result")
		}
		if fails {
			outs, vars = append(outs, "rt_err error"), append(vars, "rt_err")
		}
		g.w(f.Pos, "%s(%s) (%s) {", head(name), ps, strings.Join(outs, ", "))
		g.enter(f)
		if g.fast {
			g.w(f.Pos, "if false {") // Go still looks for mistakes in the conditions
		}
		g.requires(f)
		if value {
			g.scopes[len(g.scopes)-1]["result"] = &variable{name: "rt_result", typ: f.Ret}
		}
		g.old = []string{}
		checks := g.apart(func() {
			for _, c := range f.Ensures {
				g.clause(f, "ensures", c)
			}
		})
		for _, o := range g.old {
			g.w(f.Pos, "%s", o)
		}
		g.old = nil
		if g.fast {
			g.out.WriteString(checks + "}\n")
			checks = ""
		}
		if len(vars) > 0 {
			call = strings.Join(vars, ", ") + " = " + call
		}
		g.w(f.Pos, "%s", call)
		if fails {
			g.w(f.Pos, "if rt_err != nil { return }")
		}
		g.out.WriteString(checks)
		g.w(f.Pos, "return\n}")
		g.leave()
		g.w(f.Pos, "%s(%s) %s {", head(inner), ps, res)
		g.body(f)
	} else {
		g.w(f.Pos, "%s(%s) %s {", head(name), ps, res)
		check := g.apart(func() { g.enter(f); g.requires(f); g.leave() })
		if g.fast && check != "" {
			check = "if false {\n" + check + "}\n"
		}
		g.out.WriteString(check)
		g.body(f)
	}
	g.w(f.Body.End, "}")
	g.generics = nil
}

func (g *gen) enter(f *Fn) {
	s := map[string]*variable{}
	if f.Self {
		s["self"] = &variable{name: "self", mut: f.MutSelf, ptr: f.MutSelf, typ: &Type{Kind: "name", Name: f.Recv}, how: "parameter"}
	}
	for i, p := range f.Params {
		if p.Name != "_" {
			s[p.Name] = &variable{name: g.paramName(i, p.Name), mut: p.Mut, ptr: p.Mut && !g.isTrait(p.Type), typ: p.Type, par: g.par, how: "parameter"}
		}
	}
	g.scopes = append(g.scopes, s)
}
func (g *gen) leave() { g.scopes = g.scopes[:len(g.scopes)-1] }

func (g *gen) requires(f *Fn) {
	for _, c := range f.Requires {
		g.clause(f, "requires", c)
	}
}

func (g *gen) clause(f *Fn, kind string, c Clause) {
	keep := g.noHoist
	g.noHoist = "in " + kind
	g.called = false
	x := g.expr(c.Cond, nil)
	g.noHoist = keep
	shown, seen := "", map[string]bool{}
	show := func(name, value string) {
		if !seen[name] {
			seen[name] = true
			shown += fmt.Sprintf(", %q, %s", name, value)
		}
	}
	walk(c.Cond, func(e Expr) {
		switch e := e.(type) {
		case *Ident:
			if v := g.find(e.Name); v != nil && e.Name != "self" && g.scopes[0][e.Name] != v {
				show(e.Name, v.use())
			}
		case *Field:
			if i, ok := e.X.(*Ident); ok && i.Name == "self" && g.typeOf(e) != nil {
				show("self."+e.Name, "self."+upper(e.Name))
			}
		}
	})
	g.w(c.Pos, "if !(%s) { rt.Broken(%q, %q, %q%s) }", x, kind, c.Text, f.Name, shown)
}

func (v *variable) use() string {
	if v.ptr {
		return "(*" + v.name + ")"
	}
	return v.name
}

// body writes the statements of a function, with its parameters around them.
func (g *gen) body(f *Fn) {
	ctx, loops := g.ctx, g.loops
	g.ctx, g.loops = context{ret: f.Ret}, nil
	g.enter(f)
	d := dest{}
	if f.Ret != nil && f.Ret.Kind != "none" {
		d = dest{kind: "return", typ: f.Ret}
	}
	g.stmts(f.Body, d)
	if f.Ret != nil && f.Ret.Kind == "none" {
		g.w(f.Body.End, "return nil")
	}
	g.leave()
	g.ctx, g.loops = ctx, loops
}

// dest is where the value of a block goes: nowhere, back to the caller, or into a variable.
type dest struct {
	kind string // "", return, assign
	name string
	typ  *Type
}

func (g *gen) block(b *Block, d dest) {
	g.scopes = append(g.scopes, map[string]*variable{})
	g.stmts(b, d)
	g.leave()
}

// stmts is a block in the scope that is open already, together with a parameter or loop name.
func (g *gen) stmts(b *Block, d dest) {
	for i, s := range b.Stmts {
		if x, ok := s.(*ExprStmt); ok && i == len(b.Stmts)-1 && d.kind != "" {
			g.to(x.X, d)
			return
		}
		if x, ok := s.(*Inner); ok && i == len(b.Stmts)-1 && d.typ != nil && d.typ.Kind == "map" && len(x.Body.Stmts) == 0 {
			g.to(&Map{Pos: x.Pos}, d) // {} is an empty map here
			return
		}
		g.lost(b.Stmts, i)
		g.stmt(s)
		if g.ends(s) {
			g.dead++
			defer func() { g.dead-- }()
		}
	}
	if d.kind != "" && !leaves(b) {
		if len(b.Stmts) == 0 && d.typ != nil && d.typ.Kind == "map" {
			fail(b.End, "this block is empty. For an empty map: ({})")
		}
		what := "a value"
		if d.typ != nil {
			what = "a " + typeText(d.typ)
		}
		fail(b.End, "this block must end with %s, as its last line", what)
	}
}

// lost: count(s) and on the next line - 2. That is two statements, but it looks like one.
func (g *gen) lost(ss []Stmt, i int) {
	if i+1 >= len(ss) {
		return
	}
	y, ok := ss[i+1].(*ExprStmt)
	if !ok {
		return
	}
	switch x := ss[i].(type) {
	case *Let, *Assign, *Return:
	case *ExprStmt:
		c, ok := x.X.(*Call)
		if !ok {
			return
		}
		if f := g.callee(c); f != nil && (f.Ret == nil || f.Ret.Kind == "none") || builtins[g.builtin(c)].none {
			return // it gives nothing
		}
	default:
		return
	}
	e := y.X
	for b, ok := e.(*Binary); ok && !parens[e]; b, ok = e.(*Binary) {
		e = b.L
	}
	if u, ok := e.(*Unary); ok && u.Op == "-" && !parens[e] {
		fail(u.Pos, "does this belong to the line above? Then put the - at the end of that line. If not, write it between ( )")
	}
}

// ends: what comes after this statement is not reached, as far as can be seen now.
func (g *gen) ends(s Stmt) bool {
	if x, ok := s.(*ExprStmt); ok {
		if i, ok := x.X.(*If); ok {
			c := g.eval(i.Cond)
			return c == true && leaves(i.Then) || c == false && i.Else != nil && leaves(i.Else)
		}
	}
	return leaves(&Block{Stmts: []Stmt{s}})
}

// leaves: the end of the block is never reached.
func leaves(b *Block) bool {
	if len(b.Stmts) == 0 {
		return false
	}
	switch s := b.Stmts[len(b.Stmts)-1].(type) {
	case *Return, *Fail, *Break, *Continue:
		return true
	case *While:
		l, ok := s.Cond.(*Lit)
		breaks := false
		inside(s.Body, func(n any) bool {
			switch n.(type) {
			case *Break:
				breaks = true
			case *While, *For, *Lambda:
				return false
			}
			return true
		})
		return ok && l.Text == "true" && !breaks
	case *Inner:
		return leaves(s.Body)
	case *ExprStmt:
		return isExit(s.X)
	}
	return false
}

func isExit(e Expr) bool {
	c, ok := e.(*Call)
	if !ok {
		return false
	}
	i, ok := c.Fn.(*Ident)
	return ok && i.Name == "exit"
}

func typeText(t *Type) string {
	switch t.Kind {
	case "list":
		return "[" + typeText(t.A) + "]"
	case "map":
		return "{" + typeText(t.A) + ": " + typeText(t.B) + "}"
	case "ref":
		return "&" + typeText(t.A)
	case "fn":
		return "function"
	}
	return t.Name
}

func needsBlock(e Expr) bool {
	switch e.(type) {
	case *If, *Match, *Catch:
		return true
	}
	return false
}

// to writes an expression whose value goes to d.
func (g *gen) to(e Expr, d dest) {
	g.called = false
	switch e := e.(type) {
	case *If:
		c := g.expr(e.Cond, nil)
		known := g.eval(e.Cond)
		g.w(e.Pos, "if %s {", c)
		g.maybeDead(known == false, func() { g.block(e.Then, d) })
		if e.Else != nil {
			g.w(e.Then.End, "} else {")
			g.maybeDead(known == true, func() { g.block(e.Else, d) })
			g.w(e.Else.End, "}")
		} else {
			if d.kind != "" {
				fail(e.Pos, "this if gives a value, so it needs an else")
			}
			g.w(e.Then.End, "}")
		}
		return
	case *Match:
		g.match(e, d)
		return
	case *Catch:
		g.catch(e, d)
		return
	case *Try:
		if d.kind == "" { // f()? on its own line: the value, if any, is not used
			g.w(e.Pos, "if rt_e := %s; rt_e != nil { %s }", g.onlyErr(e.X), g.failWith(e.Pos, "rt_e"))
			return
		}
	}
	if d.kind == "" {
		if c, ok := e.(*Call); ok {
			g.w(e.At(), "%s", g.call(c, true))
			return
		}
		fail(e.At(), "this line does nothing: its value is not used")
	}
	if isExit(e) && g.find("exit") == nil && g.fns["exit"] == nil {
		g.w(e.At(), "%s\npanic(0)", g.call(e.(*Call), true))
		return
	}
	x := g.expr(e, d.typ)
	if d.kind == "assign" {
		g.w(e.At(), "%s = %s", d.name, x)
	} else if d.typ.Fails {
		g.w(e.At(), "return %s, nil", x)
	} else {
		g.w(e.At(), "return %s", x)
	}
}

func (g *gen) maybeDead(dead bool, f func()) {
	if dead {
		g.dead++
		defer func() { g.dead-- }()
	}
	f()
}

// onlyErr is a call of which only the error counts.
func (g *gen) onlyErr(e Expr) string {
	c, ok := e.(*Call)
	if !ok {
		fail(e.At(), "? and catch belong behind a function call")
	}
	g.mayFail = true
	x := g.call(c, true)
	if f := g.callee(c); f != nil && f.Ret != nil && f.Ret.Kind == "none" {
		return x
	}
	if i, ok := c.Fn.(*Ident); ok && g.find(i.Name) == nil {
		if f := g.fns[i.Name]; f != nil {
		} else if b := builtins[i.Name]; f == nil && b.fails && b.none {
			return x
		}
	}
	return "rt.Last(" + x + ")"
}

// failWith leaves the function with an error.
func (g *gen) failWith(p Pos, err string) string {
	r := g.ctx.ret
	if g.ctx.parallel {
		fail(p, "a parallel for cannot be left halfway: no return, ? or fail in it. Use catch, or keep the error in a list")
	}
	if r == nil || !r.Fails {
		example := "fn main() -> ! { ... }"
		if r != nil {
			example = "-> " + typeText(r) + "!"
		}
		fail(p, "this can fail, so the function around it must say so with a ! : %s. Or handle it here with catch", example)
	}
	if r.Kind == "none" {
		return "return " + err
	}
	return fmt.Sprintf("return *new(%s), %s", g.goType(r), err)
}

// result2 writes "value, err := call" and gives both names.
func (g *gen) result2(e Expr) (string, string) {
	c, ok := e.(*Call)
	if !ok {
		fail(e.At(), "? and catch belong behind a function call")
	}
	if f := g.callee(c); f != nil && f.Ret != nil && f.Ret.Kind == "none" {
		fail(e.At(), "%s gives no value", f.Name)
	} else if i, ok := c.Fn.(*Ident); ok && f == nil && g.find(i.Name) == nil && builtins[i.Name].none {
		fail(e.At(), "%s gives no value", i.Name)
	}
	g.mayFail = true
	x := g.call(c, false)
	v, r := g.tmp("v"), g.tmp("e")
	g.w(e.At(), "%s, %s := %s", v, r, x)
	return v, r
}

func (g *gen) catch(e *Catch, d dest) {
	block := func(r string, d dest) {
		g.scopes = append(g.scopes, map[string]*variable{})
		g.caught(e, r)
		g.stmts(e.Body, d)
		g.leave()
	}
	if d.kind == "" {
		r := g.tmp("e")
		g.w(e.Pos, "if %s := %s; %s != nil {", r, g.onlyErr(e.X), r)
		block(r, d)
		g.w(e.Body.End, "}")
		return
	}
	v, r := g.result2(e.X)
	g.w(e.Pos, "if %s != nil {", r)
	if d.typ == nil {
		d.typ = g.typeOf(e.X)
	}
	block(r, dest{"assign", v, d.typ})
	g.w(e.Body.End, "}")
	if d.kind == "assign" {
		g.w(e.Pos, "%s = %s", d.name, v)
	} else if d.typ.Fails {
		g.w(e.Pos, "return %s, nil", v)
	} else {
		g.w(e.Pos, "return %s", v)
	}
}

// caught gives the error its name in the block behind catch.
func (g *gen) caught(e *Catch, r string) {
	if e.Name != "_" {
		v := g.declare(e.Pos, e.Name, false)
		v.typ, v.how = &Type{Kind: "name", Name: "error"}, "catch"
		g.w(e.Pos, "%s := %s; _ = %s", v.name, r, v.name)
	}
}

func (g *gen) match(m *Match, d dest) {
	if len(m.Arms) == 0 {
		fail(m.Pos, "this match has no arms")
	}
	var enum *Enum
	for _, a := range m.Arms {
		for _, p := range a.Pats {
			if v := g.pattern(p); v != nil && enum == nil {
				enum = v.Enum
			}
		}
	}
	x := g.expr(m.X, nil)
	if enum != nil {
		g.w(m.Pos, "switch rt_m := (%s).V%s.(type) {", x, mark)
	} else {
		g.w(m.Pos, "switch %s {", x)
	}
	for _, l := range g.loops[max(0, len(g.loops)-1):] {
		l.matches++
		defer func() { l.matches-- }()
	}
	if g.eval(m.X) != nil { // most arms never run then
		g.dead++
		defer func() { g.dead-- }()
	}
	rest, seen := false, map[string]bool{}
	for _, a := range m.Arms {
		if rest {
			fail(a.Pos, "this arm is never reached: _ above it fits everything")
		}
		g.scopes = append(g.scopes, map[string]*variable{})
		if len(a.Pats) == 0 {
			rest = true
			g.w(a.Pos, "default:")
			if enum != nil {
				g.w(a.Pos, "_ = rt_m")
			}
		} else if enum == nil {
			var cs []string
			for _, p := range a.Pats {
				if c, ok := p.(*Call); ok {
					fail(p.At(), "%s is not a variant of an enum", c.Fn.(*Ident).Name)
				}
				if i, ok := p.(*Ident); ok {
					fail(p.At(), "%s is not a variant of an enum. Use _ for everything else%s", i.Name, g.guess(i.Name, false))
				}
				c := g.expr(p, nil)
				if seen[c] {
					fail(p.At(), "%s is in this match twice", c)
				}
				seen[c] = true
				cs = append(cs, c)
			}
			g.w(a.Pos, "case %s:", strings.Join(cs, ", "))
		} else {
			var cs, binds []string
			for _, p := range a.Pats {
				v := g.pattern(p)
				if v == nil || v.Enum != enum {
					fail(p.At(), "this is not a variant of %s", enum.Name)
				}
				if seen[v.Name] {
					fail(p.At(), "%s is in this match twice", v.Name)
				}
				seen[v.Name] = true
				cs = append(cs, enum.Name+mark+v.Name)
				c, ok := p.(*Call)
				if !ok {
					continue // Circle without ( ): fits, the fields are not needed
				}
				if len(c.Args) != len(v.Fields) {
					fail(p.At(), "%s has %s: %s", v.Name, count(len(v.Fields), "field"), v.shape())
				}
				for i, a2 := range c.Args {
					n := a2.(*Ident).Name
					if n == "_" {
						continue
					}
					if g.variants[n] != nil {
						fail(a2.At(), "%s is a variant, but here stands a new name for the field %s. Write %s(x) => match x { ... }", n, v.Fields[i].Name, v.Name)
					}
					if len(a.Pats) > 1 {
						fail(p.At(), "an arm with | cannot give names to fields. Use _ or make two arms")
					}
					b := g.declare(p.At(), n, false)
					b.typ, b.how = v.Fields[i].Type, "match"
					binds = append(binds, fmt.Sprintf("%s := rt_m.%s; _ = %s", b.name, upper(v.Fields[i].Name), b.name))
				}
			}
			g.w(a.Pos, "case %s:", strings.Join(cs, ", "))
			g.w(a.Pos, "_ = rt_m")
			for _, b := range binds {
				g.w(a.Pos, "%s", b)
			}
		}
		if len(a.Body.Stmts) == 0 && d.kind != "" && d.typ != nil && d.typ.Kind == "map" {
			g.to(&Map{Pos: a.Pos}, d) // {} is an empty map here
		} else {
			g.stmts(a.Body, d)
		}
		g.leave()
	}
	if !rest {
		if enum != nil {
			var miss []string
			for _, v := range enum.Variants {
				if !seen[v.Name] {
					miss = append(miss, v.Name)
				}
			}
			if len(miss) > 0 {
				fail(m.Pos, "this match forgets %s. Add an arm for it, or _ for everything else", strings.Join(miss, ", "))
			}
			g.w(m.Pos, "default: panic(rt.NoVariant)")
		} else if seen["true"] && seen["false"] {
			g.w(m.Pos, "default: panic(0)")
		} else if d.kind != "" {
			fail(m.Pos, "this match gives a value, so it needs _ => ... for everything else")
		}
	}
	g.w(m.Pos, "}")
}

func (v *Variant) shape() string {
	var fs []string
	for _, f := range v.Fields {
		fs = append(fs, f.Name)
	}
	if len(fs) == 0 {
		return v.Name
	}
	return v.Name + "(" + strings.Join(fs, ", ") + ")"
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func (g *gen) pattern(p Expr) *Variant {
	if c, ok := p.(*Call); ok {
		p = c.Fn
	}
	if i, ok := p.(*Ident); ok {
		return g.variants[i.Name]
	}
	return nil
}

// ---------- statements ----------

func (g *gen) find(n string) *variable {
	for i := len(g.scopes) - 1; i >= 0; i-- {
		if v := g.scopes[i][n]; v != nil {
			return v
		}
	}
	return nil
}

func (g *gen) declare(p Pos, n string, mut bool) *variable {
	if n == "self" || n == "result" && g.old != nil {
		fail(p, "%s already means something here, take another name", n)
	}
	s := g.scopes[len(g.scopes)-1]
	if s[n] != nil {
		fail(p, "%s already exists here. Take another name, or make the first one let mut and write %s = ...", n, n)
	}
	name := goName(n)
	if g.names[n].File != nil || g.find(n) != nil { // a name of its own in Go, so that the other one stays within reach
		g.n++
		name = fmt.Sprintf("%s%s%d", n, mark, g.n)
	}
	v := &variable{mut: mut, name: name, par: g.par, how: "let"}
	s[n] = v
	return v
}

func (g *gen) stmt(s Stmt) {
	g.called = false
	switch s := s.(type) {
	case *Let:
		g.let(s)
	case *Assign:
		switch to := s.To.(type) {
		case *Ident:
			if v := g.find(to.Name); v != nil && v.how == "parameter" && v.mut && !v.ptr {
				fail(s.Pos, "%s can be changed with its functions, but it cannot become something else here", to.Name)
			}
		case *Index, *Field, *Unary:
		default:
			fail(s.Pos, "you cannot give a value to this")
		}
		g.mustMut(s.To)
		g.mustOwn(s.To)
		both := s.Op != "=" && g.impure(s.Val) // x += f() reads x before f, as in x = x + f()
		to, typ := g.place(s.To, both, s.Val), g.typeOf(s.To)
		if needsBlock(s.Val) {
			if s.Op != "=" {
				fail(s.Pos, "with if, match or catch behind it, only = works")
			}
			g.to(s.Val, dest{kind: "assign", name: to, typ: typ})
			return
		}
		if m, ok := s.Val.(*Map); ok && typ == nil && len(m.Keys) == 0 {
			g.w(s.Pos, "%s = rt.Empty(%s)", to, to)
			return
		}
		if both {
			old := "rt.Val(" + to + ")"
			if hoists(s.Val) {
				old = g.tmp("v")
				g.w(s.Pos, "%s := %s", old, to)
			}
			g.w(s.Pos, "%s = %s %s %s", to, old, strings.TrimSuffix(s.Op, "="), g.expr(s.Val, typ))
			return
		}
		g.w(s.Pos, "%s %s %s", to, s.Op, g.expr(s.Val, typ))
		if i, ok := s.To.(*Ident); ok && g.changes(s.Val) != "" {
			g.find(i.Name).changes = g.changes(s.Val)
		}
	case *ExprStmt:
		g.to(s.X, dest{})
	case *Return:
		r := g.ctx.ret
		if g.ctx.parallel {
			g.failWith(s.Pos, "")
		}
		value := r != nil && r.Kind != "none"
		if s.X == nil {
			if value {
				fail(s.Pos, "return needs a %s here", typeText(r))
			}
			if r != nil {
				g.w(s.Pos, "return nil")
			} else {
				g.w(s.Pos, "return")
			}
			return
		}
		if !value {
			fail(s.Pos, "this function gives nothing back. Add its type: fn name() -> int")
		}
		g.to(s.X, dest{kind: "return", typ: r})
	case *Fail:
		x := g.expr(s.X, nil)
		g.w(s.Pos, "%s", g.failWith(s.Pos, "rt.Fail("+x+")"))
	case *Assert:
		text := g.apart(func() {
			x, shown := "", ""
			// the two sides get their own line, so that the message can show them without doing them again
			sides := func(l, r Expr) (string, string) {
				xs := g.seq([]Expr{l, r}, func(i int) string { return g.expr([]Expr{l, r}[i], g.beside(l, r, i)) })
				seen := slices.Clone(xs)
				for i, e := range []Expr{l, r} {
					if f, ok := e.(*Field); ok && g.inPackage(f) && f.X.(*Ident).Name == "math" {
						seen[i] = "rt.As(" + xs[1-i] + ", " + xs[i] + ")" // math.maxInt64 has no type of its own
					} else if !constant(e) {
						t := g.tmp("v")
						g.w(s.Pos, "%s := %s", t, xs[i])
						xs[i], seen[i] = t, t
					}
				}
				shown = fmt.Sprintf(", \"left\", %s, \"right\", %s", seen[0], seen[1])
				return xs[0], xs[1]
			}
			c, isCall := s.X.(*Call)
			if b, ok := s.X.(*Binary); ok && level[b.Op] == 3 {
				l, r := sides(b.L, b.R)
				x = l + " " + b.Op + " " + r
			} else if isCall && g.builtin(c) == "equal" && len(c.Args) == 2 {
				l, r := sides(c.Args[0], c.Args[1])
				x = "rt.Equal(" + l + ", " + r + ")"
			} else {
				x = g.expr(s.X, nil)
			}
			g.w(s.Pos, "if !(%s) { rt.Broken(\"assert\", %q, \"\"%s) }", x, s.Text, shown)
		})
		if g.fast {
			text = "if false {\n" + text + "}\n"
		} else if strings.Count(text, "\n") > 2 {
			text = "{\n" + text + "}\n"
		}
		g.out.WriteString(text)
	case *Break, *Continue:
		word := "break"
		if _, ok := s.(*Continue); ok {
			word = "continue"
		}
		if len(g.loops) == 0 {
			fail(s.At(), "%s only works in a loop", word)
		}
		l := g.loops[len(g.loops)-1]
		if l.parallel && word == "break" {
			g.ctx.parallel = true
			g.failWith(s.At(), "")
		} else if l.parallel {
			word = "return"
		} else if l.matches > 0 && word == "break" {
			l.used = true
			word += " " + l.label
		}
		g.w(s.At(), "%s", word)
	case *Inner:
		g.w(s.Pos, "{")
		g.block(s.Body, dest{})
		g.w(s.Body.End, "}")
	case *While:
		hoist := false
		walk(s.Cond, func(e Expr) {
			switch e.(type) {
			case *Try, *Catch:
				hoist = true
			}
		})
		if hoist {
			g.loop(s.Pos, s.Body, func([]string) string { return "for {" }, nil, func() {
				g.w(s.Pos, "if !(%s) { break }", g.expr(s.Cond, nil))
			})
		} else if l, ok := s.Cond.(*Lit); ok && l.Text == "true" {
			g.loop(s.Pos, s.Body, func([]string) string { return "for {" }, nil, nil)
		} else {
			c := g.expr(s.Cond, nil)
			g.maybeDead(g.eval(s.Cond) == false, func() { g.loop(s.Pos, s.Body, func([]string) string { return "for " + c + " {" }, nil, nil) })
		}
	case *For:
		g.forLoop(s)
	default:
		panic(fmt.Sprintf("statement %T", s))
	}
}

// changes: the variable outside it that this function changes, or "".
func (g *gen) changes(e Expr) string {
	switch e := e.(type) {
	case *Lambda:
		return g.changed
	case *Ident:
		if v := g.find(e.Name); v != nil {
			return v.changes
		}
	}
	return ""
}

func (g *gen) let(s *Let) {
	typ := ""
	if s.Type != nil {
		typ = g.goType(s.Type)
	}
	if len(s.Names) > 1 { // let value, err = f()
		c, ok := s.Val.(*Call)
		if !ok || s.Type != nil {
			fail(s.Pos, "more than one name only works with a function call: let value, err = f()")
		}
		g.mayFail = true
		x := g.call(c, false)
		var tmps, names []string
		for _, n := range s.Names {
			tmps = append(tmps, g.tmp("v"))
			names = append(names, n)
		}
		g.w(s.Pos, "%s := %s", strings.Join(tmps, ", "), x)
		for i, n := range names {
			if n == "_" {
				g.w(s.Pos, "_ = %s", tmps[i])
				continue
			}
			v := g.declare(s.Pos, n, s.Mut)
			if v.typ = g.typeOf(c); i > 0 && v.typ != nil { // for a function of Go only Go knows
				v.typ = named("error")
			}
			g.w(s.Pos, "%s := %s; _ = %s", v.name, tmps[i], v.name)
		}
		return
	}
	n := s.Names[0]
	x := ""
	switch v := s.Val.(type) {
	case *If, *Match:
		if s.Type == nil {
			fail(s.Pos, "write the type here: let %s: int = ...", n)
		}
		x = g.tmp("v")
		g.w(s.Pos, "var %s %s", x, typ)
		g.to(s.Val, dest{"assign", x, s.Type})
	case *List:
		if s.Type == nil && len(v.Items) == 0 {
			fail(s.Pos, "an empty list needs a type: let %s: [int] = []", n)
		}
	case *Map:
		if s.Type == nil && len(v.Keys) == 0 {
			fail(s.Pos, "an empty map needs a type: let %s: {str: int} = {}", n)
		}
	case *Lit:
		if s.Type == nil && v.Text == "nil" && v.Kind == KEYWORD {
			fail(s.Pos, "nil needs a type here")
		}
	}
	g.changed = ""
	if x == "" {
		x = g.expr(s.Val, s.Type)
	}
	vtyp := s.Type
	if vtyp == nil {
		vtyp = g.typeOf(s.Val)
	}
	if n == "_" {
		g.w(s.Pos, "_ = %s", x)
		return
	}
	var val any
	if !s.Mut {
		val = keep(g.eval(s.Val), s.Type)
	}
	v := g.declare(s.Pos, n, s.Mut)
	v.val, v.typ = val, vtyp
	v.changes = g.changes(s.Val)
	if typ != "" {
		g.w(s.Pos, "var %s %s = %s; _ = %s", v.name, typ, x, v.name)
	} else {
		g.w(s.Pos, "%s := %s; _ = %s", v.name, x, v.name)
	}
}

type bind struct {
	name string
	typ  *Type
}

// loop writes a loop. head gives its first line, when the names in it are known.
func (g *gen) loop(p Pos, b *Block, head func([]string) string, vars []bind, first func()) {
	l := &loop{label: g.tmp("loop")}
	var names []string
	text := g.apart(func() {
		g.loops = append(g.loops, l)
		g.scopes = append(g.scopes, map[string]*variable{})
		if first != nil {
			first()
		}
		for _, v := range vars {
			names = append(names, g.item(p, v))
		}
		g.block(b, dest{})
		g.leave()
		g.loops = g.loops[:len(g.loops)-1]
	})
	if l.used {
		g.w(p, "%s:", l.label)
	}
	g.w(p, "%s", head(names))
	g.out.WriteString(text)
	g.w(b.End, "}")
}

// item makes the variable of a loop and gives its name in Go.
func (g *gen) item(p Pos, b bind) string {
	if b.name == "" || b.name == "_" {
		return "_"
	}
	v := g.declare(p, b.name, false)
	v.typ, v.how = b.typ, "loop"
	g.w(p, "_ = %s", v.name)
	return v.name
}

// give is item for a parallel loop, where the variable gets its value inside the loop.
func (g *gen) give(p Pos, b bind, x string) {
	n := ""
	used := g.apart(func() { n = g.item(p, b) })
	if n != "_" {
		g.w(p, "%s := %s", n, x)
		g.out.WriteString(used)
	}
}

func (g *gen) forLoop(s *For) {
	if s.To != nil {
		g.rangeLoop(s)
		return
	}
	over, t := g.expr(s.Over, nil), g.typeOf(s.Over)
	k, v := (*Type)(nil), (*Type)(nil)
	switch {
	case t == nil:
	case t.Kind == "list":
		k, v = &Type{Kind: "name", Name: "int"}, t.A
	case t.Kind == "map" && s.Parallel:
		fail(s.Pos, "parallel for goes over a list or a range. For a map: parallel for k in keys(m) { ... m[k] ... }")
	case t.Kind == "map" && s.Index == "":
		fail(s.Pos, "a map has keys and values: for key, value in m { ... }, or for key in keys(m) { ... }")
	case t.Kind == "map":
		k, v = t.A, t.B
	case t.Kind == "name" && t.Name == "str":
		fail(s.Pos, "for the characters of a text: for c in chars(s) { ... }")
	case t.Kind == "name" && t.Name == "int":
		fail(s.Pos, "to count: for %s in 0..n { ... }", s.Name)
	}
	if s.Parallel {
		list := g.tmp("v")
		g.w(s.Pos, "%s := %s", list, over)
		if t == nil {
			g.w(s.Pos, "rt.OnlyLists(%s)", list)
		}
		i := g.tmp("i")
		g.parallel(s, fmt.Sprintf("rt.Parallel(0, len(%s), func(%s int) {", list, i), func() {
			g.give(s.Pos, bind{s.Index, k}, i)
			g.give(s.Pos, bind{s.Name, v}, list+"["+i+"]")
		})
		return
	}
	g.loop(s.Pos, s.Body, func(n []string) string {
		if n[0] == "_" && n[1] == "_" {
			return "for range " + over + " {"
		}
		if s.Index == "" && (t == nil || t.Kind == "name") {
			over = "((" + over + "))" // so that forgotten sees that there was one name
		}
		return fmt.Sprintf("for %s, %s := range %s {", n[0], n[1], over)
	}, []bind{{s.Index, k}, {s.Name, v}}, nil)
}

func (g *gen) parallel(s *For, head string, names func()) {
	ctx, loops := g.ctx, g.loops
	g.ctx, g.loops = context{parallel: true}, []*loop{{parallel: true}}
	g.par++
	g.scopes = append(g.scopes, map[string]*variable{})
	g.w(s.Pos, "%s", head)
	names()
	g.stmts(s.Body, dest{})
	g.leave()
	g.w(s.Body.End, "})")
	g.par--
	g.ctx, g.loops = ctx, loops
}

func whole(t *Type) bool {
	return t != nil && t.Kind == "name" && (t.Name == "int" || t.Name == "byte" || len(t.Name) > 1 && strings.Trim(t.Name[1:], "0123456789") == "" && (t.Name[0] == 'i' || t.Name[0] == 'u'))
}

// rangeLoop is for i in from..to.
func (g *gen) rangeLoop(s *For) {
	xs := g.seq([]Expr{s.Over, s.To}, func(i int) string { return g.expr([]Expr{s.Over, s.To}[i], nil) })
	t := g.typeOf(&Binary{s.Pos, "+", s.Over, s.To})
	from, ok1 := g.eval(s.Over).(int64)
	to, ok2 := g.eval(s.To).(int64)
	g.maybeDead(ok1 && ok2 && from >= to, func() {
		i := bind{s.Name, t}
		if s.Parallel {
			n := g.tmp("i")
			g.parallel(s, fmt.Sprintf("rt.Parallel(int(%s), int(%s), func(%s int) {", xs[0], xs[1], n), func() {
				x := n
				if t != nil {
					x = g.goType(t) + "(" + n + ")"
				}
				g.give(s.Pos, i, x)
			})
			return
		}
		g.loop(s.Pos, s.Body, func(n []string) string {
			if l, ok := s.Over.(*Lit); ok && l.Text == "0" && whole(g.typeOf(s.To)) {
				if n[0] == "_" {
					return "for range " + xs[1] + " {"
				}
				return fmt.Sprintf("for %s := range %s {", n[0], xs[1])
			}
			if n[0] == "_" {
				n[0] = g.tmp("i")
			}
			end := g.tmp("n")
			return fmt.Sprintf("for %s, %s := rt.Two(%s, %s); %s < %s; %s++ {", n[0], end, xs[0], xs[1], n[0], end, n[0])
		}, []bind{i}, nil)
	})
}

// root finds the variable at the start of a.b[c].d; index: there is a [ ] in between.
func (g *gen) root(e Expr) (v *variable, name string, index, deref bool) {
	for {
		switch x := e.(type) {
		case *Ident:
			return g.find(x.Name), x.Name, index, deref
		case *Field:
			e = x.X
		case *Index:
			e, index = x.X, true
		case *Slice:
			e, index = x.X, true
		case *Unary:
			if x.Op != "*" {
				return nil, "", index, deref
			}
			e, deref = x.X, true
		default:
			return nil, "", index, deref
		}
	}
}

// mustMut: this is about to change, so the variable must allow that. What is behind a reference can always change.
func (g *gen) mustMut(e Expr) {
	if g.noHoist == "in requires" || g.noHoist == "in ensures" {
		fail(e.At(), "a condition %s only looks, it cannot change anything", g.noHoist)
	}
	for x := e; x != nil; {
		switch y := x.(type) {
		case *Field:
			x = y.X
		case *Index:
			x = y.X
		case *Slice:
			x = y.X
		default:
			x = nil
		}
		if t := g.typeOf(x); x != nil && t != nil && t.Kind == "ref" {
			return
		}
	}
	v, name, _, deref := g.root(e)
	if v == nil || deref {
		return
	}
	if v.mut {
		for _, l := range g.lambdas {
			for _, s := range g.scopes[:l.base] {
				if s[name] == v {
					l.changes = name
				}
			}
		}
		return
	}
	how := "Write let mut " + name + " where it is made"
	switch {
	case name == "self":
		how = "Write mut self between the ( ) of the function"
	case v.how == "parameter":
		how = fmt.Sprintf("Write mut %s: in the function, and mut in front of the value in the call", name)
	case v.how == "loop":
		how = fmt.Sprintf("It is a copy of the item. To change the list itself: for i, %s in list { list[i] = ... }", name)
	case v.how == "match" || v.how == "catch":
		how = fmt.Sprintf("Make your own copy first: let mut my_%s = %s", name, name)
	}
	fail(e.At(), "%s cannot change. %s", name, how)
}

// mustOwn: the body of a parallel for runs on several processors at once, so it only changes its own variables and separate places in a list.
func (g *gen) mustOwn(e Expr) {
	v, name, _, _ := g.root(e)
	if g.par == 0 || v == nil || v.par >= g.par {
		return
	}
	list, unsure, turns := false, Expr(nil), false
	for x := e; x != nil; {
		switch y := x.(type) {
		case *Field:
			x = y.X
		case *Slice:
			x = y.X
		case *Unary:
			x = y.X
		case *Index:
			x = y.X
			if t := g.typeOf(x); t == nil {
				unsure = x
			} else if t.Kind != "list" {
				continue
			}
			list = true
			walk(y.I, func(i Expr) {
				if n, ok := i.(*Ident); ok {
					v := g.find(n.Name)
					turns = turns || v != nil && v.par >= g.par
				}
			})
			turns = turns || g.impure(y.I)
		default:
			x = nil
		}
	}
	if !list {
		fail(e.At(), "%s is made outside this parallel for: several loops would change it at once. Give each its own place in a list: out[i] = ...", name)
	}
	if !turns {
		fail(e.At(), "every turn of this parallel for would change the same place in %s at once. Give each its own: %s[i] = ...", name, name)
	}
	if unsure != nil {
		g.w(e.At(), "if false { rt.OnlyLists(%s) }", g.expr(unsure, nil))
	}
}

// ---------- types and order ----------

func named(n string) *Type { return &Type{Kind: "name", Name: n} }

func listOf(t *Type) *Type {
	if t == nil {
		return nil
	}
	return &Type{Kind: "list", A: t}
}

func (f *Fn) typ() *Type {
	t := &Type{Kind: "fn", B: f.Ret}
	for _, p := range f.Params {
		t.Params = append(t.Params, p.Type)
		if p.Mut {
			return nil
		}
	}
	return t
}

// typeOf gives the type of a value when that can be seen in the source, else nil: Go knows the rest.
func (g *gen) typeOf(e Expr) *Type {
	switch e := e.(type) {
	case *Lit:
		switch {
		case e.Kind == INT:
			return named("int")
		case e.Kind == FLOAT:
			return named("float")
		case e.Kind == STR:
			return named("str")
		case e.Text != "nil":
			return named("bool")
		}
	case *Interp:
		return named("str")
	case *Ident:
		if v := g.find(e.Name); v != nil {
			return v.typ
		}
		if v := g.variants[e.Name]; v != nil && len(v.Fields) == 0 {
			return named(v.Enum.Name)
		}
		if f := g.fns[e.Name]; f != nil && len(f.Generics) == 0 {
			return f.typ()
		}
	case *Unary:
		t := g.typeOf(e.X)
		switch {
		case e.Op == "!":
			return named("bool")
		case t == nil || e.Op == "-":
			return t
		case e.Op == "&":
			return &Type{Kind: "ref", A: t}
		case t.Kind == "ref":
			return t.A
		}
	case *Binary:
		l, r := g.typeOf(e.L), g.typeOf(e.R)
		switch {
		case level[e.Op] <= 3:
			return named("bool")
		case e.Op == "<<" || e.Op == ">>":
			return l
		case constant(e.L) && constant(e.R) && l != nil && r != nil && r.Name == "float":
			return r
		case constant(e.L) && !constant(e.R) || l == nil && !constant(e.R):
			return r
		}
		return l
	case *Call:
		if f := g.callee(e); f != nil {
			if f.Ret == nil || f.Ret.Kind == "none" {
				return nil
			}
			return g.known(f.Ret, f)
		}
		if i, ok := e.Fn.(*Ident); ok && g.find(i.Name) == nil {
			if v := g.variants[i.Name]; v != nil {
				return named(v.Enum.Name)
			}
			return g.builtinType(i.Name, e.Args)
		}
		if t := g.typeOf(e.Fn); t != nil && t.Kind == "fn" && t.B != nil && t.B.Kind != "none" {
			return t.B
		}
	case *MutArg:
		return g.typeOf(e.X)
	case *Index:
		if t := g.typeOf(e.X); t == nil {
		} else if t.Kind == "list" {
			return t.A
		} else if t.Kind == "map" {
			return t.B
		} else if t.Name == "str" {
			return named("byte")
		}
	case *Slice:
		return g.typeOf(e.X)
	case *Field:
		t := g.typeOf(e.X)
		if t != nil && t.Kind == "ref" {
			t = t.A
		}
		if t != nil && t.Kind == "name" && g.structs[t.Name] != nil {
			for _, f := range g.structs[t.Name].Fields {
				if upper(f.Name) == upper(e.Name) {
					return f.Type
				}
			}
		}
	case *List:
		return listOf(g.common(e.Items))
	case *Map:
		if k, v := g.common(e.Keys), g.common(e.Vals); k != nil && v != nil {
			return &Type{Kind: "map", A: k, B: v}
		}
	case *StructLit:
		return e.Type
	case *Try:
		return g.typeOf(e.X)
	case *Catch:
		return g.typeOf(e.X)
	case *Lambda:
		return e.Fn.typ()
	}
	return nil
}

// common is the type of the items of a list.
func (g *gen) common(es []Expr) (t *Type) {
	for _, e := range es {
		x := g.typeOf(e)
		if x == nil {
			return nil
		}
		if !constant(e) {
			return x
		}
		if t == nil || x.Name == "float" {
			t = x
		}
	}
	return
}

func (g *gen) builtinType(n string, args []Expr) *Type {
	if b := basic[n]; b != "" && n != "str" && n != "any" && n != "error" {
		return named(n)
	}
	if _, ok := builtins[n]; !ok || len(args) < builtins[n].min {
		return nil
	}
	arg := func(i int) *Type {
		if t := g.typeOf(args[i]); t != nil {
			return t
		}
		return &Type{Kind: "?"}
	}
	switch n {
	case "len", "parse_int", "random":
		return named("int")
	case "parse_float", "now":
		return named("float")
	case "input", "str", "read_file", "run", "http_get", "to_json", "env", "os_name":
		return named("str")
	case "equal", "has", "contains", "exists":
		return named("bool")
	case "bytes":
		return listOf(named("byte"))
	case "chars", "list_dir", "args":
		return listOf(named("str"))
	case "copy", "sort", "sort_by", "filter", "abs":
		return g.typeOf(args[0])
	case "min", "max":
		return g.common(args)
	case "sum", "pop":
		return arg(0).A
	case "keys":
		return listOf(arg(0).A)
	case "get":
		return arg(0).B
	case "map":
		return listOf(arg(1).B)
	}
	return nil
}

// builtin gives the name of the built-in function of a call, or "".
func (g *gen) builtin(c *Call) string {
	i, ok := c.Fn.(*Ident)
	if !ok || g.find(i.Name) != nil || g.fns[i.Name] != nil || builtins[i.Name].max == 0 && i.Name != "args" && i.Name != "os_name" && i.Name != "now" {
		return ""
	}
	return i.Name
}

// callee gives the Ratel function that is called here, when that is known.
func (g *gen) callee(c *Call) *Fn {
	switch f := c.Fn.(type) {
	case *Ident:
		if g.find(f.Name) == nil {
			return g.fns[f.Name]
		}
	case *Field:
		return g.method(f)
	}
	return nil
}

func (g *gen) method(f *Field) *Fn {
	t := g.typeOf(f.X)
	if t != nil && t.Kind == "ref" {
		t = t.A
	}
	if t == nil || t.Kind != "name" {
		return nil
	}
	if r := g.traits[t.Name]; r != nil {
		for _, m := range r.Methods {
			if upper(m.Name) == upper(f.Name) {
				return m
			}
		}
	}
	return g.methods[t.Name+"."+upper(f.Name)]
}

// constant: only made of literals, so it is the same whenever it is calculated.
func constant(e Expr) bool {
	ok := true
	walk(e, func(x Expr) {
		switch x := x.(type) {
		case *Lit, *Interp, *Binary, *List, *Map:
		case *Unary:
			ok = ok && x.Op != "&" && x.Op != "*"
		default:
			ok = false
		}
	})
	return ok
}

// impure: a function in here may do more than give a value.
func (g *gen) impure(e Expr) bool {
	yes := false
	walk(e, func(x Expr) {
		switch x := x.(type) {
		case *Try, *Catch:
			yes = true
		case *Call:
			i, ok := x.Fn.(*Ident)
			if !ok || g.find(i.Name) != nil || g.fns[i.Name] != nil {
				yes = true
			} else if g.variants[i.Name] == nil && basic[i.Name] == "" {
				yes = yes || !builtins[i.Name].pure
			}
		}
	})
	return yes
}

// inPackage: math.pi and the like.
func (g *gen) inPackage(f *Field) bool {
	i, ok := f.X.(*Ident)
	return ok && g.find(i.Name) == nil && g.uses[i.Name] != ""
}

// beside: [] and {} next to something get the type of that.
func (g *gen) beside(l, r Expr, i int) *Type {
	es := []Expr{l, r}
	switch es[i].(type) {
	case *List, *Map:
		if i == 0 && constant(r) {
			return nil
		}
		return g.typeOf(es[1-i])
	}
	return nil
}

// reads: the value can be different after a call.
func (g *gen) reads(e Expr) bool {
	yes := false
	walk(e, func(x Expr) {
		switch x := x.(type) {
		case *Ident:
			v := g.find(x.Name)
			yes = yes || v != nil && v.mut
		case *Field:
			yes = yes || !g.inPackage(x)
		case *Index, *Slice, *Call:
			yes = true
		case *Unary:
			yes = yes || x.Op == "*"
		}
	})
	return yes
}

func hoists(e Expr) bool {
	yes := needsBlock(e)
	walk(e, func(x Expr) {
		switch x.(type) {
		case *Try, *Catch:
			yes = true
		}
	})
	return yes
}

// seq writes values that stand next to each other, and keeps their order from left to right. Go promises that for calls only.
// So a variable that is read in front of a call goes through a call too; and in front of ? or catch, which get their own line, everything gets its own line.
func (g *gen) seq(es []Expr, write func(int) string) []string {
	out := make([]string, len(es))
	call, line := make([]bool, len(es)+1), make([]bool, len(es)+1)
	lines := false
	for i := len(es) - 1; i >= 0; i-- {
		call[i], line[i] = call[i+1] || g.impure(es[i]), line[i+1] || hoists(es[i])
		_, isLambda := es[i].(*Lambda)
		lines = lines || es[i].At().Line != es[0].At().Line || isLambda && len(es) > 1
	}
	for i, e := range es {
		before := g.called
		out[i] = write(i)
		if lines && e.At().File != nil {
			out[i] = lineMark(e.At()) + out[i]
		}
		if _, mut := e.(*MutArg); mut || constant(e) || !g.reads(e) {
			continue
		}
		if line[i+1] && g.noHoist == "" {
			t := g.tmp("v")
			g.w(e.At(), "%s := %s", t, out[i])
			out[i], g.called = t, before
		} else if call[i+1] {
			out[i] = "rt.Val(" + out[i] + ")"
		}
	}
	return out
}

// lineMark is a comment that tells Go on which line of the source it is.
func lineMark(p Pos) string {
	return fmt.Sprintf("/*line ratel.src/%s:%d:1*/", strings.ReplaceAll(p.File.Name, "../", "up__/"), p.Line)
}

// place writes something that gets a new value. twice: the text is used two times. later: what comes behind it; that must not change which place this is.
func (g *gen) place(e Expr, twice bool, later Expr) string {
	switch e := e.(type) {
	case *Index:
		x, i := g.place(e.X, twice, later), g.expr(e.I, nil)
		if own := g.impure(e.I); twice && own || (own || g.reads(e.I)) && later != nil && hoists(later) {
			t := g.tmp("v")
			g.w(e.At(), "%s := %s; _ = %s", t, i, t)
			i, g.called = t, false
		} else if later != nil && g.impure(later) && g.reads(e.I) {
			i = "rt.Val(" + i + ")"
		}
		return x + "[" + i + "]"
	case *Field:
		if !g.inPackage(e) {
			return g.place(e.X, twice, later) + "." + upper(e.Name)
		}
	}
	return g.expr(e, nil)
}

// ---------- expressions ----------

func (g *gen) exprs(es []Expr, want *Type) string {
	return strings.Join(g.seq(es, func(i int) string { return g.expr(es[i], want) }), ", ")
}

// expr gives Go for a value. want is the type it goes to, when that is known: [] and {} need it.
func (g *gen) expr(e Expr, want *Type) string {
	switch e := e.(type) {
	case *Lit:
		if e.Kind == STR {
			return strconv.Quote(e.Text)
		}
		return e.Text
	case *Interp:
		return "rt.S(" + strings.Join(g.seq(e.Parts, func(i int) string {
			x := g.expr(e.Parts[i], nil)
			if d := e.Digits[i]; d != "" {
				x = "rt.Digits(float64(" + x + "), " + d + ")"
			} else if g.reads(e.Parts[i]) && g.impure(&List{Items: e.Parts[i+1:]}) {
				x = "rt.S(" + x + ")" // the text of now: a later part can change what is in a list
			}
			return x
		}), ", ") + ")"
	case *Ident:
		return g.ident(e)
	case *Unary:
		if e.Op == "&" {
			if g.pattern(e.X) != nil {
				return "rt.Ref(" + g.expr(e.X, nil) + ")"
			}
			if c, ok := e.X.(*Call); ok {
				fail(c.At(), "& needs something with a name. Put this in a let mut on the line above, and the & in front of that name")
			}
			if _, ok := e.X.(*StructLit); !ok {
				g.mustMut(e.X)
				g.mustOwn(e.X)
				return "(&" + g.place(e.X, false, nil) + ")"
			}
		}
		return "(" + e.Op + g.expr(e.X, nil) + ")"
	case *Binary:
		if e.Op != "&&" && e.Op != "||" {
			xs := g.seq([]Expr{e.L, e.R}, func(i int) string { return g.expr([]Expr{e.L, e.R}[i], nil) })
			return "(" + xs[0] + " " + e.Op + " " + xs[1] + ")"
		}
		l := g.expr(e.L, nil)
		keep, r := g.noHoist, ""
		if keep == "" {
			g.noHoist = "behind " + e.Op
		}
		known := g.eval(e.L)
		g.maybeDead(known == (e.Op == "||"), func() { r = lineMark(e.R.At()) + g.expr(e.R, nil) })
		g.noHoist = keep
		return "(" + l + " " + e.Op + " " + r + ")"
	case *Call:
		return g.call(e, false)
	case *MutArg:
		if v, _, _, _ := g.root(e.X); v == nil {
			fail(e.Pos, "mut needs a variable behind it")
		}
		g.mustMut(e.X)
		g.mustOwn(e.X)
		rest := g.rest
		g.rest = nil
		return "&" + g.place(e.X, false, &List{Items: rest})
	case *Index:
		xs := g.seq([]Expr{e.X, e.I}, func(i int) string { return g.expr([]Expr{e.X, e.I}[i], nil) })
		return xs[0] + "[" + xs[1] + "]"
	case *Slice:
		es := []Expr{e.X, e.Lo}
		if e.Lo == nil {
			es[1] = &Lit{e.Pos, INT, "0"}
		}
		if e.Hi != nil {
			es = append(es, e.Hi)
		}
		xs := append(g.seq(es, func(i int) string { return g.expr(es[i], nil) }), "")
		at := "[" + xs[1] + ":" + xs[2] + "]"
		own := "rt.Own("
		if t := g.typeOf(e.X); t != nil && t.Name == "str" {
			return xs[0] + at
		} else if t != nil && t.Kind == "list" {
			own = "rt.Clip("
		} else {
			xs[0] += "[:]" // Go can have a list of a fixed length
		}
		if e.Hi == nil {
			return own + xs[0] + ")" + at
		}
		return own + own + xs[0] + ")" + at + ")"
	case *Field:
		if x, ok := e.X.(*Ident); ok && x.Name == "self" {
			if v, f := g.find("self"), g.typeOf(e); v != nil && !v.mut && f != nil && f.Kind == "name" && strings.HasPrefix(f.Name, "sync.") {
				fail(e.At(), "self is a copy here, and so is its %s: it protects nothing. Write mut self between the ( ) of the function", e.Name)
			}
		}
		if g.inPackage(e) {
			return e.X.(*Ident).Name + "." + upper(e.Name)
		}
		x, rest := "", g.rest
		if g.rest = nil; rest != nil {
			x = g.place(e.X, false, &List{Items: rest})
		} else {
			x = g.expr(e.X, nil)
		}
		if m := g.method(e); m != nil && m.MutSelf {
			if t := g.typeOf(e.X); t.Kind != "ref" && !g.isTrait(t) { // in such a trait only a reference fits
				g.mustMut(e.X)
			}
			g.mustOwn(e.X)
		} else if v, _, index, deref := g.root(e.X); m == nil && g.typeOf(e.X) == nil && g.mutating[upper(e.Name)] && v != nil && !deref && (!v.mut || !index && v.par < g.par) {
			x = "rt.Val(" + x + ")" // if this changes x after all, Go refuses it now
		}
		return x + "." + upper(e.Name)
	case *List:
		if want != nil && want.Kind == "list" {
			return g.goType(want) + "{" + strings.Join(g.seq(e.Items, func(i int) string { return g.expr(e.Items[i], want.A) }), ", ") + "}"
		}
		if len(e.Items) == 0 {
			return "nil"
		}
		return "rt.List(" + g.exprs(e.Items, nil) + ")"
	case *Map:
		if want == nil {
			want = g.typeOf(e)
		}
		var k, v *Type
		if want != nil && want.Kind == "map" {
			k, v = want.A, want.B
		}
		var ps []string
		var all []Expr
		for i := range e.Keys {
			all = append(all, e.Keys[i], e.Vals[i])
		}
		xs := g.seq(all, func(i int) string { return g.expr(all[i], []*Type{k, v}[i%2]) })
		for i := range e.Keys {
			a, b := xs[2*i], xs[2*i+1]
			if k != nil {
				ps = append(ps, a+": "+b)
			} else {
				ps = append(ps, lineMark(e.Keys[i].At())+"rt.P("+a+", "+b+")")
			}
		}
		if k != nil {
			return g.goType(want) + "{" + strings.Join(ps, ", ") + "}"
		}
		if len(ps) == 0 {
			fail(e.Pos, "I can't see the type of this empty map. Make it in a let on the line above: let m: {str: int} = {}")
		}
		return "rt.Dict(" + strings.Join(ps, ", ") + ")"
	case *StructLit:
		return g.structLit(e)
	case *Try, *Catch:
		return g.hoist(e)
	case *If, *Match:
		fail(e.At(), "if and match give a value only directly behind = or return, or as the last line of a block. Put it in a let on the line above")
	case *Lambda:
		return g.lambda(e)
	}
	panic(fmt.Sprintf("expression %T", e))
}

// hoist does a call that can fail on its own line, in front of the statement it stands in.
func (g *gen) hoist(e Expr) string {
	if g.noHoist != "" {
		fail(e.At(), "? and catch do not work %s. Put the call in a let on the line above", g.noHoist)
	}
	if g.called {
		fail(e.At(), "there is another call in front of this one on the same line. Put this one in a let on the line above, so the order is clear")
	}
	var v string
	if t, ok := e.(*Try); ok {
		var r string
		v, r = g.result2(t.X)
		g.w(e.At(), "if %s != nil { %s }", r, g.failWith(e.At(), r))
	} else {
		c := e.(*Catch)
		var r string
		v, r = g.result2(c.X)
		g.w(e.At(), "if %s != nil {", r)
		t := g.typeOf(c.X)
		g.scopes = append(g.scopes, map[string]*variable{})
		g.caught(c, r)
		g.stmts(c.Body, dest{kind: "assign", name: v, typ: t})
		g.leave()
		g.w(c.Body.End, "}")
	}
	g.called = false // it is done
	return v
}

func (g *gen) lambda(e *Lambda) string {
	f := e.Fn
	ps, _ := g.params(f.Params)
	hoist, called, mayFail, guard := g.noHoist, g.called, g.mayFail, ""
	if g.guard {
		guard = " " + g.guardOf(f)
	}
	info := &lambdaInfo{base: len(g.scopes)}
	g.lambdas = append(g.lambdas, info)
	g.noHoist, g.guard = "", false
	body := g.apart(func() { g.body(f) })
	g.noHoist, g.called, g.mayFail = hoist, called, mayFail
	g.lambdas = g.lambdas[:len(g.lambdas)-1]
	g.changed = info.changes
	return fmt.Sprintf("func(%s) %s {%s\n%s}%s", ps, g.result(f.Ret), guard, body, lineMark(e.Pos))
}

func (g *gen) ident(e *Ident) string {
	if v := g.find(e.Name); v != nil {
		if v.changes != "" && v.par < g.par {
			fail(e.Pos, "%s changes %s, which is made outside this parallel for: several loops would change it at once", e.Name, v.changes)
		}
		return v.use()
	}
	if e.Name == "result" || e.Name == "old" {
		fail(e.Pos, "%s only exists in ensures { }", e.Name)
	}
	if v := g.variants[e.Name]; v != nil {
		if len(v.Fields) > 0 {
			fail(e.Pos, "%s needs its fields: %s", e.Name, v.shape())
		}
		return goName(e.Name)
	}
	if g.fns[e.Name] != nil {
		return goName(e.Name)
	}
	if g.structs[e.Name] != nil {
		fail(e.Pos, "%s is a type. Make one with %s{ ... }", e.Name, e.Name)
	}
	if g.uses[e.Name] != "" {
		fail(e.Pos, "%s is a package. Use something out of it: %s.name", e.Name, e.Name)
	}
	if builtins[e.Name].goName != "" || e.Name == "push" {
		fail(e.Pos, "%s is a function: call it with ( )", e.Name)
	}
	fail(e.Pos, "I don't know %s%s", e.Name, g.guess(e.Name, false))
	return ""
}

func (g *gen) structLit(e *StructLit) string {
	n := e.Type.Name
	var fs []string
	if s := g.structs[n]; s != nil {
		types, given := map[string]*Type{}, map[string]bool{}
		for _, f := range s.Fields {
			types[f.Name] = f.Type
		}
		xs := g.seq(e.Vals, func(i int) string { return g.expr(e.Vals[i], types[e.Names[i]]) })
		for i, f := range e.Names {
			if types[f] == nil {
				fail(e.Vals[i].At(), "%s has no field %s", n, f)
			}
			if given[f] {
				fail(e.Vals[i].At(), "%s is in here twice", f)
			}
			given[f] = true
			fs = append(fs, upper(f)+": "+xs[i])
		}
		var miss []string
		for _, f := range s.Fields {
			if !given[f.Name] {
				miss = append(miss, f.Name)
			}
		}
		if len(miss) > 0 {
			fail(e.Pos, "%s also needs %s", n, strings.Join(miss, ", "))
		}
	} else {
		if !strings.Contains(n, ".") {
			fail(e.Pos, "there is no struct %s%s", n, g.guess(n, true))
		}
		xs := g.seq(e.Vals, func(i int) string { return g.expr(e.Vals[i], nil) })
		for i, f := range e.Names {
			fs = append(fs, upper(f)+": "+xs[i])
		}
	}
	return "(" + g.goType(e.Type) + "{" + strings.Join(fs, ", ") + "})"
}

func (g *gen) call(c *Call, alone bool) string {
	mayFail := g.mayFail
	g.mayFail = false
	i, isName := c.Fn.(*Ident)
	if isName && g.find(i.Name) == nil {
		n := i.Name
		if n == "old" && g.old != nil {
			if len(c.Args) != 1 {
				fail(c.Pos, "old takes one value: old(x)")
			}
			x, o := g.expr(c.Args[0], nil), g.tmp("old")
			if t := g.typeOf(c.Args[0]); t != nil {
				g.old = append(g.old, fmt.Sprintf("var %s %s; %s_ := rt.Before(func() { %s = rt.Old(%s) })", o, g.goType(t), o, o, x))
				return fmt.Sprintf("rt.Was(%s, %s_)", o, o)
			}
			g.old = append(g.old, fmt.Sprintf("%s := rt.Old(%s)", o, x))
			return o
		}
		if v := g.variants[n]; v != nil {
			if len(c.Args) != len(v.Fields) || len(v.Fields) == 0 {
				fail(c.Pos, "%s has %s: write %s", n, count(len(v.Fields), "field"), v.shape())
			}
			as := g.seq(c.Args, func(k int) string { return g.expr(c.Args[k], v.Fields[k].Type) })
			return goName(n) + "(" + strings.Join(as, ", ") + ")"
		}
		if f := g.fns[n]; f != nil {
			return g.callFn(c, f, goName(n), mayFail, alone)
		}
		if t := basic[n]; t != "" && n != "str" && n != "any" && n != "error" {
			if len(c.Args) != 1 {
				fail(c.Pos, "%s takes one value", n)
			}
			return t + "(" + g.expr(c.Args[0], nil) + ")"
		}
		if b, ok := builtins[n]; ok {
			return g.callBuiltin(c, n, b, mayFail, alone)
		}
	}
	f, t, args, before := g.callee(c), g.typeOf(c.Fn), &List{Items: c.Args}, g.called
	x, isField := c.Fn.(*Field)
	change := f != nil && f.MutSelf
	if change && g.impure(args) {
		g.rest = c.Args
	}
	fn := g.expr(c.Fn, nil)
	still := isField && !g.reads(x.X) && g.typeOf(x.X) != nil && g.typeOf(x.X).Kind != "ref"
	if (f != nil || isName || t != nil && t.Kind == "fn") && !change && !still && g.reads(c.Fn) && g.impure(args) { // what is called is fixed before the arguments
		if hoists(args) && g.noHoist == "" {
			v := g.tmp("v")
			g.w(c.Pos, "%s := %s", v, fn)
			fn, g.called = v, before
		} else {
			fn = "rt.Val(" + fn + ")"
		}
	}
	if f != nil {
		return g.callFn(c, f, fn, mayFail, alone)
	}
	var params []*Type
	if t != nil && t.Kind == "fn" { // a variable or field with a function in it
		g.checkFail(c, "this function", t.B != nil && t.B.Fails, mayFail)
		params = t.Params
	}
	xs := g.seq(c.Args, func(k int) string {
		var want *Type
		if k < len(params) {
			want = params[k]
		}
		g.guard = t == nil
		defer func() { g.guard = false }()
		if a, ok := c.Args[k].(*Ident); ok && g.guard && g.find(a.Name) == nil {
			if f := g.fns[a.Name]; f != nil && f.typ() != nil && len(f.Generics) == 0 {
				return g.guarded(f)
			}
		}
		return g.expr(c.Args[k], want)
	})
	call := fn + "(" + strings.Join(xs, ", ")
	if c.Spread {
		call += "..."
	}
	g.called = true
	return call + ")"
}

func (g *gen) guardOf(f *Fn) string {
	if len(f.Params) > 0 && f.Params[0].Type.Name == "http.ResponseWriter" && g.uses["http"] == "net/http" {
		return "defer rt.Request(http.ErrAbortHandler)"
	}
	return "defer rt.Guard()"
}

// guarded puts a function around f that catches a crash, for functions that Go calls.
func (g *gen) guarded(f *Fn) string {
	var ps, names []string
	for i, p := range f.Params {
		n := fmt.Sprintf("rt_a%d", i)
		ps, names = append(ps, n+" "+g.goType(p.Type)), append(names, n)
	}
	give := ""
	if f.Ret != nil {
		give = "return "
	}
	return fmt.Sprintf("func(%s) %s { %s; %s%s(%s) }", strings.Join(ps, ", "), g.result(f.Ret), g.guardOf(f), give, goName(f.Name), strings.Join(names, ", "))
}

// callFn writes the call of a function or method of the program. name: how it is called in Go.
func (g *gen) callFn(c *Call, f *Fn, name string, mayFail, alone bool) string {
	if len(c.Args) != len(f.Params) {
		fail(c.Pos, "%s takes %s, but gets %d", f.Name, count(len(f.Params), "value"), len(c.Args))
	}
	if c.Spread {
		fail(c.Pos, "%s takes %s: ... works for run and for functions of Go", f.Name, count(len(f.Params), "value"))
	}
	g.checkFail(c, f.Name, f.Ret != nil && f.Ret.Fails, mayFail)
	if (f.Ret == nil || f.Ret.Kind == "none") && !alone {
		fail(c.Pos, "%s gives no value", f.Name)
	}
	for k, a := range c.Args {
		_, mut := a.(*MutArg)
		if p := f.Params[k]; p.Mut && !mut {
			fail(a.At(), "%s changes its %s: write mut in front of it, as in %s(mut x)", f.Name, p.Name, f.Name)
		} else if !p.Mut && mut {
			fail(a.At(), "%s does not change its %s: leave out mut", f.Name, p.Name)
		}
	}
	as := g.seq(c.Args, func(k int) string {
		a, t := c.Args[k], f.Params[k].Type
		if m, ok := a.(*MutArg); ok {
			g.rest = c.Args[k+1:]
			x := g.expr(a, nil)
			if have := g.typeOf(m.X); g.isTrait(t) && g.isTrait(have) || t.Kind != "ref" && have != nil && have.Kind == "ref" {
				return strings.TrimPrefix(x, "&") // it is a reference already
			}
			return x
		}
		return g.expr(a, g.known(t, f))
	})
	g.checkCall(c, f)
	g.called = true
	return name + "(" + strings.Join(as, ", ") + ")"
}

func (g *gen) checkFail(c *Call, name string, fails, mayFail bool) {
	if fails && !mayFail {
		fail(c.Pos, "%s can fail. Put ? behind it to pass the error on, or catch err { ... } to handle it here", name)
	}
	if !fails && mayFail {
		fail(c.Pos, "%s cannot fail, so ? or catch has nothing to do here", name)
	}
}

func (g *gen) callBuiltin(c *Call, n string, b builtin, mayFail, alone bool) string {
	if len(c.Args) < b.min || len(c.Args) > b.max {
		how := count(b.min, "value")
		if b.max > b.min {
			how = "at least " + how
		}
		fail(c.Pos, "%s takes %s, but gets %d", n, how, len(c.Args))
	}
	g.checkFail(c, n, b.fails, mayFail)
	if b.none && !alone {
		fail(c.Pos, "%s gives no value", n)
	}
	if b.pure && alone {
		fail(c.Pos, "this line does nothing: %s only gives a value", n)
	}
	x := ""
	g.web = g.web || n == "http_get"
	switch n {
	case "push", "pop", "delete":
		if _, ok := c.Args[0].(*MutArg); ok {
			fail(c.Pos, "%s needs no mut in front of the list", n)
		}
		if v, _, _, _ := g.root(c.Args[0]); v == nil {
			fail(c.Pos, "%s needs a variable", n)
		}
		g.mustMut(c.Args[0])
		g.mustOwn(c.Args[0])
		if n == "pop" {
			if i, ok := c.Args[0].(*Index); ok {
				if t := g.typeOf(i.X); t != nil && t.Kind == "map" {
					x = "rt.PopIn(" + g.expr(i.X, nil) + ", " + g.expr(i.I, t.A) + ")"
					break
				}
			}
			x = "rt.Pop(&" + g.place(c.Args[0], false, nil) + ")"
			break
		}
		later := c.Args[1]
		if n == "push" && g.impure(later) {
			later = &Try{c.Pos, later} // it gets its own line below, so the place needs one too
		}
		to, t := g.place(c.Args[0], n == "push", later), g.typeOf(c.Args[0])
		if t != nil && n == "push" {
			t = t.A
		} else {
			t = nil
		}
		v := g.expr(c.Args[1], t)
		if n == "delete" {
			x = "delete(" + to + ", " + v + ")"
			break
		}
		if g.impure(c.Args[1]) { // it may change the list too
			w := g.tmp("v")
			g.w(c.Pos, "%s := %s", w, v)
			v = w
		}
		x = to + " = append(" + to + ", " + v + ")"
	case "equal":
		x = "rt.Equal(" + strings.Join(g.seq(c.Args, func(i int) string { return g.expr(c.Args[i], g.beside(c.Args[0], c.Args[1], i)) }), ", ") + ")"
	case "contains", "get": // the last value can be [] or {}: its type comes from the first
		t, last := g.typeOf(c.Args[0]), len(c.Args)-1
		if t != nil && n == "contains" {
			t = t.A
		} else if t != nil && n == "get" {
			t = t.B
		}
		x = b.goName + "(" + strings.Join(g.seq(c.Args, func(i int) string {
			if i == last {
				return g.expr(c.Args[i], t)
			}
			return g.expr(c.Args[i], nil)
		}), ", ") + ")"
	default:
		x = b.goName + "(" + g.exprs(c.Args, nil)
		if c.Spread {
			if n != "run" {
				fail(c.Pos, "... works for run and for functions of Go, not for %s", n)
			}
			x += "..."
		}
		x += ")"
	}
	g.called = g.called || !b.pure
	return x
}

// ---------- what is known while compiling ----------

// checkCall looks whether a call surely breaks a requires. Only for values that are written in the source.
func (g *gen) checkCall(c *Call, f *Fn) {
	if g.dead > 0 || len(f.Requires) == 0 {
		return
	}
	scope, shown := map[string]*variable{}, []string{}
	for k, p := range f.Params {
		v := &variable{val: keep(g.eval(c.Args[k]), p.Type)}
		scope[p.Name] = v
		if v.val != nil {
			shown = append(shown, fmt.Sprintf("%s = %v", p.Name, v.val))
		}
	}
	if f.Self {
		scope["self"] = &variable{}
	}
	all := g.scopes
	g.scopes = []map[string]*variable{all[0], scope}
	defer func() { g.scopes = all }()
	for _, r := range f.Requires {
		if g.eval(r.Cond) == false {
			fail(c.Pos, "%s requires { %s }, but here %s (%s)", f.Name, r.Text, strings.Join(shown, ", "), r.Pos)
		}
	}
}

// keep gives the value that a variable of this type gets, or nil when it is not sure to be calculated in the same way as here.
func keep(v any, t *Type) any {
	if t == nil {
		return v
	}
	n, isInt := v.(int64)
	switch {
	case t.Kind != "name":
	case t.Name == "float" && isInt:
		return float64(n)
	case t.Name == map[bool]string{true: "int"}[isInt]:
		return v
	}
	switch v.(type) {
	case float64:
		if t.Name == "float" {
			return v
		}
	case string:
		if t.Name == "str" {
			return v
		}
	case bool:
		if t.Name == "bool" {
			return v
		}
	}
	return nil
}

// eval gives the value of an expression when it is known now, else nil.
func (g *gen) eval(e Expr) any {
	switch e := e.(type) {
	case *Lit:
		t := strings.ReplaceAll(e.Text, "_", "")
		switch e.Kind {
		case INT:
			if n, err := strconv.ParseInt(t, 0, 64); err == nil {
				return n
			}
		case FLOAT:
			if n, err := strconv.ParseFloat(t, 64); err == nil {
				return n
			}
		case STR:
			return e.Text
		case KEYWORD:
			if t != "nil" {
				return t == "true"
			}
		}
	case *Ident:
		if v := g.find(e.Name); v != nil {
			return v.val
		}
	case *Unary:
		switch x := g.eval(e.X).(type) {
		case int64:
			if e.Op == "-" {
				return -x
			}
		case float64:
			if e.Op == "-" {
				return -x
			}
		case bool:
			if e.Op == "!" {
				return !x
			}
		}
	case *Call:
		if i, ok := e.Fn.(*Ident); ok && i.Name == "len" && len(e.Args) == 1 && g.find("len") == nil && g.fns["len"] == nil {
			if l, ok := e.Args[0].(*List); ok {
				return int64(len(l.Items))
			}
			if s, ok := g.eval(e.Args[0]).(string); ok {
				return int64(len(s))
			}
		}
	case *Binary:
		l, r := g.eval(e.L), g.eval(e.R)
		if e.Op == "&&" || e.Op == "||" {
			stop := e.Op == "||" // the value that decides on its own
			if l == stop || r == stop {
				return stop
			}
			if l == nil || r == nil {
				return nil
			}
			return !stop
		}
		if a, ok := l.(int64); ok {
			if b, ok := r.(float64); ok {
				return compare(e.Op, float64(a), b)
			}
			if b, ok := r.(int64); ok {
				small := func(n int64) bool { return n < 1<<31 && n > -1<<31 }
				if small(a) && small(b) {
					switch e.Op {
					case "+":
						return a + b
					case "-":
						return a - b
					case "*":
						return a * b
					case "/", "%":
						if b == 0 {
							return nil
						} else if e.Op == "/" {
							return a / b
						}
						return a % b
					}
				}
				return compare(e.Op, a, b)
			}
		}
		if a, ok := l.(float64); ok {
			if b, ok := r.(int64); ok {
				return compare(e.Op, a, float64(b))
			}
			if b, ok := r.(float64); ok {
				return compare(e.Op, a, b)
			}
		}
		if a, ok := l.(string); ok {
			if b, ok := r.(string); ok {
				return compare(e.Op, a, b)
			}
		}
		if a, ok := l.(bool); ok {
			if b, ok := r.(bool); ok && (e.Op == "==" || e.Op == "!=") {
				return (a == b) == (e.Op == "==")
			}
		}
	}
	return nil
}

func compare[T int64 | float64 | string](op string, a, b T) any {
	switch op {
	case "==":
		return a == b
	case "!=":
		return a != b
	case "<":
		return a < b
	case "<=":
		return a <= b
	case ">":
		return a > b
	case ">=":
		return a >= b
	}
	return nil
}

// guess names something that looks like n: "did you mean".
func (g *gen) guess(n string, types bool) string {
	var all []string
	if types {
		for k := range basic {
			all = append(all, k)
		}
	} else {
		for _, s := range g.scopes {
			for k := range s {
				all = append(all, k)
			}
		}
		for k := range builtins {
			all = append(all, k)
		}
	}
	for k := range g.names {
		all = append(all, k)
	}
	sort.Strings(all)
	best, at := "", len(n)/3+1
	for _, k := range all {
		if d := distance(strings.ToLower(n), strings.ToLower(k)); d < at || d == at && best == "" && len(n) > 3 {
			best, at = k, d
		}
	}
	if best == "" {
		if other := map[string]string{"string": "str", "double": "float", "integer": "int", "println": "print", "printf": "print", "null": "nil", "none": "nil", "None": "nil", "var": "let", "def": "fn", "append": "push"}[n]; other != "" {
			best = other
		}
	}
	if best == "" {
		return ""
	}
	return ". Do you mean " + best + "?"
}

func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		last := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			last, row[j] = row[j], min(row[j]+1, row[j-1]+1, last+cost)
		}
	}
	return row[len(b)]
}
