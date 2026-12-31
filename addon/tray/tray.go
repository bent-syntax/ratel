// Package tray puts an icon with a menu next to the clock of a Linux desktop (StatusNotifierItem, as KDE, Waybar and the extension of GNOME show it).
package tray

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/png"
	"os"
	"sync"
	"time"

	"ratel.app/addon/bus"
)

// Item is one line of the menu. Id 0 with a text is a line that only tells; no text is a stripe.
type Item struct {
	Id   int
	Text string
}

// Icon is the place next to the clock.
type Icon struct {
	b          *bus.Bus
	name       string
	lock       sync.Mutex
	tip, title string
	picture    []any
	menu       []Item
	turn       int
	clicks     chan int
}

const item, host, menus = "org.kde.StatusNotifierItem", "org.kde.StatusNotifierWatcher", "com.canonical.dbusmenu"

// Open makes the icon of the program title. It shows as soon as there is a bar that shows icons, also when that starts later.
func Open(title string) (*Icon, error) {
	b, err := bus.Session()
	if err != nil {
		return nil, err
	}
	t := &Icon{b: b, title: title, name: fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid()), clicks: make(chan int, 8)}
	b.Serve("/StatusNotifierItem", t.item)
	b.Serve("/Menu", t.menuCall)
	if err := b.Own(t.name); err != nil {
		b.Close()
		return nil, err
	}
	if err := b.Hear("type='signal',sender='org.freedesktop.DBus',member='NameOwnerChanged',arg0='"+host+"'", func(m *bus.Message) {
		if m.Name == "NameOwnerChanged" && len(m.Values) == 3 && m.Values[0] == host && m.Values[2] != "" {
			go t.register()
		}
	}); err != nil {
		b.Close()
		return nil, err
	}
	t.register()
	return t, nil
}

func (t *Icon) register() error {
	_, err := t.b.Ask(host, "/StatusNotifierWatcher", host+".RegisterStatusNotifierItem", "s", t.name)
	return err
}

// Shows tells whether there is a bar that shows icons.
func (t *Icon) Shows() bool { return t.b.Has(host) }

// Show sets the text and the picture (the file of a .png, or of an .ico that holds one).
func (t *Icon) Show(tip, file string) error {
	p, err := picture(file)
	if err != nil {
		return err
	}
	t.lock.Lock()
	t.tip, t.picture = tip, p
	t.lock.Unlock()
	for _, s := range []string{".NewIcon", ".NewToolTip", ".NewTitle"} {
		if err := t.b.Tell("/StatusNotifierItem", item+s, ""); err != nil {
			return err
		}
	}
	return nil
}

// Menu sets the lines of the menu.
func (t *Icon) Menu(all []Item) error {
	t.lock.Lock()
	t.menu = all
	t.turn++
	n := t.turn
	t.lock.Unlock()
	return t.b.Tell("/Menu", menus+".LayoutUpdated", "ui", n, 0)
}

// Next waits for a click in the menu, at most so many seconds. It gives the Id of the line, or 0.
func (t *Icon) Next(seconds float64) int {
	select {
	case n := <-t.clicks:
		return n
	case <-time.After(time.Duration(seconds * float64(time.Second))):
		return 0
	}
}

// Close takes the icon away.
func (t *Icon) Close() { t.b.Close() }

func picture(file string) ([]any, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	if n := bytes.Index(b, []byte("\x89PNG")); n > 0 { // the picture inside an .ico
		b = b[bytes.LastIndex(b, []byte("\x89PNG")):]
	}
	m, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("tray: %s: %w", file, err)
	}
	r := m.Bounds()
	step := max(1, max(r.Dx(), r.Dy())/64) // small is enough next to a clock
	w, h := r.Dx()/step, r.Dy()/step
	out := make([]byte, 0, 4*w*h)
	for y := range h {
		for x := range w {
			cr, cg, cb, ca := m.At(r.Min.X+x*step, r.Min.Y+y*step).RGBA()
			if ca > 0 {
				cr, cg, cb = cr*0xFFFF/ca, cg*0xFFFF/ca, cb*0xFFFF/ca
			}
			out = binary.BigEndian.AppendUint32(out, ca>>8<<24|cr>>8<<16|cg>>8<<8|cb>>8)
		}
	}
	return []any{[]any{w, h, out}}, nil
}

var unknown = &bus.Error{Name: "org.freedesktop.DBus.Error.UnknownMethod", Text: "nothing here"}

