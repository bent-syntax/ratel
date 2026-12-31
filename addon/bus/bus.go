// Package bus talks to the other programs of a Linux desktop over D-Bus: call what they offer, hear their signals, and offer something yourself.
// Windows has no such bus: there Open gives an error.
package bus

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"ratel.app/addon/json"
)

// Variant is a value that says itself which kind it is, such as Variant{"s", "text"}.
type Variant struct {
	Kind  string
	Value any
}

// Pair is one entry of a dictionary; a dictionary is a list of them.
type Pair struct{ Key, Value any }

// Error is the answer of a program that refuses a call.
type Error struct{ Name, Text string }

func (e *Error) Error() string { return e.Name + ": " + e.Text }

// Message is a call or a signal that came in.
type Message struct {
	kind                                        byte
	serial, reply                               uint32
	Path, Interface, Name, Sender, wrong, kinds string
	Values                                      []any
}

// Body gives the values as one list.
func (m *Message) Body() *json.Value { return json.Of(Plain(m.Values)) }

// Bus is an open connection.
type Bus struct {
	c      net.Conn
	Name   string // of this program on the bus
	lock   sync.Mutex
	serial uint32
	wait   map[uint32]chan *Message
	heard  []func(*Message)
	serve  map[string]func(*Message) (string, []any, error)
	dead   error
}

// Session opens the bus of the user, System the one of the computer.
func Session() (*Bus, error) {
	a := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if a == "" {
		a = "unix:path=/run/user/" + strconv.Itoa(os.Getuid()) + "/bus"
	}
	return Open(a)
}
func System() (*Bus, error) { return Open("unix:path=/run/dbus/system_bus_socket") }

// Open opens the bus at an address of D-Bus.
func Open(address string) (*Bus, error) {
	if os.Getuid() < 0 {
		return nil, errors.New("the addon bus only works on Linux; ask os_name() first")
	}
	last := errors.New("bus: no address that works in " + address)
	for _, a := range strings.Split(address, ";") {
		kind, rest, _ := strings.Cut(a, ":")
		if kind != "unix" {
			continue
		}
		for _, p := range strings.Split(rest, ",") {
			k, v, _ := strings.Cut(p, "=")
			if v = unescape(v); k == "abstract" {
				v = "@" + v
			} else if k != "path" {
				continue
			}
			c, err := net.Dial("unix", v)
			if err == nil {
				var b *Bus
				if b, err = start(c); err == nil {
					return b, nil
				}
				c.Close()
			}
			last = err
		}
	}
	return nil, last
}

func unescape(s string) string {
	for i := 0; i+2 < len(s); i++ {
		if s[i] == '%' {
			if b, err := hex.DecodeString(s[i+1 : i+3]); err == nil {
				s = s[:i] + string(b) + s[i+3:]
			}
		}
	}
	return s
}

func start(c net.Conn) (*Bus, error) {
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, "\x00AUTH EXTERNAL "+hex.EncodeToString([]byte(strconv.Itoa(os.Getuid())))+"\r\n"); err != nil {
		return nil, err
	}
	r := bufio.NewReader(c)
	if l, err := r.ReadString('\n'); err != nil {
		return nil, err
	} else if !strings.HasPrefix(l, "OK ") {
		return nil, errors.New("bus: refused: " + strings.TrimSpace(l))
	}
	if _, err := io.WriteString(c, "BEGIN\r\n"); err != nil {
		return nil, err
	}
	c.SetDeadline(time.Time{})
	b := &Bus{c: c, wait: map[uint32]chan *Message{}, serve: map[string]func(*Message) (string, []any, error){}}
	go b.read(r)
	v, err := b.Ask("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.Hello", "")
	if err != nil {
		return nil, err
	}
	b.Name, _ = v[0].(string)
	return b, nil
}

func (b *Bus) read(r *bufio.Reader) {
	var err error
	for err == nil {
		var m *Message
		if m, err = receive(r); err != nil {
			break
		}
		switch m.kind {
		case 2, 3:
			b.lock.Lock()
			c := b.wait[m.reply]
			delete(b.wait, m.reply)
			b.lock.Unlock()
			if c != nil {
				c <- m
			}
		case 1:
			go b.answer(m) // it may call others itself
		case 4:
			b.lock.Lock()
			fs := b.heard
			b.lock.Unlock()
			for _, f := range fs {
				f(m)
			}
		}
	}
	b.lock.Lock()
	b.dead = fmt.Errorf("bus: the connection is gone: %w", err)
	for _, c := range b.wait {
		close(c)
	}
	b.wait = map[uint32]chan *Message{}
	b.lock.Unlock()
	b.c.Close()
}

