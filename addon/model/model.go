// Package model runs a model in a .onnx file with ONNX Runtime, on the processor.
package model

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sync"
	"unsafe"

	"ratel.app/addon/native"
	"ratel.app/addon/purego"
)

// Tensor is a block of numbers with a shape. A model wants floats (F) or whole numbers (I); the other list is empty.
type Tensor struct {
	F     []float32
	I     []int
	Shape []int
}

// Floats makes a block of floats, such as model.floats(x, 1, 3, 224, 224).
func Floats(x []float32, shape ...int) Tensor { return Tensor{x, []int{}, shape} }

// Ints makes a block of whole numbers.
func Ints(x []int, shape ...int) Tensor { return Tensor{[]float32{}, x, shape} }

// Model is a model that is ready. It stays until the program ends. More tasks can run it at once.
type Model struct {
	Inputs, Outputs []string // the names that the model has for them, in the order of Run
	session         uintptr
	in, out         []*byte
}

// The functions of ONNX Runtime that this needs. A number is the place in struct OrtApi of onnxruntime_c_api.h, version 28.
// Everything that ONNX Runtime makes is a uintptr here, and so is the answer of a function: 0, or a status with a message.
var ort struct {
	message                     func(status uintptr) string
	newEnv                      func(level int32, name string, env *uintptr) uintptr
	newSession                  func(env uintptr, model *byte, size, options uintptr, session *uintptr) uintptr
	run                         func(session, options uintptr, inNames **byte, in *uintptr, ins uintptr, outNames **byte, outs uintptr, out *uintptr) uintptr
	newOptions                  func(options *uintptr) uintptr
	tell                        func(options uintptr, level int32) uintptr
	threads                     func(options uintptr, n int32) uintptr
	ins, outs                   func(session uintptr, n *uintptr) uintptr
	inName, outName             func(session, i, allocator uintptr, name **byte) uintptr
	newTensor                   func(memory uintptr, data unsafe.Pointer, size uintptr, shape *int64, dims uintptr, kind int32, value *uintptr) uintptr
	data                        func(value uintptr, at *unsafe.Pointer) uintptr
	kind                        func(info uintptr, kind *int32) uintptr
	dims                        func(info uintptr, n *uintptr) uintptr
	shape                       func(info uintptr, shape *int64, n uintptr) uintptr
	info                        func(value uintptr, info *uintptr) uintptr
	newMemory                   func(allocator, kind int32, memory *uintptr) uintptr
	allocator                   func(a *uintptr) uintptr
	releaseStatus, releaseValue func(uintptr)
	releaseInfo, releaseOptions func(uintptr)
	env, memory, normal         uintptr
}

var start = sync.OnceValue(func() error {
	onnx, _, err := native.Engine("model")
	if err != nil {
		return err
	}
	var base func() *[2]uintptr
	onnx.Func(&base, "OrtGetApiBase")
	var api func(version uint32) *[319]uintptr
	purego.RegisterFunc(&api, base()[0])
	at := api(28)
	if at == nil {
		return errors.New("the library of the addon model is too old. Get it again with: ratel get model")
	}
	for i, f := range map[int]any{
		2: &ort.message, 3: &ort.newEnv, 8: &ort.newSession, 9: &ort.run, 10: &ort.newOptions, 22: &ort.tell, 24: &ort.threads, 30: &ort.ins, 31: &ort.outs, 36: &ort.inName, 37: &ort.outName,
		49: &ort.newTensor, 51: &ort.data, 60: &ort.kind, 61: &ort.dims, 62: &ort.shape, 65: &ort.info, 69: &ort.newMemory, 78: &ort.allocator,
		93: &ort.releaseStatus, 96: &ort.releaseValue, 99: &ort.releaseInfo, 100: &ort.releaseOptions,
	} {
		purego.RegisterFunc(f, at[i])
	}
	return errors.Join(failed(ort.newEnv(3, "ratel", &ort.env)), // 3: tell only errors
		failed(ort.newMemory(0, 0, &ort.memory)), failed(ort.allocator(&ort.normal))) // normal memory of the computer
})

func failed(status uintptr) error {
	if status == 0 {
		return nil
	}
	defer ort.releaseStatus(status)
	return errors.New(ort.message(status))
}

// Open makes a model ready. threads: how many processors it may use; 1 costs the least work in total.
func Open(file string, threads int) (*Model, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	return Load(b, threads)
}

