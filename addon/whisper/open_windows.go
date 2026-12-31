package whisper

import (
	"errors"
	"path/filepath"
	"syscall"
	"unsafe"
)

const library = "whisper.dll"

// load opens the libraries in dir, in the order in which they need each other. Without an NVIDIA card the ones for it stay closed, and whisper takes the processor.
func load(dir string) error {
	if _, err := syscall.LoadLibrary("nvcuda.dll"); err == nil {
		for _, f := range []string{"cudart64_12.dll", "cublasLt64_12.dll", "cublas64_12.dll"} {
			if _, err := syscall.LoadLibrary(filepath.Join(dir, f)); err != nil {
				return errors.New(f + ": " + err.Error())
			}
		}
	}
	var open [4]syscall.Handle
	for i, f := range []string{"ggml-base.dll", "ggml.dll", library} {
		var err error
		if open[i], err = syscall.LoadLibrary(filepath.Join(dir, f)); err != nil {
			return errors.New(f + ": " + err.Error())
		}
	}
	return functions(func(ggml bool, name string) (uintptr, error) {
		if ggml {
			return syscall.GetProcAddress(open[1], name)
		}
		return syscall.GetProcAddress(open[2], name)
	})
}

// half makes the window of the model 15 s. Only whisper_full can set that, and it stays set; with a sound of 0.1 s it does nothing else.
// The settings go by value, and Windows passes a struct of that size as a pointer.
func (m *Model) half() error {
	none := make([]float32, 10*c.mels(m.ctx))
	c.setMel(m.ctx, &none[0], 10, c.mels(m.ctx))
	p := c.params(0)
	defer c.freeParams(p)
	*(*int32)(unsafe.Add(p, 56)) = window / 320 // audio_ctx in struct whisper_full_params of version 1.9.6
	if c.full(m.ctx, p, 0, 0) != 0 {
		return errors.New("whisper does not take a window of 15 seconds")
	}
	return nil
}
