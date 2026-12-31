// Package rt is what every Ratel program carries with it: the built-in functions and the messages of a crash.
package rt

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Ord = cmp.Ordered
type Number interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~float32 | ~float64
}

// ---------- text ----------

// S puts values behind each other as text.
func S(vs ...any) string {
	if len(vs) == 1 {
		if s, ok := vs[0].(string); ok {
			return s
		}
	}
	b := make([]byte, 0, 64)
	for _, v := range vs {
		b = add(b, v, false, nil)
	}
	return string(b)
}

// Shown is every struct, enum and variant of a program: its name and its fields.
type Shown interface {
	Showǃ() (name string, variant bool, kv []any)
}

// Variant is what an enum shows.
func Variant(v any) (string, bool, []any) {
	if s, ok := v.(Shown); ok {
		return s.Showǃ()
	}
	return "nil", true, nil
}

// add puts a value behind b. path: the references, lists and maps around it, because one that holds itself would go on for ever.
func add(b []byte, v any, inside bool, path []uintptr) []byte {
	switch v := v.(type) {
	case string:
		if inside {
			return strconv.AppendQuote(b, v)
		}
		return append(b, v...)
	case int:
		return strconv.AppendInt(b, int64(v), 10)
	case float64:
		return addFloat(b, v, 64)
	case float32:
		return addFloat(b, float64(v), 32)
	case nil:
		return append(b, "nil"...)
	case []byte:
		if !inside {
			return append(b, v...)
		}
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		if r.IsNil() && r.Kind() == reflect.Pointer {
			return append(b, "nil"...)
		}
		if p := r.Pointer(); r.Kind() == reflect.Pointer || r.Len() > 0 {
			if slices.Contains(path, p) && len(path) > 0 {
				return append(b, "..."...)
			}
			if r.Kind() != reflect.Slice || r.Type().Elem().Kind() > reflect.Complex128 {
				path = append(path[:len(path):len(path)], p)
			}
		}
	}
	switch v := v.(type) {
	case error:
		return append(b, v.Error()...)
	case Shown:
		name, variant, kv := v.Showǃ()
		if b = append(b, name...); variant && len(kv) == 0 {
			return b
		}
		b = append(b, "{("[btoi(variant)])
		for i := 0; i < len(kv); i += 2 {
			if i > 0 {
				b = append(b, ", "...)
			}
			if !variant {
				b = append(append(b, kv[i].(string)...), ": "...)
			}
			b = add(b, kv[i+1], true, path)
		}
		return append(b, "})"[btoi(variant)])
	case fmt.Stringer:
		return append(b, v.String()...)
	}
	switch r.Kind() {
	case reflect.Pointer:
		if r.Elem().Kind() != reflect.Struct {
			return add(b, r.Elem().Interface(), inside, path)
		}
	case reflect.Slice, reflect.Array:
		b = append(b, '[')
		for i := range r.Len() {
			if i > 0 {
				b = append(b, ", "...)
			}
			b = add(b, r.Index(i).Interface(), true, path)
		}
		return append(b, ']')
	case reflect.Map:
		type pair struct{ k, v []byte }
		var ps []pair
		for i := r.MapRange(); i.Next(); {
			ps = append(ps, pair{add(nil, i.Key().Interface(), true, path), add(nil, i.Value().Interface(), true, path)})
		}
		slices.SortFunc(ps, func(x, y pair) int {
			if a, err := strconv.ParseFloat(string(x.k), 64); err == nil {
				if b, err := strconv.ParseFloat(string(y.k), 64); err == nil {
					return cmp.Compare(a, b)
				}
			}
			return slices.Compare(x.k, y.k)
		})
		b = append(b, '{')
		for i, p := range ps {
			if i > 0 {
				b = append(b, ", "...)
			}
			b = append(append(append(b, p.k...), ": "...), p.v...)
		}
		return append(b, '}')
	}
	return fmt.Append(b, v)
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func addFloat(b []byte, v float64, bits int) []byte {
	n := len(b)
	b = strconv.AppendFloat(b, v, 'g', -1, bits)
	if i := slices.Index(b[n:], 'e'); i >= 0 && v < 1e15 && v > -1e15 && (v >= 1e-5 || v <= -1e-5) {
		return strconv.AppendFloat(b[:n], v, 'f', -1, bits)
	}
	return b
}

func Digits(v float64, n int) string { return strconv.FormatFloat(v, 'f', n, 64) }

func Chars(s string) []string {
	out := make([]string, 0, len(s))
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
}

func ParseInt(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if errors.Is(err, strconv.ErrRange) {
		return 0, fmt.Errorf("%s is too big for an int", s)
	} else if err != nil {
		return 0, fmt.Errorf("%q is not a whole number", s)
	}
	return n, nil
}

func ParseFloat(s string) (float64, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	return n, nil
}

// ---------- lists and maps ----------

type Pair[K comparable, V any] struct {
	K K
	V V
}

func List[T any](xs ...T) []T                    { return xs }
func P[K comparable, V any](k K, v V) Pair[K, V] { return Pair[K, V]{k, v} }
func Dict[K comparable, V any](ps ...Pair[K, V]) map[K]V {
	m := make(map[K]V, len(ps))
	for _, p := range ps {
		m[p.K] = p.V
	}
	return m
}

// Copy makes a new list or map with the same items, also of the lists and maps in it. What is behind a reference stays shared.
func Copy[T any](x T) T { return deep(reflect.ValueOf(&x).Elem()).Interface().(T) }

// Val gives x back. In Go only calls happen from left to right for sure, so this fixes when x is read; and what a call gives cannot be changed.
func Val[T any](x T) T { return x }

// Empty is an empty map of the same type.
func Empty[M ~map[K]V, K comparable, V any](M) M { return M{} }

// OnlyLists never runs. It lets Go refuse everything that is not a list.
func OnlyLists[T any]([]T) {}

// Clip hides the free room behind a list: a slice must not reach into it, and a push to a piece must not write in the list.
func Clip[T any](xs []T) []T { return xs[:len(xs):len(xs)] }

// Own is Clip for when Ratel cannot see whether x is a list or a text.
func Own[T any](x T) T {
	if v := reflect.ValueOf(&x).Elem(); v.Kind() == reflect.Slice {
		v.SetCap(v.Len())
	}
	return x
}

// Ref is & for something that has no name yet.
func Ref[T any](x T) *T { return &x }

// Two gives the ends of a range one type: in 1..n the 1 becomes what n is.
func Two[T ~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64](a, b T) (T, T) {
	return a, b
}

// As gives b the type of a.
func As[T any](_, b T) T { return b }

func Equal[T any](a, b T) bool { return same(reflect.ValueOf(&a).Elem(), reflect.ValueOf(&b).Elem()) }

// same looks at what is in lists, maps and structs: an empty list is equal to an empty list, also when one of them was never filled.
func same(a, b reflect.Value) bool {
	if !a.IsValid() || !b.IsValid() {
		return a.IsValid() == b.IsValid()
	}
	if a.Type() != b.Type() { // two things in an any. JSON makes a float of every number
		f := reflect.TypeFor[float64]()
		return a.Kind() <= reflect.Float64 && b.Kind() <= reflect.Float64 && a.CanConvert(f) && b.CanConvert(f) && a.Convert(f).Float() == b.Convert(f).Float()
	}
	switch a.Kind() {
	case reflect.Interface:
		return same(a.Elem(), b.Elem())
	case reflect.Slice, reflect.Array:
		for i := range min(a.Len(), b.Len()) {
			if !same(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return a.Len() == b.Len()
	case reflect.Map:
		for i := a.MapRange(); i.Next(); {
			if v := b.MapIndex(i.Key()); !v.IsValid() || !same(i.Value(), v) {
				return false
			}
		}
		return a.Len() == b.Len()
	case reflect.Struct:
		own := true // a struct of a Go package can have fields that nobody may see
		for i := range a.NumField() {
			f := a.Type().Field(i)
			own = own && (f.IsExported() || f.Name == "_")
		}
		if own {
			for i := range a.NumField() {
				if a.Type().Field(i).Name != "_" && !same(a.Field(i), b.Field(i)) {
					return false
				}
			}
			return true
		}
	}
	return reflect.DeepEqual(a.Interface(), b.Interface())
}
func Get[K comparable, V any](m map[K]V, k K, other V) V {
	if v, ok := m[k]; ok {
		return v
	}
	return other
}
func Has[K comparable, V any](m map[K]V, k K) bool { _, ok := m[k]; return ok }
func Keys[K cmp.Ordered, V any](m map[K]V) []K     { return slices.Sorted(maps.Keys(m)) }
func Contains[T comparable](xs []T, x T) bool      { return slices.Contains(xs, x) }
func Sort[T cmp.Ordered](xs []T) []T               { ys := slices.Clone(xs); slices.Sort(ys); return ys }
func SortBy[T any, K cmp.Ordered](xs []T, key func(T) K) []T {
	ys := slices.Clone(xs)
	slices.SortStableFunc(ys, func(a, b T) int { return cmp.Compare(key(a), key(b)) })
	return ys
}
func Map[T, U any](xs []T, f func(T) U) []U {
	out := make([]U, len(xs))
	for i, x := range xs {
		out[i] = f(x)
	}
	return out
}
func Filter[T any](xs []T, f func(T) bool) []T {
	out := []T{}
	for _, x := range xs {
		if f(x) {
			out = append(out, x)
		}
	}
	return out
}
func Sum[T Number](xs []T) (t T) {
	for _, x := range xs {
		t += x
	}
	return
}
func Abs[T Number](x T) T {
	if x < 0 {
		return -x
	}
	return x
}

// PopIn is pop for a list in a map.
func PopIn[K comparable, T any](m map[K][]T, k K) T {
	xs := m[k]
	x := Pop(&xs)
	m[k] = xs
	return x
}
func Pop[T any](xs *[]T) T {
	n := len(*xs)
	if n == 0 {
		panic(Broke("pop on an empty list"))
	}
	x := (*xs)[n-1]
	*xs = (*xs)[:n-1]
	return x
}

// ---------- the world outside, the same on Windows and Linux ----------

func Print(vs ...any) {
	b := make([]byte, 0, 128)
	for i, v := range vs {
		if i > 0 {
			b = append(b, ' ')
		}
		b = add(b, v, false, nil)
	}
	os.Stdout.Write(append(b, '\n'))
}

var stdin = bufio.NewReader(os.Stdin)

func Input(ask ...string) (string, error) {
	Outside.Store(true)
	if len(ask) > 0 {
		os.Stdout.WriteString(ask[0])
	}
	s, err := stdin.ReadString('\n')
	if err == io.EOF && s != "" {
		err = nil
	} else if err == io.EOF {
		err = errors.New("there is no more input")
	}
	return strings.TrimRight(s, "\r\n"), err
}

func ReadFile(p string) (string, error) { b, err := os.ReadFile(p); return string(b), err }
func WriteFile(p, text string) error {
	Outside.Store(true)
	return os.WriteFile(p, []byte(text), 0o644)
}
func Exists(p string) bool { _, err := os.Stat(p); return err == nil }
func ListDir(p string) ([]string, error) {
	es, err := os.ReadDir(p)
	out := make([]string, 0, len(es))
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out, err
}

// Run starts a program and gives what it prints. The words go to it as they are: no shell looks at them.
func Run(name string, args ...string) (string, error) {
	Outside.Store(true)
	c := exec.Command(name, args...)
	var out, bad strings.Builder
	c.Stdout, c.Stderr = &out, &bad
	if err := c.Run(); err != nil {
		if t := strings.TrimSpace(bad.String()); t != "" {
			return out.String(), fmt.Errorf("%s: %w: %s", filepath.Base(name), err, t)
		}
		return out.String(), fmt.Errorf("%s: %w", filepath.Base(name), err)
	}
	return out.String(), nil
}

func ToJSON(v any) (string, error) {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(Old(v)) // the copy has no lists that were never filled: they would become null
	return strings.TrimSuffix(b.String(), "\n"), err
}

func FromJSON(text string, to any) error {
	err := json.Unmarshal([]byte(text), to)
	var kind *json.UnmarshalTypeError
	var bad *json.SyntaxError
	var place *json.InvalidUnmarshalError
	switch {
	case errors.As(err, &kind):
		t := strings.NewReplacer("float64", "float", "string", "str", "main.", "", "ǃ", "").Replace(kind.Type.String())
		if kind.Field == "" {
			return fmt.Errorf("the JSON has a %s where a %s is needed", kind.Value, t)
		}
		return fmt.Errorf("the JSON has a %s in %s, where a %s is needed", kind.Value, kind.Field, t)
	case errors.As(err, &bad):
		return fmt.Errorf("this is not good JSON: %v (at character %d)", err, bad.Offset)
	case errors.As(err, &place):
		return errors.New("from_json needs & in front of the variable: from_json(text, &x)")
	}
	return err
}

// EnumJSON writes a variant as "Dot" or {"Circle": {"r": 2.5}}.
func EnumJSON(v any) ([]byte, error) {
	if v == nil {
		return []byte("null"), nil
	}
	name, _, kv := v.(Shown).Showǃ()
	if len(kv) == 0 {
		return json.Marshal(name)
	}
	return json.Marshal(map[string]any{name: v})
}

// JSONEnum reads it again. all: an empty one of every variant.
func JSONEnum(text []byte, enum string, all ...Shown) (any, error) {
	name, fields := "", map[string]json.RawMessage{}
	if json.Unmarshal(text, &name) != nil && json.Unmarshal(text, &fields) == nil && len(fields) == 1 {
		for name = range fields {
		}
	}
	for _, v := range all {
		n, _, kv := v.Showǃ()
		if n != name || (len(kv) == 0) != (len(fields) == 0) {
			continue
		}
		p := reflect.New(reflect.TypeOf(v))
		if len(kv) > 0 {
			if err := json.Unmarshal(fields[name], p.Interface()); err != nil {
				return nil, err
			}
		}
		return p.Elem().Interface(), nil
	}
	return nil, fmt.Errorf("the JSON has %.60s, and that is not a %s", text, enum)
}
func Args() []string        { return os.Args[1:] }
func Env(n string) string   { return os.Getenv(n) }
func OSName() string        { return runtime.GOOS }
func Sleep[T Number](sec T) { time.Sleep(time.Duration(min(float64(sec)*1e9, math.MaxInt64/2))) }
func Random(n int) int {
	if n <= 0 {
		panic(Broke(fmt.Sprintf("random(%d): give a number above 0", n)))
	}
	return rand.IntN(n)
}

var start = time.Now()

// Now is the time in seconds. It never jumps while the program runs.
func Now() float64 { return float64(start.UnixNano())/1e9 + time.Since(start).Seconds() }

// ---------- errors ----------

func Fail(v any) error {
	if err, ok := v.(error); ok {
		return err
	}
	return errors.New(S(v))
}

// Last is the error of a call, whatever else the call gives.
func Last(vs ...any) error { err, _ := vs[len(vs)-1].(error); return err }

// Broke is a crash with a message for the user.
type Broke string

const NoVariant = Broke("this enum was never given a value")

func Broken(kind, cond, fn string, kv ...any) {
	b := []byte(kind + " " + cond + " failed")
	if kind != "assert" {
		b = []byte(fn + " " + kind + " { " + cond + " }")
	}
	for i := 0; i < len(kv); i += 2 {
		sep := ", "
		if i == 0 {
			sep = ", but "
			if kind == "assert" {
				sep = ": "
			}
		}
		b = add(append(b, sep+kv[i].(string)+" = "...), kv[i+1], true, nil)
	}
	panic(Broke(b))
}

// Old keeps a value as it is now, for old(x) in ensures. Lists and maps are copied, what is behind a & is not.
func Old[T any](v T) T {
	c, _ := deep(reflect.ValueOf(&v).Elem()).Interface().(T)
	return c
}

// Before calculates an old(x). When that crashes, as xs[0] does in an empty list, it only matters if the condition needs it: see Was.
func Before(f func()) (bad *crashed) {
	defer func() {
		if r := recover(); r != nil {
			c := trace(r)
			bad = &c
		}
	}()
	f()
	return
}

func Was[T any](v T, bad *crashed) T {
	if bad != nil {
		panic(*bad)
	}
	return v
}

func deep(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Interface:
		if !v.IsNil() {
			c := reflect.New(v.Type()).Elem()
			c.Set(deep(v.Elem()))
			return c
		}
	case reflect.Slice:
		c := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		if k := v.Type().Elem().Kind(); k <= reflect.Complex128 || k == reflect.String || k == reflect.Pointer { // the same, and fast
			reflect.Copy(c, v)
			return c
		}
		for i := range v.Len() {
			c.Index(i).Set(deep(v.Index(i)))
		}
		return c
	case reflect.Map:
		c := reflect.MakeMapWithSize(v.Type(), v.Len())
		for i := v.MapRange(); i.Next(); {
			c.SetMapIndex(i.Key(), deep(i.Value()))
		}
		return c
	case reflect.Struct:
		c := reflect.New(v.Type()).Elem()
		c.Set(v)
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				c.Field(i).Set(deep(v.Field(i)))
			}
		}
		return c
	}
	return v
}