// Load is Open for the bytes of a file.
func Load(b []byte, threads int) (*Model, error) {
	if len(b) == 0 {
		return nil, errors.New("this model is empty")
	}
	if err := start(); err != nil {
		return nil, err
	}
	var options uintptr
	if err := failed(ort.newOptions(&options)); err != nil {
		return nil, err
	}
	defer ort.releaseOptions(options)
	m := &Model{}
	if err := errors.Join(failed(ort.tell(options, 3)), failed(ort.threads(options, int32(max(1, threads))))); err != nil { // 3: no warnings
		return nil, err
	}
	if err := failed(ort.newSession(ort.env, &b[0], uintptr(len(b)), options, &m.session)); err != nil {
		return nil, err
	}
	names := func(count func(uintptr, *uintptr) uintptr, name func(uintptr, uintptr, uintptr, **byte) uintptr) (texts []string, ps []*byte, err error) {
		var n uintptr
		err = failed(count(m.session, &n))
		for i := uintptr(0); i < n && err == nil; i++ {
			var p *byte // stays: a model is never closed
			if err = failed(name(m.session, i, ort.normal, &p)); err == nil {
				ps = append(ps, p)
				texts = append(texts, text(p))
			}
		}
		return
	}
	var bad, worse error
	m.Inputs, m.in, bad = names(ort.ins, ort.inName)
	m.Outputs, m.out, worse = names(ort.outs, ort.outName)
	return m, errors.Join(bad, worse)
}

func text(p *byte) string {
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	return string(unsafe.Slice(p, n))
}

// Run gives the model its inputs, in the order of m.inputs, and returns its outputs, in the order of m.outputs.
func (m *Model) Run(in ...Tensor) ([]Tensor, error) {
	if len(in) != len(m.in) {
		return nil, fmt.Errorf("this model wants %d inputs (%v), not %d", len(m.in), m.Inputs, len(in))
	}
	var hold runtime.Pinner // the tensors are only a view of the lists
	defer hold.Unpin()
	give, take := make([]uintptr, len(in)), make([]uintptr, len(m.out))
	defer func() {
		for _, v := range append(give, take...) {
			if v != 0 {
				ort.releaseValue(v)
			}
		}
	}()
	for i, t := range in {
		n, shape := 1, make([]int64, len(t.Shape)+1) // + 1: a number without a shape has a place too
		for k, d := range t.Shape {
			n *= d
			shape[k] = int64(d)
		}
		var at unsafe.Pointer
		size, kind := uintptr(0), int32(1) // 1: float32
		switch {
		case n <= 0 || n != len(t.F)+len(t.I) || len(t.F) > 0 && len(t.I) > 0:
			return nil, fmt.Errorf("%s: the shape %v does not fit %d numbers", m.Inputs[i], t.Shape, len(t.F)+len(t.I))
		case len(t.I) > 0:
			hold.Pin(&t.I[0])
			at, size, kind = unsafe.Pointer(&t.I[0]), 8, 7 // 7: int64
		default:
			hold.Pin(&t.F[0])
			at, size = unsafe.Pointer(&t.F[0]), 4
		}
		if err := failed(ort.newTensor(ort.memory, at, uintptr(n)*size, &shape[0], uintptr(len(t.Shape)), kind, &give[i])); err != nil {
			return nil, err
		}
	}
	if err := failed(ort.run(m.session, 0, &m.in[0], &give[0], uintptr(len(give)), &m.out[0], uintptr(len(take)), &take[0])); err != nil {
		return nil, err
	}
	out := make([]Tensor, len(take))
	for i, v := range take {
		var err error
		if out[i], err = read(v); err != nil {
			return nil, fmt.Errorf("%s: %w", m.Outputs[i], err)
		}
	}
	return out, nil
}

func read(v uintptr) (Tensor, error) {
	t := Tensor{[]float32{}, []int{}, []int{}}
	var info, dims uintptr
	if err := failed(ort.info(v, &info)); err != nil {
		return t, err
	}
	defer ort.releaseInfo(info)
	var kind int32
	if err := errors.Join(failed(ort.kind(info, &kind)), failed(ort.dims(info, &dims))); err != nil {
		return t, err
	}
	shape, n := make([]int64, dims+1), 1
	if err := failed(ort.shape(info, &shape[0], dims)); err != nil {
		return t, err
	}
	for _, d := range shape[:dims] {
		t.Shape = append(t.Shape, int(d))
		n *= int(d)
	}
	var at unsafe.Pointer
	if err := failed(ort.data(v, &at)); err != nil || n == 0 {
		return t, err
	}
	switch kind {
	case 1:
		t.F = slices.Clone(unsafe.Slice((*float32)(at), n))
	case 7:
		t.I = slices.Clone(unsafe.Slice((*int)(at), n))
	case 6:
		for _, x := range unsafe.Slice((*int32)(at), n) {
			t.I = append(t.I, int(x))
		}
	default:
		return t, fmt.Errorf("this kind of number (%d) is not made for Ratel yet", kind)
	}
	return t, nil
}
