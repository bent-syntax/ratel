package tray

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"ratel.app/addon/bus"
)

// A bar for one test: it takes the icon, reads it as Waybar does, and clicks.
func TestIcon(t *testing.T) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("no bus here")
	}
	b, err := bus.Session()
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	came := make(chan string, 4)
	b.Serve("/StatusNotifierWatcher", func(m *bus.Message) (string, []any, error) {
		came <- m.Values[0].(string)
		return "", nil, nil
	})
	file := filepath.Join(t.TempDir(), "a.png")
	f, _ := os.Create(file)
	png.Encode(f, image.NewRGBA(image.Rect(0, 0, 128, 128)))
	f.Close()
	i, err := Open("Test") // before there is a bar
	if err != nil {
		t.Fatal(err)
	}
	defer i.Close()
	if err := b.Own(host); err != nil {
		t.Skip("a real bar runs here:", err)
	}
	name := <-came
	if err := i.Show("It is on", file); err != nil {
		t.Fatal(err)
	}
	i.Menu([]Item{{0, "It is on"}, {}, {7, "Off"}})
	p, err := b.Get(name, "/StatusNotifierItem", item, "IconPixmap")
	if err != nil || p.At(0).At(0).Int() != 64 || len(p.At(0).At(2).Items()) != 64*64*4 {
		t.Error("the picture:", err)
	}
	v, err := b.Call(name, "/Menu", menus+".GetLayout", "iias", 0, -1, []any{})
	if err != nil || v.At(1).At(2).At(2).At(1).At("label").Str() != "Off" || v.At(1).At(2).At(1).At(1).At("type").Str() != "separator" {
		t.Error("the menu:", v, err)
	}
	for _, n := range []int{1, 3} { // the first one only tells
		if _, err := b.Ask(name, "/Menu", menus+".Event", "isvu", n, "clicked", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if n := i.Next(3); n != 7 {
		t.Error("the click:", n)
	}
}
