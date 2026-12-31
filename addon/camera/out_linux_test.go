package camera

import (
	"os/exec"
	"testing"
	"time"
)

// A picture that is bright on the left goes in; another program (ffmpeg) sees it.
func TestOut(t *testing.T) {
	if _, err := NewOut("", 3, 2, 30); err == nil {
		t.Fatal("a bad size is taken")
	}
	o, err := NewOut("", 640, 480, 30)
	if err != nil {
		t.Skip(err)
	}
	defer o.Close()
	b := make([]byte, 640*480*3/2)
	for i := range b {
		b[i] = 128
		if i < 640*480 {
			b[i] = 40
			if i%640 < 320 {
				b[i] = 200
			}
		}
	}
	if o.Send(b[1:]) == nil {
		t.Error("a wrong picture is taken")
	}
	if err := o.Send(b); err != nil {
		t.Fatal(err)
	}
	t.Log(o.Name, o.file, "tells who looks:", o.tells)
	if o.Used() {
		t.Error("used, but nobody looks")
	}
	if two, err := NewOut("", 640, 480, 30); err == nil {
		two.Close()
		t.Error("two programs fill it")
	}
	c := exec.Command("ffmpeg", "-loglevel", "error", "-f", "v4l2", "-i", o.file, "-frames:v", "60", "-vf", "format=gray", "-f", "rawvideo", "-")
	done := make(chan []byte, 1)
	go func() { x, err := c.Output(); t.Log("ffmpeg:", err); done <- x }()
	seen := false
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); {
		o.Send(b)
		seen = seen || o.Used()
		time.Sleep(33 * time.Millisecond)
		select {
		case x := <-done:
			if len(x) < 640*480 {
				t.Fatal("the other program got ", len(x), " bytes")
			}
			p := x[len(x)-640*480:]
			if p[100] < p[500]+100 {
				t.Error("another picture came out: ", p[100], p[500])
			}
			if !seen {
				t.Error("not used, but a program looked")
			}
			time.Sleep(time.Second)
			if o.Used() {
				t.Error("still used")
			}
			return
		default:
		}
	}
	c.Process.Kill()
	t.Error("the other program gets nothing")
}