type crashed struct{ msg, where string }

// AtExit runs before the program ends, however it ends. Outside: something happened that a leak check must not repeat. Testing: this is ratel test.
var (
	AtExit  = func() {}
	Outside atomic.Bool
	Testing bool
)

func Exit(code int) {
	if Testing {
		panic(Broke(fmt.Sprintf("exit(%d) would end the whole program here", code)))
	}
	AtExit()
	os.Exit(code)
}

// A function that calls itself for ever stops at 256 MB instead of at Go's 1 GB.
func init() { debug.SetMaxStack(256 << 20) }

func (c crashed) String() string { return strings.TrimSpace(c.msg + "\n" + c.where) }

func die(c crashed) {
	fmt.Fprintf(os.Stderr, "crash: %s\n%s", c.msg, c.where)
	Exit(2)
}

// Guard stands around functions that Go calls, perhaps in the background, where no Crash is.
func Guard() {
	if r := recover(); r != nil {
		c := trace(r)
		if Testing || inTask() {
			panic(c)
		}
		die(c)
	}
}

// inTask: the addon task started this, and shows the crash itself without ending the program.
func inTask() bool {
	pcs := make([]uintptr, 200)
	n := runtime.Callers(3, pcs)
	for n == len(pcs) { // deeper than that: the addon can be all the way down
		pcs = make([]uintptr, 4*n)
		n = runtime.Callers(3, pcs)
	}
	fs := runtime.CallersFrames(pcs[:n])
	for {
		f, more := fs.Next()
		if strings.HasPrefix(f.Function, "ratel.app/addon/task.") {
			return true
		}
		if !more {
			return false
		}
	}
}

