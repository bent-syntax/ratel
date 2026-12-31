package camera

import (
	"errors"
	"runtime"
)

// Out is a camera that other programs can use; this program makes its pictures.
// On Windows it is the "OBS Virtual Camera", so OBS must be installed. On Linux it is a device of the kernel module v4l2loopback.
type Out struct {
	Name string
	n    int
	outSystem
}

// NewOut takes that camera. name is only for a test, "" is the real one. The width and height are even. There is an error when another program fills it.
func NewOut(name string, w, h, fps int) (*Out, error) {
	if w < 2 || h < 2 || w%2+h%2 != 0 || w > 7680 || h > 4320 || fps < 1 {
		return nil, errors.New("camera: not a good size")
	}
	o := &Out{n: w * h * 3 / 2}
	if err := o.open(name, w, h, fps); err != nil {
		return nil, err
	}
	runtime.SetFinalizer(o, (*Out).Close)
	return o, nil
}

// Send shows a picture: NV12, so the brightness of every point, then the two colours in turn at half the size.
func (o *Out) Send(nv12 []byte) error {
	defer runtime.KeepAlive(o)
	if len(nv12) != o.n {
		return errors.New("camera: this picture has another size")
	}
	return o.send(nv12)
}

// Used tells if a program looks at it now.
func (o *Out) Used() bool {
	defer runtime.KeepAlive(o)
	return o.used()
}

// Close lets go of the camera.
func (o *Out) Close() {
	runtime.SetFinalizer(o, nil)
	o.close()
}

// OutThere tells if this computer has such a camera, and what to do when it has not.
func OutThere() error { return outThere() }
