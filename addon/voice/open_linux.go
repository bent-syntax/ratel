package voice

import (
	"fmt"

	"ratel.app/addon/purego"
)

const library = "libespeak-ng.so.1.1.51" // of Debian: espeak-ng itself gives no library for Linux

func open(at string) (func(name string) (uintptr, error), error) {
	h, err := purego.Dlopen(at, purego.RTLD_NOW)
	if err != nil {
		err = fmt.Errorf("%w. It needs the packages libpcaudio0 and libsonic0 of Debian or Ubuntu", err)
	}
	return func(name string) (uintptr, error) { return purego.Dlsym(h, name) }, err
}
