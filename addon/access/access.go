// Package access reads what is in the windows of other programs on a Linux desktop (buttons, fields, text) and uses it, through the accessibility bus AT-SPI.
package access

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"ratel.app/addon/bus"
)

// Item is something in a window. Its place is from the corner of that window.
type Item struct {
	d                         *Desk
	to, path                  string
	Kind, Name, Help          string
	Left, Top, Right, Bottom  int
	Password, Edits, Text     bool
	Enabled, Focused, Checked bool
	Selected, Open, Shown     bool
	Active                    bool
	Actions                   int
	Parent                    *Item
	value                     bool
}

// Desk is the connection with all programs.
type Desk struct {
	user, b  *bus.Bus
	OnScreen bool // places from the corner of the screens; only X11 knows those
}

const acc, comp, props = "org.a11y.atspi.Accessible.", "org.a11y.atspi.Component.", "org.freedesktop.DBus.Properties."

// Open connects, and tells the programs that somebody reads along: browsers only then fill their pages in.
func Open() (*Desk, error) {
	s, err := bus.Session()
	if err != nil {
		return nil, err
	}
	for _, p := range []string{"IsEnabled", "ScreenReaderEnabled"} {
		s.Ask("org.a11y.Bus", "/org/a11y/bus", props+"Set", "ssv", "org.a11y.Status", p, true)
	}
	v, err := s.Ask("org.a11y.Bus", "/org/a11y/bus", "org.a11y.Bus.GetAddress", "")
	if err != nil {
		s.Close()
		return nil, fmt.Errorf("access: this desktop has no accessibility bus: %w", err)
	}
	at, _ := v[0].(string)
	b, err := bus.Open(at)
	if err != nil {
		s.Close()
		return nil, err
	}
	return &Desk{user: s, b: b}, nil
}

// Close ends the connection.
func (d *Desk) Close() { d.b.Close(); d.user.Close() }

func (i *Item) ask(method, kinds string, args ...any) ([]any, error) {
	return i.d.b.Wait(1.5, i.to, i.path, method, kinds, args...)
}
func (i *Item) get(of, name string) any {
	v, err := i.ask(props+"Get", "ss", of, name)
	if err != nil || len(v) != 1 {
		return nil
	}
	x, _ := v[0].(bus.Variant)
	return x.Value
}

func (i *Item) children() []*Item {
	v, err := i.ask(acc+"GetChildren", "")
	if err != nil || len(v) != 1 {
		return nil
	}
	list, _ := v[0].([]any)
	var out []*Item
	for _, x := range list {
		p, _ := x.([]any)
		if len(p) != 2 {
			continue
		}
		to, _ := p[0].(string)
		path, _ := p[1].(string)
		if to != "" && path != "" && path != "/org/a11y/atspi/null" {
			out = append(out, &Item{d: i.d, to: to, path: path, Parent: i})
		}
	}
	return out
}

