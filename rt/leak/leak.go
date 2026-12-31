// Package leak looks for memory that is kept and never used again. Only programs built by "ratel test" and "ratel run --leaks" have it.
//
// The garbage collector frees what nobody can reach. What is left to go wrong: something reachable that grows for ever, such as a list
// outside every function, and work in the background that never ends. Go's memory profile tells which line made the memory that is still in use.
package leak

import (
	"cmp"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/signal"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"ratel.app/rt"
)

// The profile has to be on before the first list is made. Tests turns it off again until it is needed.
func init() { runtime.MemProfileRate = 512 }

// ours gives the line of Ratel that a stack belongs to. Go keeps small pools for work at the same time and for defer: they stop growing on their own.
func ours(pcs []uintptr) string {
	if len(pcs) > 0 {
		for fs := runtime.CallersFrames(pcs); ; {
			f, more := fs.Next()
			switch f.Function {
			case "runtime.acquireSudog", "runtime.newdefer", "runtime.malg", "runtime.allocm", "runtime.(*timers).addHeap":
				return ""
			}
			if !more {
				break
			}
		}
	}
	return rt.Line(pcs)
}

// inUse gives the bytes that are still reachable, by the Ratel line that made them, and how many there are in all.
func inUse() (map[string]float64, float64) {
	for range 3 { // the profile runs behind on the collector
		runtime.GC()
	}
	var all runtime.MemStats
	runtime.ReadMemStats(&all)
	var rs []runtime.MemProfileRecord
	for n := 0; ; {
		var ok bool
		if n, ok = runtime.MemProfile(rs, false); ok {
			rs = rs[:n]
			break
		}
		rs = make([]runtime.MemProfileRecord, n+50)
	}
	out := map[string]float64{}
	for _, r := range rs {
		if line := ours(r.Stack()); line != "" && r.InUseObjects() > 0 {
			size, rate := float64(r.InUseBytes()), float64(runtime.MemProfileRate)
			if rate > 1 { // only a part of the small ones is in the profile
				size /= 1 - math.Exp(-size/float64(r.InUseObjects())/rate)
			}
			out[line] += size
		}
	}
	return out, float64(all.HeapAlloc)
}

// working gives how much work there is in the background, by the Ratel line that started it or that it is at.
func working() map[string]int {
	rs := make([]runtime.StackRecord, runtime.NumGoroutine()+50)
	n, ok := runtime.GoroutineProfile(rs)
	out := map[string]int{}
	if ok {
	next:
		for _, r := range rs[:n] {
			if len(r.Stack()) == 0 {
				continue
			}
			for fs := runtime.CallersFrames(r.Stack()); ; {
				f, more := fs.Next()
				if strings.HasPrefix(f.Function, "ratel.app/rt.Parallel") || f.Function == "main.main" {
					continue next // a parallel for ends on its own
				}
				if !more {
					break
				}
			}
			if line := rt.Line(r.Stack()); line != "" {
				out[line]++
			} else {
				out["a Go package"]++
			}
		}
	}
	return out
}

func size(b float64) string {
	switch {
	case b >= 1<<20:
		return fmt.Sprintf("%.1f MB", b/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KB", b/(1<<10))
	}
	return fmt.Sprintf("%.0f bytes", b)
}

// Global is a let outside every function that can hold more than a number or a text.
type Global struct {
	Name, Place string
	At          any // a pointer to it
}

var Globals []Global

type counter struct {
	calm bool // nothing works in the background, so nobody can be changing a map right now. Go ends the program when a map is read then
	seen map[[2]uintptr]bool
	n    int
}

// count adds how many items there are in the lists and maps in v, also in the lists inside lists. Everything counts once, and it stops at a million.
func (c *counter) count(v reflect.Value, deep int) {
	if deep > 1000 || c.n > 1e6 {
		return
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map:
		at := [2]uintptr{v.Pointer(), uintptr(v.Kind())}
		if v.IsNil() || c.seen[at] {
			return
		}
		c.seen[at] = true
	}
	holds := func(t reflect.Type) bool { return t.Kind() > reflect.Complex128 && t.Kind() != reflect.String }
	switch v.Kind() {
	case reflect.Pointer:
		c.n++
		c.count(v.Elem(), deep+1)
	case reflect.Interface:
		c.count(v.Elem(), deep+1)
	case reflect.Slice, reflect.Array:
		c.n += v.Len()
		for i := 0; i < v.Len() && holds(v.Type().Elem()) && c.n <= 1e6; i++ {
			c.count(v.Index(i), deep+1)
		}
	case reflect.Map:
		c.n += v.Len()
		if holds(v.Type().Elem()) && c.calm {
			for i := v.MapRange(); i.Next() && c.n <= 1e6; {
				c.count(i.Value(), deep+1)
			}
		}
	case reflect.Struct:
		for i := range v.NumField() {
			c.count(v.Field(i), deep+1)
		}
	}
}

// counts counts what every Global holds.
func counts() []int {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1)) // work in the background is not halfway a list when it is not its turn
	calm, out := len(working()) == 0, []int{}
	for _, g := range Globals {
		c := counter{calm: calm, seen: map[[2]uintptr]bool{}}
		c.count(reflect.ValueOf(g.At).Elem(), 0)
		out = append(out, c.n)
	}
	return out
}

