// Package dll calls functions of Windows itself (and of any other library) from Ratel, and methods of COM objects.
//
// What you give to a function: a whole number, a bool, nil (0), a str (as UTF-16 text), a [byte] (its place in memory, which the function may fill), or a float (64 bits; F32 for 32 bits).
// Nothing checks if that is what the function wants: a wrong number of values or a [byte] that is too small can crash the program.
package dll

import (
	"encoding/binary"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf16"
	"unsafe"
)

// Small is a float of 32 bits for a function.
type Small float32

// F32 makes a float of 32 bits for a function that wants a FLOAT.
func F32(x float64) Small { return Small(x) }

func words(args []any) (out []uintptr, hold []any) {
	for i, a := range args {
		switch a := a.(type) {
		case nil:
			out = append(out, 0)
		case bool:
			if a {
				out = append(out, 1)
			} else {
				out = append(out, 0)
			}
		case int:
			out = append(out, uintptr(a))
		case int32:
			out = append(out, uintptr(a))
		case uint32:
			out = append(out, uintptr(a))
		case uint8:
			out = append(out, uintptr(a))
		case uint16:
			out = append(out, uintptr(a))
		case uint64:
			out = append(out, uintptr(a))
		case int64:
			out = append(out, uintptr(a))
		case uintptr:
			out = append(out, a)
		case float64:
			out = append(out, uintptr(math.Float64bits(a)))
		case Small:
			out = append(out, uintptr(math.Float32bits(float32(a))))
		case string:
			b := Wide(a)
			hold = append(hold, b)
			out = append(out, uintptr(unsafe.Pointer(&b[0])))
		case []byte:
			if len(a) == 0 {
				out = append(out, 0)
				continue
			}
			hold = append(hold, a)
			out = append(out, uintptr(unsafe.Pointer(&a[0])))
		default:
			panic(fmt.Sprintf("value %d is a %T; a function of a library takes whole numbers, bools, texts, [byte], float and nil", i+1, a))
		}
	}
	return
}

// Address is the place of b in memory, to put in another [byte]. b must stay in use (Keep) as long as the function needs it.
func Address(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	hold.Store(&b[0]) // so that it is on the heap, where it never moves
	hold.Store((*byte)(nil))
	return int(uintptr(unsafe.Pointer(&b[0])))
}

// Keep does nothing. Behind a call it says: until here these are in use.
func Keep(bs ...[]byte) { runtime.KeepAlive(bs) }

// Bytes makes room for n bytes, all 0.
func Bytes(n int) []byte { return make([]byte, n) }

// Peek copies n bytes of memory at an address that a function gave.
func Peek(at, n int) []byte {
	if at == 0 || n <= 0 {
		return []byte{}
	}
	return append([]byte(nil), unsafe.Slice((*byte)(pointer(at)), n)...)
}

// Poke writes to memory that belongs to something else, such as a bitmap.
func Poke(at int, b []byte) {
	if at != 0 && len(b) > 0 {
		copy(unsafe.Slice((*byte)(pointer(at)), len(b)), b)
	}
}

func pointer(at int) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&at)) }

// Wide makes the bytes of a text in UTF-16 with a 0 behind it, as Windows wants it.
func Wide(text string) []byte {
	b := []byte{}
	for _, c := range append(utf16.Encode([]rune(text)), 0) {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return b
}

// Text reads UTF-16 up to the first 0.
func Text(b []byte) string {
	var u []uint16
	for i := 0; i+1 < len(b); i += 2 {
		c := binary.LittleEndian.Uint16(b[i:])
		if c == 0 {
			break
		}
		u = append(u, c)
	}
	return string(utf16.Decode(u))
}

// TextAt reads the UTF-16 text at an address.
func TextAt(at int) string {
	var u []uint16
	for at != 0 {
		c := *(*uint16)(pointer(at))
		if c == 0 {
			break
		}
		u = append(u, c)
		at += 2
	}
	return string(utf16.Decode(u))
}

// Get16, Get32 and Get64 read a number at a place in b; Get16 and Get32 also negative ones. Put16, Put32 and Put64 write one.
func Get16(b []byte, at int) int { return int(int16(binary.LittleEndian.Uint16(b[at:]))) }
func Get32(b []byte, at int) int { return int(int32(binary.LittleEndian.Uint32(b[at:]))) }
func Get64(b []byte, at int) int { return int(binary.LittleEndian.Uint64(b[at:])) }
func Put16(b []byte, at, x int)  { binary.LittleEndian.PutUint16(b[at:], uint16(x)) }
func Put32(b []byte, at, x int)  { binary.LittleEndian.PutUint32(b[at:], uint32(x)) }
func Put64(b []byte, at, x int)  { binary.LittleEndian.PutUint64(b[at:], uint64(x)) }
func GetF32(b []byte, at int) float64 {
	return float64(math.Float32frombits(binary.LittleEndian.Uint32(b[at:])))
}
func PutF32(b []byte, at int, x float64) {
	binary.LittleEndian.PutUint32(b[at:], math.Float32bits(float32(x)))
}
func GetF64(b []byte, at int) float64 {
	return math.Float64frombits(binary.LittleEndian.Uint64(b[at:]))
}
func PutF64(b []byte, at int, x float64) {
	binary.LittleEndian.PutUint64(b[at:], math.Float64bits(x))
}

// I32 reads the answer of a function that gives a negative number or an HRESULT; U32 one without a sign.
func I32(x int) int { return int(int32(x)) }
func U32(x int) int { return int(uint32(x)) }

// Guid makes the 16 bytes of an id such as {4590F811-1D3A-11D0-891F-00AA004B2E24}.
func Guid(text string) []byte {
	h := strings.NewReplacer("{", "", "}", "", "-", "").Replace(text)
	b := make([]byte, 16)
	for i := range b {
		if len(h) != 32 {
			panic("this is not a GUID: " + text)
		}
		n, err := strconv.ParseUint(h[2*i:2*i+2], 16, 8)
		if err != nil {
			panic("this is not a GUID: " + text)
		}
		b[i] = byte(n)
	}
	b[0], b[1], b[2], b[3], b[4], b[5], b[6], b[7] = b[3], b[2], b[1], b[0], b[5], b[4], b[7], b[6]
	return b
}
