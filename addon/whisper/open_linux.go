package whisper

import (
	"path/filepath"

	"ratel.app/addon/purego"
)

const library = "libwhisper.so.1.9.6"

func load(dir string) error {
	var open [3]uintptr
	for i, f := range []string{"libggml-base.so.1.0.0", "libggml.so.1.0.0", library} {
		var err error
		if open[i], err = purego.Dlopen(filepath.Join(dir, f), purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			return err
		}
	}
	return functions(func(ggml bool, name string) (uintptr, error) {
		if ggml {
			return purego.Dlsym(open[1], name)
		}
		return purego.Dlsym(open[2], name)
	})
}

// ponytail: here the window stays 30 s, which is slower but says the same. whisper_full takes its 304 bytes of settings on the stack here, more than purego passes.
func (m *Model) half() error { return nil }