func (b *Bus) send(kind byte, flags byte, reply uint32, fields []Pair, kinds string, args []any, back chan *Message) (uint32, error) {
	body := &writer{}
	if err := body.all(kinds, args); err != nil {
		return 0, err
	}
	if kinds != "" {
		fields = append(fields, Pair{8, Variant{"g", kinds}})
	}
	if reply != 0 {
		fields = append(fields, Pair{5, Variant{"u", int(reply)}})
	}
	b.lock.Lock()
	defer b.lock.Unlock()
	if b.dead != nil {
		return 0, b.dead
	}
	b.serial++
	head := &writer{b: []byte{'l', kind, flags, 1}}
	head.u32(uint32(len(body.b)))
	head.u32(b.serial)
	list := []any{}
	for _, f := range fields {
		list = append(list, []any{f.Key, f.Value})
	}
	if err := head.one("a(yv)", list); err != nil {
		return 0, err
	}
	head.pad(8)
	if back != nil {
		b.wait[b.serial] = back
	}
	b.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := b.c.Write(append(head.b, body.b...))
	return b.serial, err
}

// Ask calls method (interface.name) of the program to, and gives the values of the answer. kinds are the types of args in the letters of D-Bus.
func (b *Bus) Ask(to, path, method, kinds string, args ...any) ([]any, error) {
	return b.Wait(5, to, path, method, kinds, args...)
}

// Wait is Ask with another limit in seconds.
func (b *Bus) Wait(seconds float64, to, path, method, kinds string, args ...any) ([]any, error) {
	at := strings.LastIndex(method, ".")
	if at < 0 {
		return nil, errors.New("bus: a method is interface.name, not " + method)
	}
	back := make(chan *Message, 1)
	n, err := b.send(1, 0, 0, []Pair{{1, Variant{"o", path}}, {2, Variant{"s", method[:at]}}, {3, Variant{"s", method[at+1:]}}, {6, Variant{"s", to}}}, kinds, args, back)
	if err != nil {
		return nil, err
	}
	t := time.NewTimer(time.Duration(seconds * float64(time.Second)))
	defer t.Stop()
	select {
	case m := <-back:
		if m == nil {
			return nil, errors.New("bus: the connection is gone")
		}
		if m.kind == 3 {
			e := &Error{Name: m.wrong}
			if len(m.Values) > 0 {
				e.Text = fmt.Sprint(m.Values[0])
			}
			return nil, e
		}
		return m.Values, nil
	case <-t.C:
		b.lock.Lock()
		delete(b.wait, n)
		b.lock.Unlock()
		return nil, errors.New("bus: " + to + " does not answer")
	}
}

// Call is Ask with the answer as one list for Ratel.
func (b *Bus) Call(to, path, method, kinds string, args ...any) (*json.Value, error) {
	v, err := b.Ask(to, path, method, kinds, args...)
	if err != nil {
		return nil, err
	}
	return json.Of(Plain(v)), nil
}

// Get reads a property.
func (b *Bus) Get(to, path, of, name string) (*json.Value, error) {
	v, err := b.Call(to, path, "org.freedesktop.DBus.Properties.Get", "ss", of, name)
	if err != nil {
		return nil, err
	}
	return v.At(0), nil
}

// Has tells whether a program with that name is on the bus.
func (b *Bus) Has(name string) bool {
	v, err := b.Ask("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.NameHasOwner", "s", name)
	return err == nil && len(v) == 1 && v[0] == true
}

// Own takes a name on the bus, so that others can find this program.
func (b *Bus) Own(name string) error {
	v, err := b.Ask("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.RequestName", "su", name, 4) // 4: do not wait for it
	if err == nil && v[0] != 1 && v[0] != 4 {
		err = errors.New("bus: another program has the name " + name)
	}
	return err
}