func properties(m *bus.Message, all []bus.Pair) (string, []any, error) {
	switch m.Name {
	case "GetAll":
		return "a{sv}", []any{all}, nil
	case "Get":
		for _, p := range all {
			if len(m.Values) == 2 && p.Key == m.Values[1] {
				return "v", []any{p.Value}, nil
			}
		}
		return "", nil, &bus.Error{Name: "org.freedesktop.DBus.Error.UnknownProperty", Text: "no such property"}
	}
	return "", nil, unknown
}

func (t *Icon) item(m *bus.Message) (string, []any, error) {
	t.lock.Lock()
	defer t.lock.Unlock()
	if m.Interface == "org.freedesktop.DBus.Properties" {
		s := func(x string) bus.Variant { return bus.Variant{Kind: "s", Value: x} }
		pic := t.picture
		if pic == nil {
			pic = []any{}
		}
		return properties(m, []bus.Pair{{Key: "Category", Value: s("ApplicationStatus")}, {Key: "Id", Value: s(t.title)}, {Key: "Title", Value: s(t.title)}, {Key: "Status", Value: s("Active")},
			{Key: "IconName", Value: s("")}, {Key: "IconPixmap", Value: bus.Variant{Kind: "a(iiay)", Value: pic}}, {Key: "ItemIsMenu", Value: bus.Variant{Kind: "b", Value: true}},
			{Key: "Menu", Value: bus.Variant{Kind: "o", Value: "/Menu"}},
			{Key: "ToolTip", Value: bus.Variant{Kind: "(sa(iiay)ss)", Value: []any{"", []any{}, t.tip, ""}}}})
	}
	switch m.Name {
	case "Activate", "SecondaryActivate", "ContextMenu", "Scroll": // the bar shows the menu itself
		return "", nil, nil
	}
	return "", nil, unknown
}

func (t *Icon) line(i Item) []bus.Pair {
	if i.Text == "" {
		return []bus.Pair{{Key: "type", Value: bus.Variant{Kind: "s", Value: "separator"}}}
	}
	return []bus.Pair{{Key: "label", Value: bus.Variant{Kind: "s", Value: i.Text}}, {Key: "enabled", Value: bus.Variant{Kind: "b", Value: i.Id != 0}}}
}

// The number of a line for the bar is its place, from 1: two lines that only tell have the same Id.
func (t *Icon) menuCall(m *bus.Message) (string, []any, error) {
	t.lock.Lock()
	defer t.lock.Unlock()
	switch m.Name {
	case "GetLayout":
		kids := []any{}
		for n, i := range t.menu {
			kids = append(kids, bus.Variant{Kind: "(ia{sv}av)", Value: []any{n + 1, t.line(i), []any{}}})
		}
		return "u(ia{sv}av)", []any{t.turn, []any{0, []bus.Pair{{Key: "children-display", Value: bus.Variant{Kind: "s", Value: "submenu"}}}, kids}}, nil
	case "GetGroupProperties":
		out := []any{}
		for n, i := range t.menu {
			out = append(out, []any{n + 1, t.line(i)})
		}
		return "a(ia{sv})", []any{out}, nil
	case "Event":
		if len(m.Values) == 4 && m.Values[1] == "clicked" {
			t.click(m.Values[0])
		}
		return "", nil, nil
	case "EventGroup":
		if len(m.Values) == 1 {
			all, _ := m.Values[0].([]any)
			for _, e := range all {
				if x, _ := e.([]any); len(x) == 4 && x[1] == "clicked" {
					t.click(x[0])
				}
			}
		}
		return "ai", []any{[]any{}}, nil
	case "AboutToShow":
		return "b", []any{false}, nil
	case "AboutToShowGroup":
		return "aiai", []any{[]any{}, []any{}}, nil
	case "Get", "GetAll":
		return properties(m, []bus.Pair{{Key: "Version", Value: bus.Variant{Kind: "u", Value: 3}}, {Key: "Status", Value: bus.Variant{Kind: "s", Value: "normal"}},
			{Key: "TextDirection", Value: bus.Variant{Kind: "s", Value: "ltr"}}, {Key: "IconThemePath", Value: bus.Variant{Kind: "as", Value: []any{}}}})
	}
	return "", nil, unknown
}

func (t *Icon) click(place any) {
	n, _ := place.(int)
	if n < 1 || n > len(t.menu) || t.menu[n-1].Id == 0 {
		return
	}
	select {
	case t.clicks <- t.menu[n-1].Id:
	default:
	}
}
