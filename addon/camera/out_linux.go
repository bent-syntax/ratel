package camera

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

type outSystem struct {
	fd     int
	file   string
	b      []byte
	w, h   int
	tells  bool // the module says when a program looks
	looks  bool
	looked time.Time
}

const (
	queryCap  = 0x80685600
	setFormat = 0xC0D05605
	setSpeed  = 0xC0CC5616
	subscribe = 0x4020565A
	nextEvent = 0x80885659
	usage     = 0x08000000 + 0x08E00000 + 1 // V4L2_EVENT_PRI_CLIENT_USAGE, from version 0.13 of the module on
)

func ioctl(fd int, what uintptr, b []byte) error {
	for {
		_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), what, uintptr(unsafe.Pointer(&b[0])))
		if e == 0 {
			return nil
		}
		if e != syscall.EINTR {
			return e
		}
	}
}

// loopbacks gives the devices of v4l2loopback, the one with "Nova" or "OBS" in its name first.
func loopbacks() (out []string) {
	all, _ := filepath.Glob("/sys/devices/virtual/video4linux/video*")
	for _, dir := range all {
		b, _ := os.ReadFile(dir + "/name")
		file := "/dev/" + filepath.Base(dir)
		if n := string(b); strings.Contains(n, "Nova") || strings.Contains(n, "OBS") {
			out = append([]string{file}, out...)
		} else {
			out = append(out, file)
		}
	}
	return out
}

func outThere() error {
	if len(loopbacks()) == 0 {
		return errors.New("camera: there is no virtual camera: install v4l2loopback-dkms and run: sudo modprobe v4l2loopback exclusive_caps=1")
	}
	return nil
}

func (o *Out) open(name string, w, h, fps int) error {
	files := loopbacks()
	if name != "" {
		files = []string{name}
	}
	last := outThere()
	for _, file := range files {
		fd, err := syscall.Open(file, syscall.O_RDWR|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
		if err != nil {
			last = fmt.Errorf("camera: %s: %w", file, err)
			continue
		}
		if last = o.start(fd, w, h, fps); last == nil {
			o.fd, o.file, o.w, o.h, o.b = fd, file, w, h, make([]byte, 2*w*h)
			return nil
		}
		syscall.Close(fd)
	}
	return last
}

func (o *Out) start(fd, w, h, fps int) error {
	le := binary.LittleEndian
	cap := make([]byte, 104)
	if err := ioctl(fd, queryCap, cap); err != nil {
		return fmt.Errorf("camera: %w", err)
	}
	if !strings.HasPrefix(string(cap), "v4l2 loopback") {
		return errors.New("camera: this one is not of v4l2loopback")
	}
	o.Name = strings.TrimRight(string(cap[16:48]), "\x00")
	f := make([]byte, 208)
	le.PutUint32(f, 2) // V4L2_BUF_TYPE_VIDEO_OUTPUT
	for i, x := range []int{w, h, 'Y' | 'U'<<8 | 'Y'<<16 | 'V'<<24, 1, 2 * w, 2 * w * h, 8} {
		le.PutUint32(f[8+4*i:], uint32(x))
	}
	if err := ioctl(fd, setFormat, f); err == syscall.EBUSY {
		return errors.New("camera: another program fills it")
	} else if err != nil {
		return fmt.Errorf("camera: %w", err)
	}
	if int(le.Uint32(f[8:])) != w || int(le.Uint32(f[12:])) != h || string(f[16:20]) != "YUYV" {
		return errors.New("camera: it wants another size now")
	}
	p := make([]byte, 204)
	le.PutUint32(p, 2)
	le.PutUint32(p[12:], 1)
	le.PutUint32(p[16:], uint32(fps))
	ioctl(fd, setSpeed, p) // only what programs see as the speed
	s := make([]byte, 32)
	le.PutUint32(s, usage)
	o.tells = ioctl(fd, subscribe, s) == nil
	return nil
}

// Every program knows YUYV.
func (o *Out) send(nv12 []byte) error {
	if o.b == nil {
		return errors.New("camera: it is closed")
	}
	w, h := o.w, o.h
	for y := range h {
		light, colour, to := nv12[y*w:(y+1)*w], nv12[w*(h+y/2):][:w], o.b[2*y*w:][:2*w]
		for x := 0; x+1 < w; x += 2 {
			to[2*x], to[2*x+1], to[2*x+2], to[2*x+3] = light[x], colour[x], light[x+1], colour[x+1]
		}
	}
	_, err := syscall.Write(o.fd, o.b)
	if err == syscall.EAGAIN || err == syscall.EINTR {
		return nil // the next one
	}
	return err
}

func (o *Out) used() bool {
	if o.b == nil {
		return false
	}
	for e := make([]byte, 136); o.tells && ioctl(o.fd, nextEvent, e) == nil; {
		if binary.LittleEndian.Uint32(e) == usage {
			o.looks = binary.LittleEndian.Uint32(e[8:]) != 0
		}
	}
	if o.tells || time.Since(o.looked) < 700*time.Millisecond {
		return o.looks
	}
	o.looked, o.looks = time.Now(), false // an old module: who has it open
	all, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	own := fmt.Sprintf("/proc/%d/", os.Getpid())
	for _, f := range all {
		if to, _ := os.Readlink(f); to == o.file && !strings.HasPrefix(f, own) {
			o.looks = true
		}
	}
	return o.looks
}

func (o *Out) close() {
	if o.b != nil {
		o.b = nil
		syscall.Close(o.fd)
	}
}