// Hear gives every signal that fits the rule of D-Bus to f, such as "type='signal',member='NameOwnerChanged'". f gets the signals of the other rules too.
func (b *Bus) Hear(rule string, f func(m *Message)) error {
	if f != nil {
		b.lock.Lock()
		b.heard = append(b.heard[:len(b.heard):len(b.heard)], f)
		b.lock.Unlock()
	}
	_, err := b.Ask("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.AddMatch", "s", rule)
	return err
}

// Tell sends a signal.
func (b *Bus) Tell(path, signal, kinds string, args ...any) error {
	at := strings.LastIndex(signal, ".")
	_, err := b.send(4, 1, 0, []Pair{{1, Variant{"o", path}}, {2, Variant{"s", signal[:max(at, 0)]}}, {3, Variant{"s", signal[at+1:]}}}, kinds, args, nil)
	return err
}

// Serve answers calls to path. f gives the types of the answer and the values.
func (b *Bus) Serve(path string, f func(m *Message) (string, []any, error)) {
	b.lock.Lock()
	b.serve[path] = f
	b.lock.Unlock()
}

func (b *Bus) answer(m *Message) {
	b.lock.Lock()
	f := b.serve[m.Path]
	b.lock.Unlock()
	kinds, out, err := "", []any(nil), error(&Error{"org.freedesktop.DBus.Error.UnknownObject", "nothing here"})
	if m.Interface == "org.freedesktop.DBus.Peer" {
		err = nil
	} else if f != nil {
		kinds, out, err = f(m)
	}
	to := []Pair{{6, Variant{"s", m.Sender}}}
	if err != nil {
		name := "org.freedesktop.DBus.Error.Failed"
		var e *Error
		if errors.As(err, &e) {
			name = e.Name
		}
		b.send(3, 1, m.serial, append(to, Pair{4, Variant{"s", name}}), "s", []any{err.Error()}, nil)
		return
	}
	if _, err := b.send(2, 1, m.serial, to, kinds, out, nil); err != nil {
		b.send(3, 1, m.serial, append(to, Pair{4, Variant{"s", "org.freedesktop.DBus.Error.Failed"}}), "s", []any{err.Error()}, nil)
	}
}

// Close ends the connection.
func (b *Bus) Close() { b.c.Close() }

// Plain makes simple values of what came in: a variant is its value, and a dictionary with names is an object.
func Plain(x any) any {
	switch v := x.(type) {
	case Variant:
		return Plain(v.Value)
	case []byte:
		out := make([]any, len(v))
		for i, b := range v {
			out[i] = float64(b)
		}
		return out
	case int:
		return float64(v)
	case []Pair:
		out := map[string]any{}
		for _, p := range v {
			out[fmt.Sprint(Plain(p.Key))] = Plain(p.Value)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = Plain(e)
		}
		return out
	}
	return x
}

// ---------- the bytes ----------

const most = 128 << 20 // D-Bus itself allows no more

func receive(r io.Reader) (*Message, error) {
	head := make([]byte, 16)
	if _, err := io.ReadFull(r, head); err != nil {
		return nil, err
	}
	var order binary.ByteOrder = binary.LittleEndian
	if head[0] == 'B' {
		order = binary.BigEndian
	}
	size, fields := int(order.Uint32(head[4:])), int(order.Uint32(head[12:]))
	if size > most || fields > most {
		return nil, errors.New("bus: a message that is too long")
	}
	rest := make([]byte, (fields+7)&^7+size)
	if _, err := io.ReadFull(r, rest); err != nil {
		return nil, err
	}
	d := &reader{b: append(head, rest...), order: order, at: 12}
	m := &Message{kind: head[1], serial: order.Uint32(head[8:])}
	for _, f := range d.one("a(yv)", 0).([]any) {
		p := f.([]any)
		v := p[1].(Variant).Value
		s, _ := v.(string)
		switch p[0] {
		case 1:
			m.Path = s
		case 2:
			m.Interface = s
		case 3:
			m.Name = s
		case 4:
			m.wrong = s
		case 5:
			n, _ := v.(int)
			m.reply = uint32(n)
		case 7:
			m.Sender = s
		case 8:
			m.kinds = s
		}
	}
	if d.err != nil {
		return nil, d.err
	}
	d = &reader{b: rest[len(rest)-size:], order: order}
	for k := m.kinds; k != "" && d.err == nil; {
		one, next, err := split(k)
		if err != nil {
			return nil, err
		}
		m.Values = append(m.Values, d.one(one, 0))
		k = next
	}
	return m, d.err
}

