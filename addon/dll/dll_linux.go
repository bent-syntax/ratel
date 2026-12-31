package dll

import (
	"errors"
	"sync/atomic"
)

var hold atomic.Pointer[byte]

// Dll does not exist on Linux. A program that asks os_name() first can still be built for it.
type Dll struct{}

const only = "the addon dll only works on Windows; ask os_name() first"

func Open(name string) (*Dll, error)                   { return nil, errors.New(only) }
func Of(name string) *Dll                              { return &Dll{} }
func (d *Dll) Has(name string) bool                    { return false }
func (d *Dll) Call(name string, args ...any) int       { panic(only) }
func (d *Dll) Ask(name string, args ...any) (int, int) { panic(only) }
func (d *Dll) Try(name string, args ...any) (int, error) {
	return 0, errors.New(only)
}
func Method(object, n int, args ...any) int { panic(only) }
func Release(object int)                    {}
func At(address int, args ...any) int       { panic(only) }
func Callback(n int, f func([]int) int) int { panic(only) }
