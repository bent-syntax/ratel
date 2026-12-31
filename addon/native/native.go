// Package native finds and opens what the addons need: models and one library with C functions, the same on Windows and Linux.
// "ratel get" puts them in a folder of the user; a folder ratel-addons next to the program goes first, for a computer without Ratel.
package native

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"ratel.app/addon/purego"
)

// Folder is where "ratel get" puts the addons.
func Folder() (string, error) {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "ratel-addons"), nil
		}
	} else if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "ratel-addons"), nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "ratel-addons"), err
}

// Path gives the whole name of a file of an addon.
func Path(addon, file string) (string, error) {
	var places []string
	if exe, err := os.Executable(); err == nil {
		places = append(places, filepath.Join(filepath.Dir(exe), "ratel-addons"))
	}
	if d, err := Folder(); err == nil {
		places = append(places, d)
	}
	for _, d := range places {
		at := filepath.Join(d, addon, file)
		if _, err := os.Stat(at); err == nil {
			return at, nil
		}
	}
	return "", fmt.Errorf("the addon %s is not on this computer yet. Get it once with: ratel get %s", addon, addon)
}

// Library is an open library.
type Library struct{ handle uintptr }

// Func puts the C function in the variable to which f points.
func (l *Library) Func(f any, name string) {
	at, err := symbol(l.handle, name)
	if err != nil {
		panic(fmt.Sprintf("%s is not in the library: %v", name, err)) // cannot happen: ratel get checks that it is the right version
	}
	purego.RegisterFunc(f, at)
}

// System opens a library that belongs to the computer itself.
func System(name string) (*Library, error) {
	h, err := open(name)
	if err != nil {
		return nil, err
	}
	return &Library{h}, nil
}

var once sync.Once
var runs, sherpa Library
var failed error

// Engine gives the two libraries: ONNX Runtime, which runs models, and sherpa-onnx for sound. addon is what the user has to get when they are not there.
func Engine(addon string) (onnx, sound *Library, err error) {
	once.Do(func() {
		names := []string{"libonnxruntime.so", "libsherpa-onnx-c-api.so"}
		if runtime.GOOS == "windows" {
			names = []string{"onnxruntime.dll", "sherpa-onnx-c-api.dll"}
		}
		for i, l := range []*Library{&runs, &sherpa} { // in this order: the second one uses the first one. Windows has an old onnxruntime.dll of its own, so always by the whole name
			at, err := Path("engine-"+runtime.GOOS, names[i])
			if err == nil {
				l.handle, err = open(at)
			}
			if err != nil {
				failed = err
				return
			}
		}
	})
	if failed != nil {
		if _, err := Path("engine-"+runtime.GOOS, ""); err != nil {
			return nil, nil, fmt.Errorf("the addon %s is not on this computer yet. Get it once with: ratel get %s", addon, addon)
		}
	}
	return &runs, &sherpa, failed
}
