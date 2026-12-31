package input

import (
	"encoding/binary"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var lock sync.Mutex
var mouse, board *os.File

const setKind, setKey, setRel, setAbs, setup, absSetup, create = 0x40045564, 0x40045565, 0x40045566, 0x40045567, 0x405c5503, 0x401c5504, 0x5501

func control(f *os.File, what uintptr, x uintptr) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), what, x); e != 0 {
		return e
	}
	return nil
}

func device(name string, pointer bool) (*os.File, error) {
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY, 0)
	if err != nil {
		return nil, fmt.Errorf("input: no right to use /dev/uinput: %w", err)
	}
	var all []error
	do := func(what, x uintptr) { all = append(all, control(f, what, x)) }
	do(setKind, 0)
	do(setKind, 1)
	if pointer {
		for _, x := range [][2]uintptr{{setKind, 2}, {setKind, 3}, {setKey, 0x110}, {setKey, 0x111}, {setRel, 8}, {setRel, 6}, {setAbs, 0}, {setAbs, 1}} {
			do(x[0], x[1])
		}
		for axis := range uint16(2) {
			a := make([]byte, 28) // code 0, value 4, least 8, most 12
			binary.LittleEndian.PutUint16(a, axis)
			binary.LittleEndian.PutUint32(a[12:], wide)
			do(absSetup, uintptr(unsafe.Pointer(&a[0])))
		}
	} else {
		for _, c := range keys {
			do(setKey, uintptr(c))
		}
	}
	s := make([]byte, 92) // bus 0, maker 2, product 4, version 6, name 8
	binary.LittleEndian.PutUint16(s, 6)
	binary.LittleEndian.PutUint16(s[2:], 0x5261)
	copy(s[8:80], name)
	do(setup, uintptr(unsafe.Pointer(&s[0])))
	do(create, 0)
	for _, err := range all {
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("input: %w", err)
		}
	}
	time.Sleep(700 * time.Millisecond) // the desktop needs a moment to see it
	return f, nil
}

// Ready makes the mouse and the keyboard. The other functions do that too, but the first time takes a moment.
func Ready() error {
	lock.Lock()
	defer lock.Unlock()
	return ready()
}
func ready() (err error) {
	if mouse == nil {
		if mouse, err = device("Ratel mouse", true); err != nil {
			mouse = nil
			return err
		}
	}
	if board == nil {
		if board, err = device("Ratel keyboard", false); err != nil {
			board = nil
		}
	}
	return err
}

func send(pointer bool, evs []event) error {
	lock.Lock()
	defer lock.Unlock()
	if err := ready(); err != nil {
		return err
	}
	f := board
	if pointer {
		f = mouse
	}
	for _, e := range evs {
		b := make([]byte, 24) // time 0, kind 16, code 18, value 20
		binary.LittleEndian.PutUint16(b[16:], e.kind)
		binary.LittleEndian.PutUint16(b[18:], e.code)
		binary.LittleEndian.PutUint32(b[20:], uint32(e.value))
		if _, err := f.Write(b); err != nil {
			return err
		}
		if e.kind == 0 {
			time.Sleep(4 * time.Millisecond)
		}
	}
	return nil
}
