package dll

import (
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
)

var hold atomic.Pointer[byte]

// Dll is an open library.
type Dll struct {
	d     *syscall.DLL
	lock  sync.Mutex
	procs map[string]*syscall.Proc
}

// Open opens a library of Windows by its name ("user32.dll"), or any other one by its whole path.
// A bare name is only looked for in the folder of Windows, so that nobody can put another one beside the program.
func Open(name string) (*Dll, error) {
	at := name
	if filepath.Base(name) == name {
		b := make([]byte, 1024)
		p, _ := words([]any{b, 512})
		syscall.SyscallN(system.Addr(), p...)
		at = filepath.Join(Text(b), name)
	}
	d, err := syscall.LoadDLL(at)
	if err != nil {
		return nil, fmt.Errorf("the library %s does not open: %w", name, err)
	}
	return &Dll{d: d, procs: map[string]*syscall.Proc{}}, nil
}

var system = syscall.NewLazyDLL("kernel32.dll").NewProc("GetSystemDirectoryW")

var opened sync.Map

// Of opens a library that every Windows has. When it does not open the program stops.
func Of(name string) *Dll {
	if d, ok := opened.Load(name); ok {
		return d.(*Dll)
	}
	d, err := Open(name)
	if err != nil {
		panic(err.Error())
	}
	first, _ := opened.LoadOrStore(name, d)
	return first.(*Dll)
}

func (d *Dll) proc(name string) *syscall.Proc {
	d.lock.Lock()
	defer d.lock.Unlock()
	p := d.procs[name]
	if p == nil {
		var err error
		if p, err = d.d.FindProc(name); err != nil {
			panic(fmt.Sprintf("%s has no function %s", d.d.Name, name))
		}
		d.procs[name] = p
	}
	return p
}

// Has says if the library has this function.
func (d *Dll) Has(name string) bool { _, err := d.d.FindProc(name); return err == nil }

// Call calls a function and gives its answer. For a negative number or HRESULT: dll.i32(answer).
func (d *Dll) Call(name string, args ...any) int {
	r, _ := d.Ask(name, args...)
	return r
}

// Ask is Call that also gives the error number of Windows (GetLastError), which only means something when the answer says that it went wrong.
func (d *Dll) Ask(name string, args ...any) (int, int) {
	p := d.proc(name)
	w, h := words(args)
	r, _, e := syscall.SyscallN(p.Addr(), w...)
	runtime.KeepAlive(h)
	return int(r), int(e)
}

// Try is Call for functions that give 0 when it went wrong: then it is an error with the words of Windows.
func (d *Dll) Try(name string, args ...any) (int, error) {
	r, e := d.Ask(name, args...)
	if r == 0 {
		return 0, fmt.Errorf("%s: %w", name, syscall.Errno(e))
	}
	return r, nil
}

// Method calls method number n of a COM object (0 is QueryInterface, 1 AddRef, 2 Release) and gives the HRESULT: 0 or more is good.
func Method(object, n int, args ...any) int {
	if object == 0 {
		panic("this COM object is nothing (0)")
	}
	table := *(*uintptr)(pointer(object))
	at := *(*uintptr)(pointer(int(table) + 8*n))
	w, h := words(args)
	r, _, _ := syscall.SyscallN(at, append([]uintptr{uintptr(object)}, w...)...)
	runtime.KeepAlive(h)
	return I32(int(r))
}

// Release lets go of a COM object. 0 is fine.
func Release(object int) {
	if object != 0 {
		Method(object, 2)
	}
}

// At calls the function at an address.
func At(address int, args ...any) int {
	w, h := words(args)
	r, _, _ := syscall.SyscallN(uintptr(address), w...)
	runtime.KeepAlive(h)
	return int(r)
}

// Callback gives the address of f for a function of Windows that calls you back with n whole numbers (0 to 9). It stays for ever and there is room for about 2000, so make each one once.
func Callback(n int, f func([]int) int) int {
	g := func(p ...uintptr) uintptr {
		x := make([]int, len(p))
		for i := range p {
			x[i] = int(p[i])
		}
		return uintptr(f(x))
	}
	type u = uintptr
	var c any
	switch n {
	case 0:
		c = func() u { return g() }
	case 1:
		c = func(a u) u { return g(a) }
	case 2:
		c = func(a, b u) u { return g(a, b) }
	case 3:
		c = func(a, b, c u) u { return g(a, b, c) }
	case 4:
		c = func(a, b, c, d u) u { return g(a, b, c, d) }
	case 5:
		c = func(a, b, c, d, e u) u { return g(a, b, c, d, e) }
	case 6:
		c = func(a, b, c, d, e, f u) u { return g(a, b, c, d, e, f) }
	case 7:
		c = func(a, b, c, d, e, f, h u) u { return g(a, b, c, d, e, f, h) }
	case 8:
		c = func(a, b, c, d, e, f, h, i u) u { return g(a, b, c, d, e, f, h, i) }
	case 9:
		c = func(a, b, c, d, e, f, h, i, j u) u { return g(a, b, c, d, e, f, h, i, j) }
	default:
		panic("a callback has 0 to 9 numbers")
	}
	return int(syscall.NewCallback(c))
}
