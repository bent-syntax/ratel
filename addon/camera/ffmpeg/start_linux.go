package ffmpeg

import (
	"os/exec"
	"syscall"
)

// start starts c so that it never stays behind: Linux kills it when the thread that started it ends, so the caller must keep that thread.
func start(c *exec.Cmd) error {
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return c.Start()
}
