package bus

import (
	"bytes"
	"encoding/binary"
	"os"
	"reflect"
	"testing"
)

func TestBytes(t *testing.T) {
	kinds := "ybnqiuxtdsogv(si)a{sv}ayasaa{sv}a(yv)"
	in := []any{7, true, -2, 65535, -5, 6, -1 << 40, 1 << 40, 1.5, "één", "/a/b", "a{sv}", Variant{"(ub)", []any{3, false}}, []any{"x", 9},
		[]Pair{{"k", Variant{"i", 1}}, {"l", Variant{"as", []any{"p", "q"}}}}, []byte{1, 2, 3}, []any{"a", ""}, []any{[]Pair{{"z", Variant{"d", 0.5}}}}, []any{[]any{1, Variant{"s", "v"}}}}
	w := &writer{}
	if err := w.all(kinds, in); err != nil {
		t.Fatal(err)
	}
	r := &reader{b: w.b, order: binary.LittleEndian}
	for i, k := 0, kinds; k != ""; i++ {
		one, rest, err := split(k)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.one(one, 0); r.err != nil || !reflect.DeepEqual(got, in[i]) {
			t.Errorf("%s: %#v is not %#v (%v)", one, got, in[i], r.err)
		}
		k = rest
	}
	if r.at != len(w.b) {
		t.Error("not everything was read")
	}
}

func TestWrong(t *testing.T) {
	for _, c := range []struct {
		k string
		v []any
	}{{"s", []any{1}}, {"i", []any{"x"}}, {"si", []any{"x"}}, {"s", []any{"x", "y"}}, {"z", []any{1}}, {"(s", []any{[]any{"x"}}}, {"v", []any{[]any{}}}, {"b", []any{1.5}}, {"s", []any{"a\x00b"}}} {
		if (&writer{}).all(c.k, c.v) == nil {
			t.Errorf("%s took %v", c.k, c.v)
		}
	}
	w := &writer{}
	w.all("sa{sv}", []any{"hello", []Pair{{"k", Variant{"s", "v"}}}})
	for n := range w.b { // cut off anywhere: an error, never a crash
		r := &reader{b: w.b[:n], order: binary.LittleEndian}
		r.one("s", 0)
		r.one("a{sv}", 0)
		if r.err == nil {
			t.Error("cut off at", n, "and no error")
		}
	}
	if _, err := receive(bytes.NewReader(bytes.Repeat([]byte{255}, 64))); err == nil {
		t.Error("nonsense is a message")
	}
}

func TestReal(t *testing.T) {
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
		t.Skip("no bus here")
	}
	a, err := Session()
	if err != nil {
		t.Fatal(err)
	}
	b, err := Session()
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if err := a.Own("app.ratel.Test"); err != nil {
		t.Fatal(err)
	}
	a.Serve("/x", func(m *Message) (string, []any, error) {
		if m.Name != "Twice" {
			return "", nil, &Error{"app.ratel.No", "no"}
		}
		return "sv", []any{m.Values[0].(string) + m.Values[0].(string), Variant{"i", 4}}, nil
	})
	v, err := b.Call("app.ratel.Test", "/x", "app.ratel.T.Twice", "s", "ab")
	if err != nil || v.At(0).Str() != "abab" || v.At(1).Int() != 4 {
		t.Error(v, err)
	}
	if _, err := b.Call("app.ratel.Test", "/x", "app.ratel.T.Other", ""); err == nil || !bytes.Contains([]byte(err.Error()), []byte("app.ratel.No")) {
		t.Error("a refusal is", err)
	}
	got := make(chan string, 9)
	if err := b.Hear("type='signal',interface='app.ratel.T'", func(m *Message) {
		if m.Name == "Ping" {
			got <- m.Body().At(0).Str()
		}
	}); err != nil {
		t.Fatal(err)
	}
	a.Tell("/x", "app.ratel.T.Ping", "s", "hi")
	if s := <-got; s != "hi" {
		t.Error(s)
	}
	b.Close()
	if _, err := b.Call("app.ratel.Test", "/x", "app.ratel.T.Twice", "s", "x"); err == nil {
		t.Error("a closed bus still answers")
	}
}