// split takes the first whole type off a list of types.
func split(k string) (one, rest string, err error) {
	wrong := errors.New("bus: wrong types: " + k)
	if k == "" {
		return "", "", wrong
	}
	switch k[0] {
	case 'a':
		o, r, err := split(k[1:])
		return "a" + o, r, err
	case '(', '{':
		deep := 0
		for i := range len(k) {
			switch k[i] {
			case '(', '{':
				deep++
			case ')', '}':
				if deep--; deep == 0 {
					return k[:i+1], k[i+1:], nil
				}
			}
		}
		return "", "", wrong
	}
	if !strings.Contains("ybnqiuxtdsogvh", k[:1]) {
		return "", "", wrong
	}
	return k[:1], k[1:], nil
}

func wide(k byte) int {
	switch k {
	case 'n', 'q':
		return 2
	case 'b', 'i', 'u', 's', 'o', 'a', 'h':
		return 4
	case 'x', 't', 'd', '(', '{':
		return 8
	}
	return 1
}

type reader struct {
	b     []byte
	at    int
	order binary.ByteOrder
	err   error
}

func (r *reader) take(n int) []byte {
	if r.err == nil && (n < 0 || r.at+n > len(r.b)) {
		r.err = errors.New("bus: a message that is cut off")
	}
	if r.err != nil {
		return make([]byte, 8)
	}
	r.at += n
	return r.b[r.at-n : r.at]
}
func (r *reader) pad(n int) { r.take((n - r.at%n) % n) }
func (r *reader) text(n int) string {
	s := r.take(n)
	r.take(1)
	if r.err != nil {
		return ""
	}
	return string(s)
}

func (r *reader) one(k string, deep int) any {
	if deep > 64 {
		r.err = errors.New("bus: a message that is too deep")
	}
	if r.err != nil {
		if k[0] == 'a' && k != "ay" && k[1] != '{' {
			return []any{}
		}
		return nil
	}
	r.pad(wide(k[0]))
	switch k[0] {
	case 'y':
		return int(r.take(1)[0])
	case 'b':
		return r.order.Uint32(r.take(4)) != 0
	case 'n':
		return int(int16(r.order.Uint16(r.take(2))))
	case 'q':
		return int(r.order.Uint16(r.take(2)))
	case 'i':
		return int(int32(r.order.Uint32(r.take(4))))
	case 'u', 'h':
		return int(r.order.Uint32(r.take(4)))
	case 'x', 't':
		return int(r.order.Uint64(r.take(8)))
	case 'd':
		return math.Float64frombits(r.order.Uint64(r.take(8)))
	case 's', 'o':
		return r.text(int(r.order.Uint32(r.take(4))))
	case 'g':
		return r.text(int(r.take(1)[0]))
	case 'v':
		kind := r.text(int(r.take(1)[0]))
		one, rest, err := split(kind)
		if err != nil || rest != "" {
			r.err = errors.New("bus: wrong types: " + kind)
			return Variant{}
		}
		return Variant{one, r.one(one, deep+1)}
	case '(':
		out := []any{}
		for in := k[1 : len(k)-1]; in != ""; {
			one, rest, err := split(in)
			if err != nil {
				r.err = err
				break
			}
			out = append(out, r.one(one, deep+1))
			in = rest
		}
		return out
	}
	n := int(r.order.Uint32(r.take(4)))
	r.pad(wide(k[1]))
	end := r.at + n
	if k == "ay" {
		return append([]byte{}, r.take(n)...)
	}
	if end > len(r.b) {
		r.err = errors.New("bus: a message that is cut off")
	}
	if k[1] == '{' {
		key, value, err := split(k[2 : len(k)-1])
		if err != nil {
			r.err = err
		}
		out := []Pair{}
		for r.err == nil && r.at < end {
			r.pad(8)
			a := r.one(key, deep+1)
			out = append(out, Pair{a, r.one(value, deep+1)})
		}
		return out
	}
	out := []any{}
	for r.err == nil && r.at < end {
		out = append(out, r.one(k[1:], deep+1))
	}
	return out
}

