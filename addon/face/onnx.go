package face

import (
	"errors"
	"os"
	"runtime"
	"slices"
	"sync"
	"unsafe"

	"ratel.app/addon/native"
	"ratel.app/addon/purego"
)

// This file runs a model with ONNX Runtime. Nothing in it is about faces.

// The functions of ONNX Runtime that a model needs. A number is the place in struct OrtApi of onnxruntime_c_api.h, version 28.
// Everything that ONNX Runtime makes is a uintptr here, and so is the answer of a function: 0, or a status with a message.
var ort struct {
	message        func(status uintptr) string
	newEnv         func(level int32, name string, env *uintptr) uintptr
	newSession     func(env uintptr, model *byte, size, options uintptr, session *uintptr) uintptr
	run            func(session, options uintptr, inNames **byte, in *uintptr, ins uintptr, outNames **byte, outs uintptr, out *uintptr) uintptr
	newOptions     func(options *uintptr) uintptr
	tell           func(options uintptr, level int32) uintptr
	threads        func(options uintptr, n int32) uintptr
	newTensor      func(memory uintptr, data *float32, size uintptr, shape *int64, dims uintptr, kind int32, value *uintptr) uintptr
	data           func(value uintptr, at **float32) uintptr
	newMemory      func(allocator, kind int32, memory *uintptr) uintptr
	releaseStatus  func(status uintptr)
	releaseValue   func(value uintptr)
	releaseOptions func(options uintptr)
	size           func(value uintptr, size *uintptr) uintptr
	env, memory    uintptr
}

var start = sync.OnceValue(func() error {
	onnx, _, err := native.Engine("face")
	if err != nil {
		return err
	}
	var base func() *[2]uintptr
	onnx.Func(&base, "OrtGetApiBase")
	var api func(version uint32) *[319]uintptr
	purego.RegisterFunc(&api, base()[0])
	at := api(28)
	if at == nil {
		return errors.New("the library of the addon face is too old. Get it again with: ratel get face")
	}
	for i, f := range map[int]any{
		2: &ort.message, 3: &ort.newEnv, 8: &ort.newSession, 9: &ort.run, 10: &ort.newOptions, 22: &ort.tell, 24: &ort.threads, 49: &ort.newTensor, 51: &ort.data,
		69: &ort.newMemory, 93: &ort.releaseStatus, 96: &ort.releaseValue, 100: &ort.releaseOptions, 318: &ort.size,
	} {
		purego.RegisterFunc(f, at[i])
	}
	if err := failed(ort.newEnv(3, "ratel", &ort.env)); err != nil { // 3: tell only errors
		return err
	}
	return failed(ort.newMemory(0, 0, &ort.memory)) // normal memory of the computer
})

func failed(status uintptr) error {
	if status == 0 {
		return nil
	}
	defer ort.releaseStatus(status)
	return errors.New(ort.message(status))
}

// model is a model that is ready. It stays until the program ends. More goroutines can run it at once.
type model struct {
	session uintptr
	in      *byte
	out     []*byte
}

// read gives the bytes of a file of this addon.
func read(file string) ([]byte, error) {
	at, err := native.Path("face", file)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(at)
}

// load makes a model ready. in and out are the names that the model has for its lists of numbers.
func load(data []byte, in string, out ...string) (*model, error) {
	if err := start(); err != nil {
		return nil, err
	}
	m := &model{in: cstring(in)}
	for _, n := range out {
		m.out = append(m.out, cstring(n))
	}
	var options uintptr
	if err := failed(ort.newOptions(&options)); err != nil {
		return nil, err
	}
	defer ort.releaseOptions(options)
	// 3: no warnings, also when another addon opened ONNX Runtime first. 1: more threads are a bit faster, but cost two times as much of the processor.
	if err := errors.Join(failed(ort.tell(options, 3)), failed(ort.threads(options, 1))); err != nil {
		return nil, err
	}
	return m, failed(ort.newSession(ort.env, &data[0], uintptr(len(data)), options, &m.session))
}

func cstring(s string) *byte { return &append([]byte(s), 0)[0] }

// run gives x to the model and returns a list for each name in out.
func (m *model) run(x []float32, shape ...int64) ([][]float32, error) {
	var hold runtime.Pinner // the tensor is only a view of x
	defer hold.Unpin()
	hold.Pin(&x[0])
	var in uintptr
	if err := failed(ort.newTensor(ort.memory, &x[0], uintptr(len(x)*4), &shape[0], uintptr(len(shape)), 1, &in)); err != nil { // 1: float32
		return nil, err
	}
	defer ort.releaseValue(in)
	values := make([]uintptr, len(m.out))
	if err := failed(ort.run(m.session, 0, &m.in, &in, 1, &m.out[0], uintptr(len(m.out)), &values[0])); err != nil {
		return nil, err
	}
	out := make([][]float32, len(values))
	for i, v := range values {
		defer ort.releaseValue(v)
		var at *float32
		var size uintptr
		if err := errors.Join(failed(ort.data(v, &at)), failed(ort.size(v, &size))); err != nil {
			return nil, err
		}
		out[i] = slices.Clone(unsafe.Slice(at, size/4))
	}
	return out, nil
}