type result struct {
	took    time.Duration
	outside bool
	bad     string
}

// once does a test one time.
func once(t rt.Test) (r result) {
	rt.Outside.Store(t.Outside)
	start := time.Now()
	r.bad = rt.Try(t.F)
	return result{time.Since(start), rt.Outside.Load(), r.bad}
}

// Tests runs the tests, each once. Then the ones that passed are done again many times: memory that grows with every turn is a leak.
func Tests(ts []rt.Test, force bool) {
	runtime.MemProfileRate = 0
	rt.Testing = true
	bad, leaks, checked, first := 0, 0, 0, []result{}
	for _, t := range ts {
		first = append(first, once(t))
	}
	for i, t := range ts {
		if first[i].bad != "" {
			bad++
			fmt.Printf("FAILED %s: %s\n", t.Name, first[i].bad)
			continue
		}
		found, why := check(t, first[i], force)
		switch {
		case why != "":
			fmt.Printf("ok     %s\n       no leak check: %s\n", t.Name, why)
			continue
		case len(found) == 0:
			fmt.Printf("ok     %s\n", t.Name)
		default:
			leaks++
			fmt.Printf("LEAK   %s\n", t.Name)
			for _, f := range found {
				fmt.Printf("  %s\n", f)
			}
		}
		checked++
	}
	fmt.Printf("%d of %d tests passed, ", len(ts)-bad, len(ts))
	switch {
	case checked == 0:
		fmt.Println("none checked for memory leaks")
	case leaks == 0:
		fmt.Printf("%d checked for memory leaks: none found\n", checked)
	default:
		fmt.Printf("%d checked for memory leaks: %d with a leak\n", checked, leaks)
	}
	if bad+leaks > 0 {
		os.Exit(1)
	}
}

const (
	outsideWhy = "it reaches outside this program, and that would happen many times. ratel test --leaks does it anyway"
	slowWhy    = "it takes too long to do many times. ratel test --leaks does it anyway"
	againWhy   = "this test does not pass a second time"
	slowest    = 20 * time.Second
)