// Request is Guard for a function that answers requests of the web: one that crashes must not stop the server. Go knows what abort means.
func Request(abort error) {
	if r := recover(); r != nil {
		c := trace(r)
		if Testing {
			panic(c)
		}
		fmt.Fprintf(os.Stderr, "crash in one request, the server goes on: %s\n%s", c.msg, c.where)
		panic(abort)
	}
}

// Crash stands around main: a crash becomes a short message with the lines of the Ratel source.
func Crash() {
	if r := recover(); r != nil {
		c := trace(r)
		die(c)
	}
	AtExit()
}

func Done(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		Exit(1)
	}
}

func trace(r any) crashed {
	if c, ok := r.(crashed); ok {
		return c
	}
	msg := strings.TrimPrefix(S(r), "runtime error: ")
	if msg == "assignment to entry in nil map" {
		msg = "there is no map here yet. First make one, as in m[key] = {}"
	}
	pcs := make([]uintptr, 64)
	fs, b := runtime.CallersFrames(pcs[:runtime.Callers(3, pcs)]), strings.Builder{}
	for n, last := 0, ""; n < 8; {
		f, more := fs.Next()
		if line := place(f); line != "" && line != last {
			b.WriteString("  " + line + "\n")
			last = line
			n++
		}
		if !more {
			break
		}
	}
	return crashed{msg, b.String()}
}

