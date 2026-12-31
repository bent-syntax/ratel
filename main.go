// Ratel: a small language in the style of Rattle that makes programs for Windows and Linux from the same source. See README.md.
package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	goparser "go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed rt/rt.go
var runtimeSource string

//go:embed rt/web/web.go
var webSource string

//go:embed rt/leak/leak.go
var leakSource string

const usage = `ratel run file.ratel [words]     build and start
      --leaks                    (before the file) say at the end which lines keep using more memory
ratel build file.ratel           make a program for this computer
      -o name                    the name of the program
      --os windows|linux|all     for another system
      --fast                     leave out requires, ensures and assert
ratel test file.ratel            run the tests in the file and look for memory leaks
      --leaks                    (before the file) also in tests that are slow or reach outside the program
ratel check file.ratel           only look for mistakes
ratel get                        the addons: which there are, and which are on this computer
ratel get speech                 get one, once. --os windows|linux|all for another system
`

func main() {
	if len(os.Args) > 1 && os.Args[1] == "get" {
		if err := get(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 3 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}
	if err := command(os.Args[1], os.Args[2:]); err != nil {
		var done *exec.ExitError
		if errors.As(err, &done) { // the program of the user stopped with this code
			os.Exit(done.ExitCode())
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func command(cmd string, args []string) error {
	file, out, system, fast, mode := "", "", runtime.GOOS, false, "run"
	if cmd == "test" {
		mode = "test"
	}
	var rest []string
	for i := 0; i < len(args); i++ {
		value := func() (string, error) {
			if i++; i >= len(args) {
				return "", fmt.Errorf("%s needs something behind it", args[i-1])
			}
			return args[i], nil
		}
		var err error
		switch a := args[i]; {
		case a == "--leaks" && cmd == "test":
			mode = "testleaks"
		case file != "" && (cmd == "run" || cmd == "test"):
			if a == "--leaks" {
				fmt.Fprintln(os.Stderr, "note: --leaks goes to your program now. For the leak check, put it before the file")
			}
			rest = append(rest, a) // for the program
		case a == "--fast":
			fast = true
		case a == "--leaks" && cmd == "run":
			mode = "leaks"
		case a == "-o" && cmd == "build":
			out, err = value()
		case a == "--os" && cmd == "build":
			system, err = value()
		case strings.HasPrefix(a, "-"):
			err = fmt.Errorf("I don't know %s\n%s", a, usage)
		case file != "":
			err = fmt.Errorf("one file at a time: %s and %s", file, a)
		default:
			file = a
		}
		if err != nil {
			return err
		}
	}
	if file == "" {
		return errors.New("which file?\n" + usage)
	}
	if !strings.EqualFold(filepath.Ext(file), ".ratel") {
		return fmt.Errorf("%s: the name of a Ratel file ends with .ratel", file)
	}
	name := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	switch cmd {
	case "run", "test":
		p, err := prepare(file, fast, mode)
		if err != nil {
			return err
		}
		exe, err := p.program(name)
		if err != nil {
			return err
		}
		errs := &crashFilter{}
		defer errs.end()
		c := exec.Command(exe, rest...)
		c.Stdin, c.Stdout, c.Stderr = os.Stdin, os.Stdout, errs
		c.WaitDelay = time.Second                            // a program that it started may live on
		signal.Notify(make(chan os.Signal, 1), os.Interrupt) // Ctrl+C is for the program. With signal.Ignore, Windows stops ratel too
		if err = c.Start(); err != nil {                     // damaged: make it again
			os.Remove(exe)
			if exe, err = p.program(name); err != nil {
				return err
			}
			c = &exec.Cmd{Path: exe, Args: append([]string{exe}, rest...), Stdin: os.Stdin, Stdout: os.Stdout, Stderr: errs, WaitDelay: time.Second}
			if err = c.Start(); err != nil {
				return err
			}
		}
		if err = c.Wait(); errors.Is(err, exec.ErrWaitDelay) {
			err = nil // it ended well, and left another program running
		}
		return err
	case "check":
		p, err := prepare(file, fast, "check")
		if err != nil {
			return err
		}
		if err = p.build("", runtime.GOOS); err == nil {
			fmt.Println("no mistakes found")
		}
		return err
	case "build":
		systems := []string{system}
		if system == "all" {
			systems = []string{"windows", "linux"}
		} else if system != "windows" && system != "linux" {
			return fmt.Errorf("--os %s: choose windows, linux or all", system)
		}
		start := time.Now()
		p, err := prepare(file, fast, "run")
		if err != nil {
			return err
		}
		for _, s := range systems {
			to := out
			if info, err := os.Stat(to); to == "" || strings.HasSuffix(to, "/") || strings.HasSuffix(to, `\`) || err == nil && info.IsDir() {
				to = filepath.Join(to, name)
			}
			if s == "windows" || system == "all" {
				to = strings.TrimSuffix(to, ".exe") + exeOf(s)
			}
			full, err := filepath.Abs(to)
			if err != nil {
				return err
			}
			if info, err := os.Stat(full); err == nil && info.IsDir() {
				return fmt.Errorf("%s is a folder: choose another name for the program with -o", to)
			}
			if sameFile(full, file) {
				return fmt.Errorf("the program would overwrite its own source %s: choose another name with -o", file)
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				return err
			}
			if err := p.build(full, s); err != nil {
				return err
			}
			fmt.Printf("%s for %s, %.2f s\n", to, s, time.Since(start).Seconds())
			start = time.Now()
		}
		return nil
	}
	return errors.New("I don't know " + cmd + "\n" + usage)
}

func sameFile(a, b string) bool {
	x, err1 := os.Stat(a)
	y, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

func exeOf(system string) string {
	if system == "windows" {
		return ".exe"
	}
	return ""
}

// load reads a file and the .ratel files it uses.
func load(root, path string, from Pos, seen map[string]*Source, prog *Program) {
	full, _ := filepath.Abs(path)
	if seen[full] != nil {
		return
	}
	b, err := os.ReadFile(full)
	if err != nil {
		fail(from, "I cannot read %s: %v", path, errors.Unwrap(err))
	}
	name, err := filepath.Rel(root, full)
	if err != nil {
		name = filepath.Base(full)
	}
	if !utf8.Valid(b) {
		fail(from, "%s is not saved as UTF-8. Save it again in your editor with the encoding UTF-8", path)
	}
	src := &Source{Name: filepath.ToSlash(name), Text: string(b)}
	seen[full] = src
	mine := &Program{}
	parse(src, mine)
	var packages []Use
	for _, u := range mine.Uses {
		if strings.HasSuffix(u.Path, ".ratel") {
			load(root, filepath.Join(filepath.Dir(full), filepath.FromSlash(u.Path)), u.Pos, seen, prog)
		} else {
			packages = append(packages, u)
		}
	}
	prog.Uses = append(prog.Uses, packages...)
	prog.Fns = append(prog.Fns, mine.Fns...)
	prog.Structs = append(prog.Structs, mine.Structs...)
	prog.Enums = append(prog.Enums, mine.Enums...)
	prog.Traits = append(prog.Traits, mine.Traits...)
	prog.Lets = append(prog.Lets, mine.Lets...)
	prog.Tests = append(prog.Tests, mine.Tests...)
}

// compile gives the Go source of a program.
func compile(file string, fast bool, mode string) (code string, err error) {
	full, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	root, seen := filepath.Dir(full), map[string]*Source{}
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(Err)
			if !ok {
				panic(r)
			}
			if e.Pos.File == nil {
				err = errors.New(file + ": " + e.Msg)
			} else {
				err = errors.New(message(root, e.Pos.File.Name, e.Pos.Line, e.Msg, e.Pos.File.Text))
			}
		}
	}()
	prog := &Program{}
	load(root, full, Pos{}, seen, prog)
	return generate(prog, fast, mode), nil
}

// message shows a mistake with the line of source it is about.
func message(root, name string, line int, msg, text string) string {
	shown := name
	if wd, err := os.Getwd(); err == nil {
		if r, err := filepath.Rel(wd, filepath.Join(root, filepath.FromSlash(name))); err == nil && len(r) < len(filepath.Join(root, name)) {
			shown = r
		}
	}
	s := fmt.Sprintf("%s:%d: %s", shown, line, msg)
	if ls := strings.Split(text, "\n"); line >= 1 && line <= len(ls) {
		if t := strings.TrimSpace(ls[line-1]); t != "" {
			s += "\n    " + t
		}
	}
	return s
}

// project is the Go project of a program in the cache folder. Its files have a hash of what is in them in their name,
// so that two ratel commands on the same file at the same time do not get in each other's way.
type project struct{ dir, root, code, source string }

func hash(text ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(text, "\x00"))))[:16]
}

func prepare(file string, fast bool, mode string) (*project, error) {
	code, err := compile(file, fast, mode)
	if err != nil {
		return nil, err
	}
	full, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	p := &project{root: filepath.Dir(full), code: code, source: "main" + hash(code) + ".go"}
	extra := ""
	if strings.Contains(code, "\"ratel.app/addon/") {
		extra = addonHash()
	}
	p.dir = filepath.Join(cache, "ratel", hash(full, fmt.Sprint(fast), mode, runtimeSource, webSource, leakSource, extra))
	if extra != "" {
		if err := writeAddons(p.dir); err != nil {
			return nil, err
		}
	}
	for name, text := range map[string]string{"go.mod": "module ratel.app\n\ngo 1.23\n", p.source: code, "rt/rt.go": runtimeSource, "web/web.go": webSource, "leak/leak.go": leakSource} {
		at := filepath.Join(p.dir, filepath.FromSlash(name))
		if old, err := os.ReadFile(at); err == nil && string(old) == text {
			now := time.Now()
			os.Chtimes(at, now, now) // in use: another ratel must not clean it away
			continue
		}
		if err := save(at, text); err != nil {
			return nil, err
		}
	}
	// what older versions of the source left
	old, _ := filepath.Glob(filepath.Join(p.dir, "*"))
	for _, o := range old {
		n := filepath.Base(o)
		if info, err := os.Stat(o); err == nil && !info.IsDir() && n != "go.mod" && n != p.source && !strings.Contains(n, hash(code)) && !(strings.HasPrefix(n, "packages") && strings.HasSuffix(n, ".txt")) && time.Since(info.ModTime()) > time.Minute {
			os.Remove(o) // fails for a program that still runs: then it goes next time
		}
	}
	return p, nil
}

// save writes a file in one go: another ratel never sees half of it.
func save(at, text string) error {
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(at), "part")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(text)
	if err2 := f.Close(); err == nil {
		err = err2
	}
	if err == nil {
		err = into(f.Name(), at)
	}
	return err
}

// into gives a file its name. When another ratel was first, its file is just as good.
func into(from, to string) error {
	err := os.Rename(from, to)
	if _, there := os.Stat(to); err != nil && there == nil {
		return nil
	}
	return err
}

// program gives the path of the program for run and test. Nothing changed: nothing to build.
func (p *project) program(name string) (string, error) {
	exe := filepath.Join(p.dir, name+"-"+hash(p.code)+exeOf(runtime.GOOS))
	if info, err := os.Stat(exe); err == nil && info.Size() > 0 {
		now := time.Now()
		os.Chtimes(exe, now, now)
		return exe, nil
	}
	part := filepath.Join(p.dir, fmt.Sprintf("part%d%s", os.Getpid(), exeOf(runtime.GOOS)))
	defer os.Remove(part)
	if err := p.build(part, runtime.GOOS); err != nil {
		return "", err
	}
	return exe, into(part, exe)
}

const noGo = "Ratel needs Go to make programs. Install it from https://go.dev/dl"

// build makes a program out of the Go source. It starts Go's compiler and linker itself, because that is three times faster than go build.
// Without out it only looks for mistakes.
func (p *project) build(out, system string) error {
	list, tools, err := p.packages(system)
	if err != nil {
		return err
	}
	run := func(name string, args ...string) error {
		c := exec.Command(filepath.Join(tools, name+exeOf(runtime.GOOS)), args...)
		c.Dir = p.dir
		c.Env = goEnv(system)
		if b, err := c.CombinedOutput(); err != nil {
			return errors.New(p.translate(string(b) + "\n" + err.Error()))
		}
		return nil
	}
	forgotten := make(chan string, 1)
	go func() { forgotten <- p.forgotten(list) }()
	object := fmt.Sprintf("part%d%s.a", os.Getpid(), system)
	defer os.Remove(filepath.Join(p.dir, object))
	if err := run("compile", "-o", object, "-p", "main", "-lang=go1.23", "-complete", "-importcfg", list, "-trimpath", p.dir+"=>ratel.app", "-pack", p.source); err != nil {
		return err
	}
	if text := <-forgotten; text != "" {
		return errors.New(p.translate(text))
	}
	if out == "" {
		return nil
	}
	err = run("link", "-o", out, "-importcfg", list, "-s", "-w", "-buildmode=exe", object)
	if err != nil && strings.Contains(err.Error(), "cannot create ") {
		return fmt.Errorf("%s cannot be written. Does that program still run?", out)
	}
	return err
}

func goEnv(system string) []string {
	return append(os.Environ(), "CGO_ENABLED=0", "GOOS="+system, "GOARCH=amd64", "GOAMD64=v1", "GOFLAGS=", "GOWORK=off", "GO111MODULE=on", "GOTOOLCHAIN=local", "GOEXPERIMENT=")
}

// packages gives a file that says where the compiled packages of Go are, and the folder of Go's tools. go list makes them;
// that takes a second, so it only happens again when the imports, Ratel or Go change.
func (p *project) packages(system string) (list, tools string, err error) {
	goExe, err := exec.LookPath("go")
	if err != nil {
		return "", "", errors.New(noGo)
	}
	info, err := os.Stat(goExe)
	if err != nil {
		return "", "", err
	}
	key := fmt.Sprintf("%s %d %d", goExe, info.Size(), info.ModTime().UnixNano())
	for _, l := range strings.Split(p.code, "\n") {
		if strings.HasPrefix(l, "import ") {
			key += " " + l
		}
	}
	list = "packages" + hash(key, system) + ".txt"
	b, _ := os.ReadFile(filepath.Join(p.dir, list))
	first, rest, _ := strings.Cut(string(b), "\n")
	if tools = strings.TrimPrefix(first, "# "); allThere(rest) {
		return list, tools, nil
	}
	ask := func(args ...string) (string, error) {
		c := exec.Command(goExe, args...)
		c.Dir = p.dir
		c.Env = goEnv(system)
		var bad strings.Builder
		c.Stderr = &bad
		b, err := c.Output()
		if err != nil {
			return "", errors.New(p.translate(bad.String() + "\n" + err.Error()))
		}
		return string(b), nil
	}
	packages, err := ask("list", "-trimpath", "-export", "-deps", "-f", `{{if and .Export (ne .ImportPath "command-line-arguments")}}packagefile {{.ImportPath}}={{.Export}}{{end}}`, p.source)
	if err != nil {
		return "", "", err
	}
	if tools, err = ask("env", "GOTOOLDIR"); err != nil {
		return "", "", err
	}
	tools = strings.TrimSpace(tools)
	return list, tools, save(filepath.Join(p.dir, list), "# "+tools+"\n"+packages+"# end\n")
}

// allThere: the list is complete, and Go still has the packages. It throws them away when they were not used for some days.
func allThere(packages string) bool {
	for _, l := range strings.Split(packages, "\n") {
		if _, at, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			if _, err := os.Stat(at); err != nil {
				return false
			}
		}
	}
	return strings.HasSuffix(packages, "# end\n")
}

// forgotten finds what Go allows and Ratel does not, and what only Go's own type checker can see: errors of functions in its packages
// that nobody looks at, a whole number that is divided by 2.0, and a loop over a text.
func (p *project) forgotten(list string) string {
	files := map[string]string{}
	b, _ := os.ReadFile(filepath.Join(p.dir, list))
	for _, l := range strings.Split(string(b), "\n") {
		if name, at, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(l), "packagefile "), "="); ok {
			files[name] = at
		}
	}
	fset := token.NewFileSet()
	f, err := goparser.ParseFile(fset, filepath.Join(p.dir, p.source), p.code, goparser.SkipObjectResolution)
	if err != nil {
		return "" // the compiler tells
	}
	info := &types.Info{Types: map[ast.Expr]types.TypeAndValue{}, Uses: map[*ast.Ident]types.Object{}}
	conf := types.Config{Error: func(error) {}, Importer: importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) { return os.Open(files[path]) })}
	conf.Check("main", fset, []*ast.File{f}, info)
	text := ""
	tell := func(n ast.Node, s string, a ...any) {
		text += fmt.Sprintf("%s: %s\n", fset.Position(n.Pos()), fmt.Sprintf(s, a...))
	}
	ast.Inspect(f, func(n ast.Node) bool {
		var c *ast.CallExpr
		switch n := n.(type) {
		case *ast.ExprStmt:
			c, _ = n.X.(*ast.CallExpr)
		case *ast.CallExpr: // print(f()) would show the error too
			if len(n.Args) == 1 {
				x, _ := n.Fun.(*ast.SelectorExpr)
				if _, many := info.Types[n.Args[0]].Type.(*types.Tuple); many && (x == nil || x.Sel.Name != "Last") { // rt.Last is ? and catch
					c, _ = n.Args[0].(*ast.CallExpr)
				}
			}
		case *ast.BinaryExpr:
			t, ok := info.Types[n].Type.(*types.Basic)
			if ok && t.Info()&types.IsInteger != 0 && info.Types[n].Value == nil && n.Op != token.SHL && n.Op != token.SHR {
				for _, x := range []ast.Expr{n.X, n.Y} {
					ast.Inspect(x, func(y ast.Node) bool {
						if l, ok := y.(*ast.BasicLit); ok && l.Kind == token.FLOAT && info.Types[x].Value != nil {
							tell(l, "%s is not a whole number, but the other side is one, so the result would be a whole number too. Write float( ) around the other side, or leave out the point", l.Value)
						}
						return true
					})
				}
			}
		case *ast.RangeStmt:
			t := info.Types[n.X].Type
			if t == nil {
				break
			}
			one := false
			if p, ok := n.X.(*ast.ParenExpr); ok {
				_, one = p.X.(*ast.ParenExpr)
			}
			switch u := t.Underlying().(type) {
			case *types.Basic:
				if u.Info()&types.IsString != 0 {
					tell(n, "for the characters of a text: for c in chars(s) { ... }")
				}
			case *types.Map:
				if one {
					tell(n, "a map has keys and values: for key, value in m { ... }, or for key in keys(m) { ... }")
				}
			}
		}
		if c == nil {
			return true
		}
		t := info.Types[c].Type
		if many, ok := t.(*types.Tuple); ok && many.Len() > 0 {
			t = many.At(many.Len() - 1).Type()
		}
		if t == nil || t.String() != "error" {
			return true
		}
		name := "this function"
		if x, ok := c.Fun.(*ast.SelectorExpr); ok {
			name = strings.ToLower(x.Sel.Name[:1]) + x.Sel.Name[1:]
			from := ""
			if o := info.Uses[x.Sel]; o != nil && o.Pkg() != nil {
				from = o.Pkg().Path()
			}
			if t, ok := info.Types[x.X].Type.(*types.Named); ok && t.Obj().Pkg() != nil {
				from = t.Obj().Pkg().Path() // the write of a hash comes from io
			}
			switch from {
			case "fmt":
				if strings.HasPrefix(name, "print") || strings.HasPrefix(name, "fprint") {
					return true
				}
			case "strings", "bytes", "hash", "ratel.app/rt": // these never fail in practice
				return true
			}
		}
		tell(c, "%s can fail. Put ? behind it to pass the error on, or catch err { ... } to handle it here", name)
		return true
	})
	return text
}

// crashFilter passes on what a program writes to stderr. What Go tells about a crash that Ratel could not catch, such as a function
// that calls itself for ever, becomes one line and the places in the Ratel source.
type crashFilter struct {
	sync.Mutex
	line, held []byte
	half       bool // the line that is on the screen now has no end yet
}

func (f *crashFilter) Write(b []byte) (int, error) {
	f.Lock()
	defer f.Unlock()
	if f.held != nil {
		f.held = append(f.held, b...)
		return len(b), nil
	}
	f.line = append(f.line, b...)
	done := 0
	for done < len(f.line) {
		rest, begin := f.line[done:], false
		for _, start := range []string{"panic: ", "fatal error: ", "runtime: goroutine stack exceeds"} {
			if f.half {
			} else if bytes.HasPrefix(rest, []byte(start)) {
				os.Stderr.Write(f.line[:done])
				f.held, f.line = bytes.Clone(rest), nil
				time.AfterFunc(time.Second, func() { // it still runs: this was no crash, only a line that looks like it
					f.Lock()
					defer f.Unlock()
					f.half = !bytes.HasSuffix(f.held, []byte("\n"))
					os.Stderr.Write(f.held)
					f.held = nil
				})
				return len(b), nil
			} else {
				begin = begin || strings.HasPrefix(start, string(rest))
			}
		}
		if begin {
			break // wait for the rest of the line
		}
		n := bytes.IndexByte(rest, '\n')
		if f.half = n < 0; f.half {
			n = len(rest) - 1 // half a line, such as a question
		}
		done += n + 1
	}
	os.Stderr.Write(f.line[:done])
	f.line = append(f.line[:0], f.line[done:]...)
	return len(b), nil
}

func (f *crashFilter) end() {
	f.Lock()
	defer f.Unlock()
	os.Stderr.Write(f.line)
	if f.held == nil {
		return
	}
	text, places, last := string(f.held), "", ""
	msg := regexp.MustCompile(`(?m)^(?:panic|fatal error): (.*)$`).FindStringSubmatch(text)
	n := 0
	for _, m := range regexp.MustCompile(`ratel\.src/(.+\.ratel:\d+)`).FindAllStringSubmatch(text, -1) {
		if m[1] != last && n < 8 {
			places += "\n  " + strings.ReplaceAll(m[1], "up__/", "../")
			last = m[1]
			n++
		}
	}
	if msg == nil || n == 0 {
		os.Stderr.Write(f.held)
		return
	}
	switch what := msg[1]; {
	case what == "stack overflow":
		fmt.Fprintln(os.Stderr, "crash: a function calls itself again and again, without an end"+places)
	case strings.HasPrefix(what, "concurrent map"):
		fmt.Fprintln(os.Stderr, "crash: a map was changed in two places at once, by a parallel for or by work in the background"+places)
	case what == "all goroutines are asleep - deadlock!":
		fmt.Fprintln(os.Stderr, "crash: everything waits for something that never comes"+places)
	default:
		what = regexp.MustCompile(`^rt\.Broke\("(.*)"\)`).ReplaceAllString(what, "$1")
		what = strings.TrimPrefix(what, "runtime error: ")
		fmt.Fprintln(os.Stderr, "crash: "+strings.TrimSuffix(what, " [recovered]")+places)
	}
}

var goError = regexp.MustCompile(`^(?:.*ratel\.src[/\\])(.+?):(\d+)(?::\d+)?: (.*)$`)

// translate turns the messages of Go into messages about the Ratel source.
func (p *project) translate(text string) string {
	seen := map[string]bool{}
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if m := goError.FindStringSubmatch(l); m != nil {
			n, _ := strconv.Atoi(m[2])
			name := strings.ReplaceAll(filepath.ToSlash(m[1]), "up__/", "../")
			src, _ := os.ReadFile(filepath.Join(p.root, filepath.FromSlash(name)))
			if s := message(p.root, name, n, ratelWords(m[3]), string(src)); !seen[s] && !strings.Contains(l, "other declaration of") {
				seen[s] = true
				out = append(out, s)
			}
		} else if strings.HasPrefix(l, "\t") && len(out) > 0 && !strings.Contains(l, "other declaration of") {
			out[len(out)-1] += "\n    " + ratelWords(strings.TrimSpace(l))
		}
	}
	if len(out) == 0 {
		return "Go could not build this:\n" + text
	}
	return strings.Join(out, "\n")
}

var words = []struct {
	from *regexp.Regexp
	to   string
}{
	{regexp.MustCompile(` \(declared at [^)]*\)$`), ""},
	{regexp.MustCompile(`\binterface ?\{\}`), "any"},
	{regexp.MustCompile(`\buint8\b`), "byte"},
	{regexp.MustCompile(`\bint(8|16|32|64)\b`), "i$1"},
	{regexp.MustCompile(`\buint(16|32|64)\b`), "u$1"},
	{regexp.MustCompile(`\bfloat32\b`), "f32"},
	{regexp.MustCompile(`\bfloat64\b`), "float"},
	{regexp.MustCompile(`\bstring\b`), "str"},
	{regexp.MustCompile(`\brt_result\b`), "result"},
	{regexp.MustCompile(`\bXǃ`), ""},
	{regexp.MustCompile(`\w+ǃ([A-Z]\w*)`), "$1"},
	{regexp.MustCompile(`ǃ\w*`), ""},
	{regexp.MustCompile(`\brt_\w+\b`), "this value"},
	{regexp.MustCompile(`\(untyped (\w+) constant[^)]*\)`), "($1)"},
	{regexp.MustCompile(`\buntyped (\w+)`), "$1"},
	{regexp.MustCompile(`\bfunc\(([\w.]+ )?([\w.&\[\]{}: ]*)\) (\w[\w.]*|[\[{&][\w.\[\]{}: &]+)`), "fn($2) -> $3"},
	{regexp.MustCompile(`(^| |\(|\[|: )\*(\w)`), "$1&$2"},
}

// goTypes are a list and a map in Go. They can stand in each other, so this goes on until nothing changes.
var goTypes = []*regexp.Regexp{regexp.MustCompile(`\bmap\[([\w.]+)\]([\w.*]+|\{[^{}]*\}|\[[\w.*]+\])`), regexp.MustCompile(`(^|[^\w\]])\[\]([\w.*]+|\{[^{}]*\}|\[[^\[\]]+\])`)}

// hints replace a whole message of Go.
var hints = []struct {
	from *regexp.Regexp
	to   string
}{
	{regexp.MustCompile(`cannot assign to struct field (.*) in map`), "what is in a map cannot change in its place. Take it out, change it and put it back: let mut x = m[key], then x.n = 1, then m[key] = x"},
	{regexp.MustCompile(`cannot call pointer method (\w+) on|cannot take address of (.*)`), "this cannot change here. A let does not change: write let mut where it is made. What is in a map: take it out, change it and put it back"},
	{regexp.MustCompile(`(\w[\w.]*) undefined \(type (.+) has no field or method (\w+).*`), "$2 has no field or function with this name: $1"},
	{regexp.MustCompile(`cannot convert (.+) \((?:untyped )?float.*\) to type (int|byte|[iu]\d+)\b.*`), "$1 is not a whole number. Use math.round, math.floor or math.trunc first"},
	{regexp.MustCompile(`cannot use \(?(.+?)\)? \(.*\) as (\w+) value in .*\(overflows\)|^\(?(.+?)\)? \(int\) overflows (\w+)`), "$1$3 is too big for $2$4"},
	{regexp.MustCompile(`cannot use (.+) \(float\) as (int|byte|[iu]\d+) value in .*truncated.*`), "$1 is not a whole number, and here it must be one ($2)"},
	{regexp.MustCompile(`.*need type assertion.*|cannot index .*interface type any.*|.*of interface type any\).*undefined.*`), "what is in an any has no type that is known here. Read JSON into a struct, or make text of it with str(x) and use parse_int or parse_float"},
	{regexp.MustCompile(`.*in call to rt\.List, (?:mismatched types|type|default type) (.+?) (?:and|of .* does not match inferred type) (.+?)(?: for .*| \(cannot infer.*)`), "the items of a list must have one type: here $1 and $2"},
	{regexp.MustCompile(`.*(?:in call to rt\.Two|rt\.Two\(|does not satisfy .*~int).*`), "from..to needs two whole numbers of one type. For the items of a list: for x in list { ... }"},
	{regexp.MustCompile(`.*in call to rt\.Equal, .*?type (.+) of (.+) does not match (?:inferred )?type (.+) for T.*`), "equal needs two values of one type: here $3 and $1"},
	{regexp.MustCompile(`.*in call to rt\.(?:Map|Filter), type (fn\(.*?\)).* does not match inferred type (fn\(.*?\)).*`), "the function gets the items of the list, so it must be $2 and not $1"},
	{regexp.MustCompile(`.*in call to rt\.Equal, mismatched types (\w+) and (\w+).*`), "equal needs two values of one type: here $1 and $2"},
	{regexp.MustCompile(`cannot slice .*unaddressable.*`), "put this in a let on the line above, and take the piece of that"},
	{regexp.MustCompile(`assignment mismatch: 2 variables but (.+) returns 1 value`), "$1 cannot fail, so ? or catch has nothing to do here"},
	{regexp.MustCompile(`in call to rt\.(?:Keys|Sort|SortBy), (?:.*) does not match inferred type .*`), "sort_by takes a function that gives what to sort on: sort_by(people, fn(p: Person) -> int { p.age })"},
	{regexp.MustCompile(`^(.+) does not satisfy (?:rt\.Ord|cmp\.Ordered).*`), "$1 has no order: only numbers and texts can be sorted or compared with < and >"},
	{regexp.MustCompile(`^(.+) does not satisfy (?:rt\.)?Number.*`), "$1 is not a number"},
	{regexp.MustCompile(`.*in call to rt\.OnlyLists.*`), "a parallel for goes over a list or a range, and it can only change separate places in a list, not in a map"},
	{regexp.MustCompile(`.*does not implement (\w+) \(method (\w+) has pointer receiver\)`), "$2 changes the value itself, so $1 needs a reference: write & in front of the variable"},
	{regexp.MustCompile(`.*struct containing .*func.* cannot be compared.*|.*struct containing .* cannot be compared.*`), "this has a list or map in it, so == does not work. Use equal(a, b)"},
}

var builtinName = regexp.MustCompile(`\brt\.([A-Z]\w*)`)

// snake makes sort_by of rt.SortBy.
func snake(s string) string {
	return strings.ToLower(regexp.MustCompile(`([a-z])([A-Z])`).ReplaceAllString(strings.TrimPrefix(s, "rt."), "${1}_$2"))
}

func ratelWords(s string) string {
	for before := ""; before != s; {
		before = s
		s = goTypes[1].ReplaceAllString(goTypes[0].ReplaceAllString(s, "{$1: $2}"), "$1[$2]")
	}
	for _, w := range words {
		s = w.from.ReplaceAllString(s, w.to)
	}
	for _, h := range hints {
		if m := h.from.FindStringSubmatchIndex(s); m != nil {
			return builtinName.ReplaceAllStringFunc(string(h.from.ExpandString(nil, h.to, s, m)), snake)
		}
	}
	s = builtinName.ReplaceAllStringFunc(s, snake)
	switch {
	case strings.Contains(s, "assignment mismatch") && strings.Contains(s, "returns 2 values"):
		s += "\n    If this call can fail: put ? behind it, or catch err { ... }, or write let value, err = ..."
	case strings.HasPrefix(s, "multiple-value") && strings.Contains(s, "error)"):
		s = "this call gives a value and an error" + "\n    It can fail: put ? behind it, or catch err { ... }, or write let value, err = ..."
	case strings.Contains(s, "can only be compared to nil"):
		s += "\n    Compare lists and maps with equal(a, b)"
	case strings.Contains(s, "mismatched types int and float"), strings.Contains(s, "mismatched types float and int"):
		s += "\n    Make one of them the same: float(x) or int(x)"
	}
	return s
}
