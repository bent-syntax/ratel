// Package camera gives the pictures of a camera, a video or an image file.
package camera

import (
	"bufio"
	"fmt"
	"io"
	"runtime"

	"ratel.app/addon/camera/ffmpeg"
)

// Camera is an open camera.
type Camera struct{ s *ffmpeg.Stream[*Picture] }

// List gives the names of the cameras.
func List() ([]string, error) { return ffmpeg.List("video") }

// Open opens a camera: "" is the first one, or (a part of) a name of List. It also opens a video file or an address that starts with http, https or rtsp.
func Open(what string) (*Camera, error) {
	s, err := ffmpeg.Open("video", what, 1, read, "-an", "-sn", "-dn", "-vf", `scale=min(1920\,iw):-1`, "-fps_mode", "passthrough", "-pix_fmt", "rgb24", "-c:v", "ppm", "-f", "image2pipe", "-flush_packets", "1", "pipe:1")
	if err != nil {
		return nil, err
	}
	c := &Camera{s}
	runtime.SetFinalizer(c, (*Camera).Close)
	return c, nil
}

// read takes one picture in the format PPM, which says its size.
func read(r *bufio.Reader) (*Picture, error) {
	p := &Picture{}
	if _, err := fmt.Fscanf(r, "P6\n%d %d\n255", &p.W, &p.H); err != nil {
		return nil, err
	}
	r.ReadByte()
	p.Pix = make([]byte, p.W*p.H*3)
	_, err := io.ReadFull(r, p.Pix)
	return p, err
}

// Next waits for a picture that was not given yet. A camera gives the newest one, a video file every one, and an error at the end.
func (c *Camera) Next() (*Picture, error) {
	defer runtime.KeepAlive(c)
	return c.s.Next()
}

// Close stops the camera.
func (c *Camera) Close() { c.s.Close() }
