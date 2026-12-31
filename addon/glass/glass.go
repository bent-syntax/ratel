// Package glass shows pictures above everything on a Linux desktop: see-through where the picture is, never with the keyboard, and clicks go to what is below.
// It speaks X11, which every desktop has, those on Wayland too (XWayland).
package glass

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var le = binary.LittleEndian

// Desk is the connection with the screens.
type Desk struct {
	c                        net.Conn
	lock                     sync.Mutex
	root, visual, colors, gc uint32
	base, mask, next         uint32
	most                     int // bytes in one request
	shape                    byte
	seq                      uint16
	answers                  chan []byte
	dead                     error
	events                   chan Event
	closes                   uint32
	W, H                     int
}

// Pane is one picture on the screens.
type Pane struct {
	d          *Desk
	id         uint32
	x, y, w, h int
	px         []byte
	shown      bool
}

func cookie(number string) (string, []byte) {
	file := os.Getenv("XAUTHORITY")
	if file == "" {
		home, _ := os.UserHomeDir()
		file = home + "/.Xauthority"
	}
	b, _ := os.ReadFile(file)
	host, _ := os.Hostname()
	var name string
	var key []byte
	for len(b) > 2 {
		kind := binary.BigEndian.Uint16(b)
		b = b[2:]
		var f [4]string
		for n := range f {
			if len(b) < 2 || len(b) < 2+int(binary.BigEndian.Uint16(b)) {
				return name, key
			}
			l := int(binary.BigEndian.Uint16(b))
			f[n], b = string(b[2:2+l]), b[2+l:]
		}
		if (f[1] == number || f[1] == "") && (kind == 65535 || kind == 256 && f[0] == host) && f[2] == "MIT-MAGIC-COOKIE-1" {
			name, key = f[2], []byte(f[3])
		}
	}
	return name, key
}

func pad(b []byte) []byte {
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

// Open connects with the screens of DISPLAY.
func Open() (*Desk, error) {
	display := os.Getenv("DISPLAY")
	host, rest, ok := strings.Cut(display, ":")
	number, _, _ := strings.Cut(rest, ".")
	if _, err := strconv.Atoi(number); !ok || err != nil || host != "" && host != "unix" {
		return nil, fmt.Errorf("glass: DISPLAY is %q, there is no X11 or XWayland here", display)
	}
	c, err := net.Dial("unix", "@/tmp/.X11-unix/X"+number)
	if err != nil {
		if c, err = net.Dial("unix", "/tmp/.X11-unix/X"+number); err != nil {
			return nil, fmt.Errorf("glass: %w", err)
		}
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	name, key := cookie(number)
	b := []byte{'l', 0, 11, 0, 0, 0}
	b = le.AppendUint16(b, uint16(len(name)))
	b = le.AppendUint16(b, uint16(len(key)))
	b = append(b, 0, 0)
	b = pad(append(b, name...))
	b = pad(append(b, key...))
	c.Write(b)
	head := make([]byte, 8)
	if _, err := io.ReadFull(c, head); err != nil {
		return nil, err
	}
	s := make([]byte, 4*int(le.Uint16(head[6:])))
	if _, err := io.ReadFull(c, s); err != nil {
		return nil, err
	}
	if head[0] != 1 {
		c.Close()
		return nil, errors.New("glass: the screens refuse this program: " + strings.TrimRight(string(s[:min(int(head[1]), len(s))]), "\x00"))
	}
	d := &Desk{c: c, base: le.Uint32(s[4:]), mask: le.Uint32(s[8:]), answers: make(chan []byte, 8)}
	if err := d.setup(s); err != nil {
		c.Close()
		return nil, err
	}
	d.most = int(le.Uint16(s[18:])) * 4
	c.SetDeadline(time.Time{})
	go d.read()
	d.colors, d.gc = d.id(), 0
	d.send(78, 0, u32s(d.colors, d.root, d.visual)) // CreateColormap
	r, err := d.ask(98, 0, append([]byte{5, 0, 0, 0}, pad([]byte("SHAPE"))...))
	if err != nil || r[8] == 0 {
		c.Close()
		return nil, errors.New("glass: this X11 cannot let clicks through")
	}
	d.shape = r[9]
	return d, nil
}

// setup finds the screen and its 32 bits visual, the one with transparency.
func (d *Desk) setup(s []byte) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("glass: X11 says something strange")
		}
	}()
	at := 32 + (int(le.Uint16(s[16:]))+3)&^3 + 8*int(s[21])
	d.root, d.W, d.H = le.Uint32(s[at:]), int(le.Uint16(s[at+20:])), int(le.Uint16(s[at+22:]))
	depths := int(s[at+39])
	at += 40
	for range depths {
		deep, n := s[at], int(le.Uint16(s[at+2:]))
		at += 8
		for range n {
			if deep == 32 && d.visual == 0 && s[at+4] == 4 && le.Uint32(s[at+8:]) == 0xFF0000 { // TrueColor
				d.visual = le.Uint32(s[at:])
			}
			at += 24
		}
	}
	if d.visual == 0 {
		return errors.New("glass: this X11 has no windows with transparency")
	}
	return nil
}

func u32s(xs ...uint32) (b []byte) {
	for _, x := range xs {
		b = le.AppendUint32(b, x)
	}
	return b
}
func (d *Desk) id() uint32 {
	d.lock.Lock()
	defer d.lock.Unlock()
	d.next++
	return d.base | d.next&d.mask
}

