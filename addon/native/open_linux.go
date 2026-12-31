package native

import "ratel.app/addon/purego"

func open(at string) (uintptr, error) { return purego.Dlopen(at, purego.RTLD_NOW|purego.RTLD_GLOBAL) }

func symbol(lib uintptr, name string) (uintptr, error) { return purego.Dlsym(lib, name) }
