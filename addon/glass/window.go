package glass

import (
	"errors"
	"os"
	"time"
)

// Event is what the user did in a window of Window: Kind is "down", "up" or "move" (the left button; X and Y), "key" (Key as on Windows: 9 is Tab, 32 the space bar, 37 to 40
// the arrows), "draw" (show it again) or "close"; "gone" when the screens are gone, "" when nothing happened.
type Event struct {
	Kind      string
	X, Y, Key int
	Shift     bool
}

var windowKeys = map[byte]int{23: 9, 9: 27, 36: 13, 65: 32, 113: 37, 111: 38, 114: 39, 116: 40}

// Window makes an ordinary window of one size, with a title, that takes the mouse and the keyboard. Next tells what happens in it. Draw it with Put and Show.
func (d *Desk) Window(title string, w, h int) (*Pane, error) {
	if w < 1 || h < 1 || w > 32000 || h > 32000 {
		return nil, errors.New("glass: not a good size")
	}
	d.lock.Lock()
	if d.events == nil {
		d.events = make(chan Event, 256)
	}
	d.lock.Unlock()
	p := &Pane{d: d, id: d.id(), w: w, h: h}
	b := u32s(p.id, d.root)
	for _, x := range []uint16{0, 0, uint16(w), uint16(h), 0, 1} {
		b = le.AppendUint16(b, x)
	}
	// BackPixel, BorderPixel, the events (keys, buttons, moving with the left one, draw again) and Colormap
	if err := d.send(1, 32, append(b, u32s(d.visual, 2|8|0x800|0x2000, 0xFF000000, 0, 1|4|8|0x100|0x8000, d.colors)...)); err != nil {
		return nil, err
	}
	if d.gc == 0 {
		d.gc = d.id()
		d.send(55, 0, u32s(d.gc, p.id, 0))
	}
	set := func(what, kind uint32, bits byte, data []byte) { // ChangeProperty
		d.send(18, 0, pad(append(append(u32s(p.id, what, kind), bits, 0, 0, 0), append(u32s(uint32(len(data)*8/int(bits))), data...)...)))
	}
	atom := func(name string) uint32 {
		r, err := d.ask(16, 0, pad(append(le.AppendUint16(nil, uint16(len(name))), append([]byte{0, 0}, name...)...)))
		if err != nil {
			return 0
		}
		return le.Uint32(r[8:])
	}
	set(atom("_NET_WM_NAME"), atom("UTF8_STRING"), 8, []byte(title))
	set(39, 31, 8, []byte(title))              // WM_NAME
	set(67, 31, 8, []byte("nova\x00Nova\x00")) // WM_CLASS
	set(atom("_NET_WM_PID"), 6, 32, u32s(uint32(os.Getpid())))
	size := make([]uint32, 18)
	size[0], size[5], size[6], size[7], size[8] = 16|32, uint32(w), uint32(h), uint32(w), uint32(h)
	set(40, 41, 32, u32s(size...)) // WM_NORMAL_HINTS: the smallest and the biggest size
	d.closes = atom("WM_DELETE_WINDOW")
	set(atom("WM_PROTOCOLS"), 4, 32, u32s(d.closes))
	return p, d.Ok()
}

// event makes an Event of what X11 says.
func (d *Desk) event(b []byte) {
	e := Event{X: int(int16(le.Uint16(b[24:]))), Y: int(int16(le.Uint16(b[26:]))), Shift: le.Uint16(b[28:])&1 != 0}
	switch b[0] & 0x7F {
	case 2:
		if e.Kind, e.Key = "key", windowKeys[b[1]]; e.Key == 0 {
			return
		}
	case 4, 5:
		if b[1] != 1 {
			return
		}
		e.Kind = map[byte]string{4: "down", 5: "up"}[b[0]&0x7F]
	case 6:
		e.Kind = "move"
	case 12:
		e = Event{Kind: "draw"}
	case 33:
		if le.Uint32(b[12:]) != d.closes {
			return
		}
		e = Event{Kind: "close"}
	default:
		return
	}
	d.lock.Lock()
	to := d.events
	d.lock.Unlock()
	select {
	case to <- e:
	default:
	}
}

// Next waits at most so many seconds for something that happens in a window.
func (d *Desk) Next(seconds float64) Event {
	select {
	case e, ok := <-d.events:
		if !ok {
			return Event{Kind: "gone"}
		}
		return e
	case <-time.After(time.Duration(seconds * float64(time.Second))):
		return Event{}
	}
}