// check does a test again in rounds, until it was done 10, 20 and 40 times as often as in the first round. What grows for ever grows in each of
// the last two rounds; a cache that fills up has stopped by then, and a buffer that is emptied now and then was smaller once. A list makes room
// for twice as many items when it is full, so each of these rounds has to double. What looks like a leak must also grow in one more round.
// The lists and maps outside every function are counted too: a very long one can take many more items before it needs more memory.
func check(t rt.Test, r result, force bool) (found []string, why string) {
	if r.outside && !force {
		return nil, outsideWhy
	}
	keepOut, keepErr, keepLog := os.Stdout, os.Stderr, log.Writer()
	if null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = null, null // what the test prints was shown once already
		if keepLog == io.Writer(keepErr) {
			log.SetOutput(null)
		}
		defer null.Close()
	}
	defer func() {
		os.Stdout, os.Stderr = keepOut, keepErr
		log.SetOutput(keepLog)
		runtime.MemProfileRate = 0
	}()
	// how long it takes: the first time can be slow because tables are made, and with the profile on everything is slower
	took := r.took
	for i := range 4 {
		if i == 2 {
			runtime.MemProfileRate = 1
		}
		again := once(t)
		switch {
		case again.bad != "":
			return nil, againWhy
		case again.outside && !force:
			return nil, outsideWhy
		case i == 3 && again.took > 100*took && again.took > time.Millisecond: // makes very many small things: look at a part of them
			runtime.MemProfileRate = 128
		}
		if took = min(took, again.took); i == 1 && took > 5*time.Millisecond && !force {
			return nil, slowWhy
		}
		if i >= 2 {
			took = again.took
		}
	}
	turns := int(min(50, 50*time.Millisecond/max(took, 1)))
	if turns < 5 {
		runtime.MemProfileRate = 128
		turns = 5
	}
	if force && r.took > 100*time.Millisecond {
		turns = 1
	}

	type moment struct {
		mem   map[string]float64
		all   float64 // also what the profile does not know, such as what was made before the check
		items []int   // in the Globals
		turns int
	}
	var ms []moment
	look := func(turns int) {
		mem, all := inUse()
		ms = append(ms, moment{mem, all, counts(), turns})
	}
	look(0)
	w0, total := working(), 0
	start := time.Now()
	round := func(n int, most time.Duration) string {
		rate := runtime.MemProfileRate
		for i := range n {
			if time.Since(start) > most && !force {
				if most > slowest { // the extra round: what was done is enough
					n = i
					break
				}
				return slowWhy
			}
			if i == n-1 { // all of it: a text that grows is one thing, made in the last turn. By chance it would be in the profile or not
				runtime.MemProfileRate = 1
			}
			again := once(t)
			if again.bad != "" {
				return againWhy
			}
			if again.outside && !force {
				return outsideWhy
			}
		}
		runtime.MemProfileRate = rate
		settle(w0, 300*time.Millisecond)
		total += n
		look(total)
		return ""
	}
	leaking := func() (lines []string) {
		first, last := ms[0], ms[len(ms)-1]
		for line, b := range last.mem {
			each, allEach := (b-first.mem[line])/float64(total), (last.all-first.all)/float64(total)
			leak := each >= .5 && allEach >= each/2
			for i := 1; i < len(ms) && leak; i++ {
				grew, turns := ms[i].mem[line]-ms[i-1].mem[line], float64(ms[i].turns-ms[i-1].turns)
				leak = grew >= -each*turns/2 && (i < 4 || grew >= each*turns/2 && ms[i].all-ms[i-1].all >= grew/2)
			}
			if leak {
				lines = append(lines, line)
			}
		}
		return
	}
	longer := func(k int) bool { // evenly: a table that is being filled by work in the background also gets longer
		each := float64(ms[len(ms)-1].items[k]-ms[0].items[k]) / float64(total)
		for i := 1; i < len(ms); i++ {
			grew := float64(ms[i].items[k]-ms[i-1].items[k]) / float64(ms[i].turns-ms[i-1].turns)
			if grew < 1 || grew < each/2 || grew > each*2 {
				return false
			}
		}
		return true
	}
	suspect := func() bool { return len(leaking())+len(more(w0, working(), total)) > 0 }
	for _, n := range []int{turns, 3 * turns, 6 * turns, 10 * turns, 20 * turns} {
		if why := round(n, slowest); why != "" {
			return nil, why
		}
	}
	long := false
	for k := range Globals {
		long = long || longer(k)
	}
	if long || suspect() {
		if why := round(20*turns, 2*slowest); why != "" {
			return nil, why
		}
	}
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end) && suspect(); { // perhaps it is just ending
		time.Sleep(100 * time.Millisecond)
		ms = ms[:len(ms)-1]
		look(total)
	}
	for i, g := range Globals {
		if longer(i) {
			found = append(found, fmt.Sprintf("%s: %s gets longer every time", g.Place, g.Name))
		}
	}
	lines := leaking()
	slices.Sort(lines)
	for _, line := range lines {
		found = append(found, fmt.Sprintf("%s keeps about %s more every time", line, size((ms[len(ms)-1].mem[line]-ms[0].mem[line])/float64(total))))
	}
	return append(more(w0, working(), total), found...), ""
}

// settle waits until the work in the background is back to what it was.
func settle(before map[string]int, most time.Duration) {
	for end := time.Now().Add(most); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		busy := false
		for line, n := range working() {
			busy = busy || n > before[line]
		}
		if !busy {
			return
		}
	}
}

func more(before, after map[string]int, turns int) (out []string) {
	for line, n := range after {
		if n-before[line] >= turns/2 && line != "a Go package" {
			out = append(out, fmt.Sprintf("%s: work in the background that had not ended after 2 seconds, %d times", line, n-before[line]))
		}
	}
	slices.Sort(out)
	return
}

