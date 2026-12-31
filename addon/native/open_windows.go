package native

import "syscall"

func open(at string) (uintptr, error) {
	h, err := syscall.LoadLibrary(at)
	return uintptr(h), err
}

func symbol(lib uintptr, name string) (uintptr, error) {
	return syscall.GetProcAddress(syscall.Handle(lib), name)
}
