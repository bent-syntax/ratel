package ffmpeg

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")

// Windows kills what is in this job when the last handle of it goes, so also when this program crashes or is killed.
var job = sync.OnceValue(func() uintptr {
	h, _, _ := kernel.NewProc("CreateJobObjectW").Call(0, 0)
	limits := [18]uint64{2: 0x2000} // JOBOBJECT_EXTENDED_LIMIT_INFORMATION with LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	kernel.NewProc("SetInformationJobObject").Call(h, 9, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
	return h
})

// start starts c so that it never stays behind. When the job does not work, ffmpeg still ends as soon as it writes something.
func start(c *exec.Cmd) error {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW, for a program without a console
	if err := c.Start(); err != nil {
		return err
	}
	if h, err := syscall.OpenProcess(0x101, false, uint32(c.Process.Pid)); err == nil { // PROCESS_SET_QUOTA | PROCESS_TERMINATE
		kernel.NewProc("AssignProcessToJobObject").Call(job(), uintptr(h))
		syscall.CloseHandle(h)
	}
	return nil
}
