package access

import (
	"os"
	"os/exec"
	"testing"
	"time"
)

// Only on a desktop with zenity: a real window with a field and two buttons.
func TestWindow(t *testing.T) {
	if _, err := exec.LookPath("zenity"); err != nil || os.Getenv("DISPLAY")+os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("no desktop with zenity here")
	}
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	c := exec.Command("zenity", "--entry", "--title=Ratel test", "--text=Your name", "--entry-text=Bob")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer c.Process.Kill()
	var w *Item
	for n := 0; n < 50 && w == nil; n++ {
		time.Sleep(200 * time.Millisecond)
		if all := d.Windows(c.Process.Pid); len(all) > 0 {
			w = all[0]
		}
	}
	if w == nil {
		t.Fatal("the window is not there")
	}
	time.Sleep(500 * time.Millisecond)
	begin := time.Now()
	all, whole := w.All(3)
	t.Log(len(all), "items in", time.Since(begin), whole)
	var field, cancel *Item
	for _, i := range all {
		t.Logf("%s %q %q %d,%d-%d,%d actions %d enabled %v", i.Kind, i.Name, i.Value(50), i.Left, i.Top, i.Right, i.Bottom, i.Actions, i.Enabled)
		if i.Kind == "edit" && i.Value(50) == "Bob" {
			field = i
		}
		if i.Kind == "button" && i.Name == "Cancel" {
			cancel = i
		}
	}
	if field == nil || cancel == nil {
		t.Fatal("not everything is there")
	}
	if ok, err := cancel.Press(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the button did nothing")
	}
}
