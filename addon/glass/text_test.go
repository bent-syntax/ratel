package glass

import (
	"testing"
	"unsafe"
)

// What C wrote is read from its own place, also when several numbers of one kind are read on one line.
func TestAt(t *testing.T) {
	b := make([]byte, 64)
	for i := range b {
		b[i] = byte(i)
	}
	p := uintptr(unsafe.Pointer(&b[0]))
	rows, wide, pitch := int(at[uint32](p, 0)), int(at[uint32](p, 4)), int(at[int32](p, 8))
	x, y := int(at[int32](p, 12)), int(at[int32](p, 16))
	if rows != 0x03020100 || wide != 0x07060504 || pitch != 0x0b0a0908 || x != 0x0f0e0d0c || y != 0x13121110 {
		t.Errorf("%x %x %x %x %x", rows, wide, pitch, x, y)
	}
}