func (d *Desk) read() {
	for {
		b := make([]byte, 32)
		if _, err := io.ReadFull(d.c, b); err != nil {
			d.lock.Lock()
			d.dead = fmt.Errorf("glass: the screens are gone: %w", err)
			if d.events != nil {
				close(d.events)
			}
			d.lock.Unlock()
			close(d.answers)
			return
		}
		if b[0] == 1 {
			more := make([]byte, 4*int(le.Uint32(b[4:])))
			if _, err := io.ReadFull(d.c, more); err == nil {
				d.answers <- append(b, more...)
			}
		} else if b[0] > 1 {
			d.event(b)
		}
	}
}

func (d *Desk) send(op, detail byte, body []byte) error {
	d.lock.Lock()
	defer d.lock.Unlock()
	if d.dead != nil {
		return d.dead
	}
	b := le.AppendUint16([]byte{op, detail}, uint16(1+len(body)/4))
	d.seq++
	d.c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_, err := d.c.Write(append(b, body...))
	return err
}
func (d *Desk) ask(op, detail byte, body []byte) ([]byte, error) {
	if err := d.send(op, detail, body); err != nil {
		return nil, err
	}
	select {
	case r := <-d.answers:
		if r != nil {
			return r, nil
		}
	case <-time.After(3 * time.Second):
	}
	return nil, errors.New("glass: no answer")
}

// Ok gives an error when the connection is gone. It also waits until everything before it is done.
func (d *Desk) Ok() error { _, err := d.ask(43, 0, nil); return err } // GetInputFocus

// Close takes everything away.
func (d *Desk) Close() { d.c.Close() }

// Pane makes a picture that does not show yet.
func (d *Desk) Pane() (*Pane, error) {
	p := &Pane{d: d, id: d.id(), w: 1, h: 1}
	// CreateWindow with BackPixel, BorderPixel, OverrideRedirect and Colormap: no title bar, not in lists, and no program can give it the keyboard
	b := u32s(p.id, d.root)
	for _, x := range []uint16{0, 0, 1, 1, 0, 1} {
		b = le.AppendUint16(b, x)
	}
	if err := d.send(1, 32, append(b, u32s(d.visual, 2|8|0x200|0x2000, 0, 0, 1, d.colors)...)); err != nil {
		return nil, err
	}
	if d.gc == 0 {
		d.gc = d.id()
		d.send(55, 0, u32s(d.gc, p.id, 0)) // CreateGC
	}
	return p, d.send(d.shape, 1, append([]byte{0, 2, 0, 0}, u32s(p.id, 0)...)) // ShapeRectangles for input, without rectangles: clicks fall through
}

// Put gives it another picture: blue, green, red and how much of it (already multiplied), 4 bytes for every point. It keeps px.
func (p *Pane) Put(px []byte, w, h, x, y int) error {
	if len(px) < 4*w*h || w < 1 || h < 1 || w > 32000 || h > 32000 {
		return errors.New("glass: not a picture")
	}
	p.px = px
	if p.x != x || p.y != y || p.w != w || p.h != h {
		p.x, p.y, p.w, p.h = x, y, w, h
		return p.d.send(12, 0, append([]byte(nil), append(u32s(p.id), append([]byte{15, 0, 0, 0}, u32s(uint32(int32(x)), uint32(int32(y)), uint32(w), uint32(h))...)...)...)) // ConfigureWindow
	}
	return nil
}

// Show draws it, alpha is 0 to 1.
func (p *Pane) Show(alpha float64) error { return p.Part(alpha, 0, 0, p.w, p.h) }

// Part draws only a part of it.
func (p *Pane) Part(alpha float64, x, y, w, h int) error {
	if !p.shown {
		p.shown = true
		if err := p.d.send(8, 0, u32s(p.id)); err != nil { // MapWindow
			return err
		}
		x, y, w, h = 0, 0, p.w, p.h
	}
	x, y = max(x, 0), max(y, 0)
	w, h = min(w, p.w-x), min(h, p.h-y)
	if w < 1 || h < 1 {
		return nil
	}
	a := uint32(min(max(alpha, 0), 1)*256 + 0.5)
	rows := max(1, (p.d.most-64)/(4*w))
	for from := y; from < y+h; from += rows {
		n := min(rows, y+h-from)
		b := u32s(p.id, p.d.gc)
		for _, v := range []uint16{uint16(w), uint16(n), uint16(x), uint16(from)} {
			b = le.AppendUint16(b, v)
		}
		b = append(b, 0, 32, 0, 0)
		for r := from; r < from+n; r++ {
			for _, v := range p.px[4*(r*p.w+x) : 4*(r*p.w+x+w)] {
				b = append(b, byte(uint32(v)*a>>8))
			}
		}
		if err := p.d.send(72, 2, b); err != nil { // PutImage
			return err
		}
	}
	return nil
}

// Raise puts it above everything else again.
func (p *Pane) Raise() error {
	return p.d.send(12, 0, append(u32s(p.id), append([]byte{64, 0, 0, 0}, u32s(0)...)...))
}

// Close takes it away.
func (p *Pane) Close() { p.d.send(4, 0, u32s(p.id)) }