type sample struct {
	at   time.Duration
	mem  map[string]float64
	work map[string]float64
}

// Watch follows a program while it runs, for "ratel run --leaks". The report comes at the end, also after Ctrl+C, exit and a crash.
func Watch() {
	var mu sync.Mutex
	var once sync.Once
	var samples []sample
	start := time.Now()
	take := func() {
		m, _ := inUse()
		w := map[string]float64{}
		for line, n := range working() {
			w[line] = float64(n)
		}
		mu.Lock()
		samples = append(samples, sample{time.Since(start), m, w})
		mu.Unlock()
	}
	rt.AtExit = func() {
		once.Do(func() {
			take()
			mu.Lock() // no more measuring
			report(samples)
		})
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	go func() { <-stop; rt.Exit(130) }()
	take()
	go func() {
		for pause, took := 10*time.Millisecond, time.Duration(0); ; {
			// about a tenth of the time goes to measuring; but one slow time on a busy PC must not leave a gap, so never longer than a twentieth of the run until now
			time.Sleep(max(pause, min(10*took, time.Since(start)/20)))
			t := time.Now()
			take()
			took = time.Since(t)
			mu.Lock()
			if len(samples) >= 64 { // keep every second one and go on half as often
				for i := range 32 {
					samples[i] = samples[2*i]
				}
				samples = samples[:32]
				pause *= 2
			}
			mu.Unlock()
		}
	}()
}

type growth struct {
	line     string
	from, to float64
}

// growing names the lines of which there was still more and more in the second half of the time: the lowest near the end is more than the highest
// in the middle, and it had not stopped before the end. known is false when the program was too short to say.
func growing(samples []sample, what func(sample) map[string]float64, least func(from float64) float64) (gs []growth, known bool) {
	among := func(from, to float64) (out []map[string]float64) {
		for _, s := range samples {
			// not the last moment itself: main has ended then, and what it held is free
			if part := float64(s.at) / float64(samples[len(samples)-1].at); part >= from && part <= to {
				out = append(out, what(s))
			}
		}
		return
	}
	middle, end := among(.25, .5), among(.7, .97)
	if len(middle) < 3 || len(end) < 3 {
		return nil, false
	}
	for line, last := range end[len(end)-1] {
		high, low := 0.0, last
		for _, m := range middle {
			high = max(high, m[line])
		}
		for _, m := range end {
			low = min(low, m[line])
		}
		if low-high > least(high) && last-end[0][line] > (low-high)/10 {
			gs = append(gs, growth{line, high, low})
		}
	}
	slices.SortFunc(gs, func(x, y growth) int {
		return cmp.Or(cmp.Compare(y.to-y.from, x.to-x.from), cmp.Compare(x.line, y.line))
	})
	return gs, true
}

func report(samples []sample) {
	last := samples[len(samples)-1]
	fmt.Fprintf(os.Stderr, "\nleak check, %.1f s: ", last.at.Seconds())
	total, limit := 0.0, 8.0*1024 // less can be chance: only a part of the small things is measured
	if len(samples) > 1 {
		for _, b := range samples[len(samples)-2].mem {
			total += b
			limit = max(limit, b*.002)
		}
	}
	mem, known := growing(samples, func(s sample) map[string]float64 { return s.mem }, func(from float64) float64 { return max(8<<10, from*.002) })
	busy, _ := growing(samples, func(s sample) map[string]float64 { return s.work }, func(float64) float64 { return 5 })
	switch {
	case !known:
		fmt.Fprintln(os.Stderr, "too few measurements to say. Let the program run longer, or use ratel test")
		return
	case len(mem)+len(busy) == 0:
		fmt.Fprintf(os.Stderr, "nothing keeps growing by more than %s (%s in use)\n", size(limit), size(total))
		return
	}
	fmt.Fprintln(os.Stderr, "this keeps growing")
	for _, g := range mem[:min(5, len(mem))] {
		fmt.Fprintf(os.Stderr, "  %s: %s more in the second half, %s now\n", g.line, size(g.to-g.from), size(g.to))
	}
	for _, g := range busy[:min(5, len(busy))] {
		fmt.Fprintf(os.Stderr, "  %s: work in the background that has not ended, from %.0f to %.0f times\n", g.line, g.from, g.to)
	}
	fmt.Fprint(os.Stderr, "If the program needs to keep all of that, it is fine. If not, that is the leak.\n")
}