type writer struct{ b []byte }

func (w *writer) pad(n int) {
	for len(w.b)%n != 0 {
		w.b = append(w.b, 0)
	}
}
func (w *writer) u32(n uint32) { w.pad(4); w.b = binary.LittleEndian.AppendUint32(w.b, n) }
func (w *writer) all(kinds string, args []any) error {
	for _, a := range args {
		one, rest, err := split(kinds)
		if err != nil {
			return fmt.Errorf("bus: more values than types: %w", err)
		}
		if err := w.one(one, a); err != nil {
			return err
		}
		kinds = rest
	}
	if kinds != "" {
		return errors.New("bus: no value for " + kinds)
	}
	return nil
}

func (w *writer) one(k string, x any) error {
	wrong := fmt.Errorf("bus: %T does not fit the type %s", x, k)
	w.pad(wide(k[0]))
	n, whole := 0, true
	switch v := x.(type) {
	case int:
		n = v
	case byte:
		n = int(v)
	case int32:
		n = int(v)
	case uint32:
		n = int(v)
	case bool:
		if whole = k == "b"; v {
			n = 1
		}
	default:
		whole = false
	}
	s, text := x.(string)
	switch k[0] {
	case 'y', 'b', 'n', 'q', 'i', 'u', 'h', 'x', 't':
		if !whole {
			return wrong
		}
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], uint64(n))
		w.b = append(w.b, b[:wide(k[0])]...)
	case 'd':
		f, ok := x.(float64)
		if !ok && !whole {
			return wrong
		} else if !ok {
			f = float64(n)
		}
		w.b = binary.LittleEndian.AppendUint64(w.b, math.Float64bits(f))
	case 's', 'o':
		if !text || strings.ContainsRune(s, 0) {
			return wrong
		}
		w.u32(uint32(len(s)))
		w.b = append(append(w.b, s...), 0)
	case 'g':
		if !text || len(s) > 255 {
			return wrong
		}
		w.b = append(append(append(w.b, byte(len(s))), s...), 0)
	case 'v':
		v, ok := x.(Variant)
		if !ok {
			switch x.(type) { // a plain value says enough
			case string:
				v = Variant{"s", x}
			case bool:
				v = Variant{"b", x}
			case int:
				v = Variant{"i", x}
			case float64:
				v = Variant{"d", x}
			default:
				return wrong
			}
		}
		if one, rest, err := split(v.Kind); err != nil || rest != "" || one == "" {
			return fmt.Errorf("bus: a variant of the type %q", v.Kind)
		}
		w.one("g", v.Kind)
		return w.one(v.Kind, v.Value)
	case '(':
		v, ok := x.([]any)
		if !ok {
			return wrong
		}
		return w.all(k[1:len(k)-1], v)
	case 'a':
		w.u32(0)
		size := len(w.b)
		w.pad(wide(k[1]))
		from := len(w.b)
		switch v := x.(type) {
		case []byte:
			if k != "ay" {
				return wrong
			}
			w.b = append(w.b, v...)
		case []string:
			for _, e := range v {
				if err := w.one(k[1:], e); err != nil {
					return err
				}
			}
		case []Pair:
			if k[1] != '{' {
				return wrong
			}
			for _, p := range v {
				w.pad(8)
				if err := w.all(k[2:len(k)-1], []any{p.Key, p.Value}); err != nil {
					return err
				}
			}
		case []any:
			if k[1] == '{' && len(v) > 0 {
				return wrong
			}
			for _, e := range v {
				if err := w.one(k[1:], e); err != nil {
					return err
				}
			}
		case nil:
		default:
			return wrong
		}
		binary.LittleEndian.PutUint32(w.b[size-4:], uint32(len(w.b)-from))
	}
	return nil
}

// Take gives f the text of every call to that path that brings one, and answers it with nothing.
func (b *Bus) Take(path string, f func(text string)) {
	b.Serve(path, func(m *Message) (string, []any, error) {
		if len(m.Values) > 0 {
			if s, ok := m.Values[0].(string); ok {
				f(s)
			}
		}
		return "", nil, nil
	})
}