// Windows gives the windows of all programs, or of one process (0: all).
func (d *Desk) Windows(pid int) []*Item {
	root := &Item{d: d, to: "org.a11y.atspi.Registry", path: "/org/a11y/atspi/accessible/root"}
	var lock sync.Mutex
	var wg sync.WaitGroup
	var out []*Item
	for _, app := range root.children() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if pid != 0 {
				v, err := d.b.Ask("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.GetConnectionUnixProcessID", "s", app.to)
				if err != nil || v[0] != pid {
					return
				}
			}
			for _, w := range app.children() {
				if w.Look() == nil {
					lock.Lock()
					out = append(out, w)
					lock.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return out
}

var kinds = map[string]string{
	"push button": "button", "button": "button", "toggle button": "button", "push button menu": "splitbutton", "split button": "splitbutton", "check box": "checkbox", "switch": "checkbox",
	"radio button": "radio", "combo box": "combobox", "entry": "edit", "text": "edit", "password text": "edit", "editbar": "edit", "autocomplete": "edit", "terminal": "document",
	"link": "link", "label": "text", "static": "text", "paragraph": "text", "heading": "text", "caption": "text", "image": "image", "icon": "image", "list item": "listitem",
	"menu item": "menuitem", "check menu item": "menuitem", "radio menu item": "menuitem", "menu": "menuitem", "tearoff menu item": "menuitem", "page tab": "tab", "slider": "slider",
	"spin button": "spinner", "table cell": "dataitem", "tree item": "treeitem", "document web": "document", "document frame": "document", "document text": "document",
	"document spreadsheet": "document", "document presentation": "document", "progress bar": "progressbar", "level bar": "progressbar", "tool tip": "tooltip", "scroll bar": "scrollbar",
	"table column header": "headeritem", "column header": "headeritem", "row header": "headeritem", "table row header": "headeritem", "status bar": "statusbar",
	// the names of GTK 4
	"text box": "edit", "search box": "edit", "checkbox": "checkbox", "radio": "radio", "menu item checkbox": "menuitem", "menu item radio": "menuitem", "tab": "tab", "option": "listitem",
	"grid cell": "dataitem", "cell": "dataitem", "spinbutton": "spinner", "scrollbar": "scrollbar", "progressbar": "progressbar", "img": "image",
}

// Look reads the item again.
func (i *Item) Look() error {
	v, err := i.ask(acc+"GetState", "")
	if err != nil {
		return err
	}
	var bits uint64
	if s, _ := v[0].([]any); len(s) > 0 {
		for n, x := range s[:min(2, len(s))] {
			w, _ := x.(int)
			bits |= uint64(uint32(w)) << (32 * n)
		}
	}
	on := func(n int) bool { return bits>>n&1 != 0 }
	if on(6) {
		return errors.New("access: it is gone")
	}
	i.Active, i.Checked, i.Edits, i.Focused, i.Selected, i.Shown = on(1), on(4) || on(20), on(7), on(12), on(23), on(25)
	i.Enabled, i.Open = on(24) || on(8), on(10)
	if v, err = i.ask(acc+"GetRoleName", ""); err != nil {
		return err
	}
	role, _ := v[0].(string)
	i.Password = role == "password text"
	if i.Kind = kinds[role]; i.Kind == "" {
		i.Kind = role
	}
	if i.Kind == "edit" && !i.Edits && !i.Password && role == "text" {
		i.Kind = "text"
	}
	i.Name, _ = i.get("org.a11y.atspi.Accessible", "Name").(string)
	v, _ = i.ask(acc+"GetInterfaces", "")
	i.Text, i.value, i.Actions = false, false, 0
	if len(v) == 1 {
		all, _ := v[0].([]any)
		for _, x := range all {
			switch x {
			case "org.a11y.atspi.Text":
				i.Text = true
			case "org.a11y.atspi.Value":
				i.value = true
			case "org.a11y.atspi.Action":
				i.Actions, _ = i.get("org.a11y.atspi.Action", "NActions").(int)
			}
		}
	}
	if i.Name == "" {
		i.Help, _ = i.get("org.a11y.atspi.Accessible", "Description").(string)
	}
	i.Left, i.Top, i.Right, i.Bottom = 0, 0, 0, 0
	from := 1
	if i.d.OnScreen {
		from = 0
	}
	if v, err = i.ask(comp+"GetExtents", "u", from); err == nil && len(v) == 1 {
		if r, _ := v[0].([]any); len(r) == 4 {
			var n [4]int
			for k := range n {
				n[k], _ = r[k].(int)
			}
			i.Left, i.Top, i.Right, i.Bottom = n[0], n[1], n[0]+n[2], n[1]+n[3]
		}
	}
	return nil
}

// All gives everything that shows below the item, in the order of the window. The second one is false when the time (in seconds) was up before the end.
func (i *Item) All(seconds float64) ([]*Item, bool) {
	end := time.Now().Add(time.Duration(seconds * float64(time.Second)))
	slots := make(chan bool, 32) // programs answer one by one, but the way there and back takes the time
	whole := true
	var lock sync.Mutex
	var below func(p *Item, deep int) []*Item
	below = func(p *Item, deep int) []*Item {
		if time.Now().After(end) || deep > 80 {
			lock.Lock()
			whole = false
			lock.Unlock()
			return nil
		}
		slots <- true
		kids := p.children()
		<-slots
		parts := make([][]*Item, len(kids))
		var wg sync.WaitGroup
		for n, k := range kids {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if time.Now().After(end) {
					lock.Lock()
					whole = false
					lock.Unlock()
					return
				}
				slots <- true
				err := k.Look()
				<-slots
				if err == nil && k.Shown {
					parts[n] = append([]*Item{k}, below(k, deep+1)...)
				}
			}()
		}
		wg.Wait()
		var out []*Item
		for _, x := range parts {
			out = append(out, x...)
		}
		return out
	}
	out := below(i, 0)
	return out, whole
}

// Value gives the text of a field (at most so many letters), or the number of a slider.
func (i *Item) Value(most int) string {
	if i.Password {
		return ""
	}
	if i.Text {
		if v, err := i.ask("org.a11y.atspi.Text.GetText", "ii", 0, -1); err == nil && len(v) == 1 {
			s, _ := v[0].(string)
			if r := []rune(s); len(r) > most {
				s = string(r[len(r)-most:])
			}
			return strings.ReplaceAll(s, "\ufffc", "")
		}
	}
	if i.value {
		if x := i.get("org.a11y.atspi.Value", "CurrentValue"); x != nil {
			return fmt.Sprint(x)
		}
	}
	return ""
}

// Press does what a click on it does. False: it has nothing to press.
func (i *Item) Press() (bool, error) {
	if i.Actions == 0 {
		return false, nil
	}
	v, err := i.ask("org.a11y.atspi.Action.DoAction", "i", 0)
	if err != nil {
		return false, err
	}
	return v[0] == true, nil
}

// Focus gives it the keyboard.
func (i *Item) Focus() bool {
	v, err := i.ask(comp+"GrabFocus", "")
	return err == nil && v[0] == true
}

// Show scrolls until it is in view.
func (i *Item) Show() bool {
	v, err := i.ask(comp+"ScrollTo", "u", 6)
	return err == nil && v[0] == true
}

// Id says which one it is, as long as its program runs.
func (i *Item) Id() string { return i.to + i.path }
