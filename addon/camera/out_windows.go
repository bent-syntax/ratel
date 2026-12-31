package camera

import (
	"encoding/binary"
	"errors"
	"syscall"
	"unsafe"
)

// The shared memory of OBS (shared-memory-queue.c): numbers of 4 bytes: 0 pictures begun, 4 pictures done, 8 state (1 starting, 2 ready, 3 stopping), 12 16 20 where the
// three pictures are, 24 kind, 28 32 size, 40: 8 bytes, time per picture in 100 ns. 80 bytes, and each picture starts at a multiple of 32: 8 bytes time in ns, 24 empty, then NV12.
type outSystem struct {
	handle uintptr
	at     unsafe.Pointer
	b      []byte
	each   int
	turn   uint32
}

var (
	kernel      = syscall.NewLazyDLL("kernel32.dll")
	openMapping = kernel.NewProc("OpenFileMappingW")
	counter     = kernel.NewProc("QueryPerformanceCounter")
	frequency   = kernel.NewProc("QueryPerformanceFrequency")
	queryObject = syscall.NewLazyDLL("ntdll.dll").NewProc("NtQueryObject")
)

func outThere() error {
	path, _ := syscall.UTF16PtrFromString(`CLSID\{A3FCE0F5-3493-419F-958A-ABA1250EC20B}`)
	var key syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CLASSES_ROOT, path, 0, syscall.KEY_READ, &key) != nil {
		return errors.New("camera: OBS is not installed")
	}
	syscall.RegCloseKey(key)
	return nil
}

func (o *Out) open(name string, w, h, fps int) error {
	if err := outThere(); err != nil {
		return err
	}
	o.Name = "OBS Virtual Camera"
	if name == "" {
		name = "OBSVirtualCamVideo"
	}
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	if other, _, _ := openMapping.Call(4, 0, uintptr(unsafe.Pointer(p))); other != 0 { // another program has it, such as OBS with its own button
		syscall.CloseHandle(syscall.Handle(other))
		return errors.New("camera: another program fills it")
	}
	o.each = (o.n + 32 + 31) &^ 31
	size := 96 + 3*o.each
	m, err := syscall.CreateFileMapping(syscall.InvalidHandle, nil, syscall.PAGE_READWRITE, 0, uint32(size), p)
	if m == 0 {
		return err
	}
	at, err := syscall.MapViewOfFile(m, syscall.FILE_MAP_WRITE|syscall.FILE_MAP_READ, 0, 0, 0)
	if at == 0 {
		syscall.CloseHandle(m)
		return err
	}
	o.handle, o.at = uintptr(m), *(*unsafe.Pointer)(unsafe.Pointer(&at))
	o.b = unsafe.Slice((*byte)(o.at), size)
	head := make([]byte, 80)
	le := binary.LittleEndian
	le.PutUint32(head[8:], 1)
	for i := range 3 {
		le.PutUint32(head[12+4*i:], uint32(96+i*o.each))
	}
	le.PutUint32(head[28:], uint32(w))
	le.PutUint32(head[32:], uint32(h))
	le.PutUint64(head[40:], uint64(10000000/fps))
	copy(o.b, head)
	return nil
}

func (o *Out) put(at int, x uint32) { *(*uint32)(unsafe.Pointer(&o.b[at])) = x }

func (o *Out) send(nv12 []byte) error {
	if o.b == nil {
		return errors.New("camera: it is closed")
	}
	o.turn++
	o.put(0, o.turn)
	to := 96 + int(o.turn%3)*o.each
	var t, f int64
	counter.Call(uintptr(unsafe.Pointer(&t)))
	frequency.Call(uintptr(unsafe.Pointer(&f)))
	binary.LittleEndian.PutUint64(o.b[to:], uint64(float64(t)*1e9/float64(f)))
	copy(o.b[to+32:], nv12)
	o.put(4, o.turn)
	o.put(8, 2)
	return nil
}

// Windows counts who has the shared picture open: this program does once.
func (o *Out) used() bool {
	var info [14]uint32
	bad, _, _ := queryObject.Call(o.handle, 0, uintptr(unsafe.Pointer(&info)), 56, 0)
	return uint32(bad) == 0 && info[2] > 1
}

func (o *Out) close() {
	if o.b == nil {
		return
	}
	o.put(8, 3)
	o.b = nil
	syscall.UnmapViewOfFile(uintptr(o.at))
	syscall.CloseHandle(syscall.Handle(o.handle))
}
