package voice

import "syscall"

const library = "libespeak-ng.dll"

func open(at string) (func(name string) (uintptr, error), error) {
	h, err := syscall.LoadLibrary(at)
	return func(name string) (uintptr, error) { return syscall.GetProcAddress(h, name) }, err
}