// place gives "file.ratel:12 in work" for a line of Ratel, else "".
func place(f runtime.Frame) string {
	at := strings.LastIndex(f.File, "ratel.src/")
	if at < 0 {
		return ""
	}
	line := fmt.Sprintf("%s:%d", strings.ReplaceAll(f.File[at+len("ratel.src/"):], "up__/", "../"), f.Line)
	fn := strings.NewReplacer("(*", "", ")", "").Replace(strings.TrimPrefix(f.Function, "main."))
	for _, end := range []string{".func", "ǃ", "["} { // a lambda, a name that Ratel made, <T>
		fn, _, _ = strings.Cut(fn, end)
	}
	if fn == "init" {
		return line
	}
	if strings.HasPrefix(fn, "rt_test") {
		fn = "the test"
	}
	if a, b, ok := strings.Cut(fn, "."); ok { // a function of a struct
		fn = a + "." + strings.ToLower(b[:1]) + b[1:]
	}
	return line + " in " + fn
}

// Line is the first line of Ratel in a stack.
func Line(pcs []uintptr) string {
	if len(pcs) == 0 {
		return ""
	}
	for fs := runtime.CallersFrames(pcs); ; {
		f, more := fs.Next()
		if s := place(f); s != "" || !more {
			return s
		}
	}
}

// Parallel does the loop on all processors at once and waits until every turn is done.
func Parallel(from, to int, f func(int)) {
	var next atomic.Int64
	var stop atomic.Pointer[crashed]
	next.Store(int64(from))
	step := int64(max(1, (to-from)/(runtime.NumCPU()*16)))
	var wg sync.WaitGroup
	for range min(runtime.NumCPU(), max(0, to-from)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					c := trace(r)
					stop.CompareAndSwap(nil, &c)
				}
			}()
			for stop.Load() == nil {
				a := next.Add(step) - step
				if a >= int64(to) {
					return
				}
				for i := a; i < min(a+step, int64(to)); i++ {
					f(int(i))
				}
			}
		}()
	}
	wg.Wait()
	if c := stop.Load(); c != nil {
		panic(*c)
	}
}

type Test struct {
	Name    string
	F       func() error
	Outside bool // it uses the network or other things outside the program
}

// Try runs a test and gives what went wrong, or "".
func Try(f func() error) (msg string) {
	defer func() {
		if r := recover(); r != nil {
			c := trace(r)
			msg = strings.TrimSuffix(c.msg+"\n"+c.where, "\n")
		}
	}()
	if err := f(); err != nil {
		return err.Error()
	}
	return ""
}
