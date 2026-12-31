// Package json is for JSON whose shape the program does not know beforehand. For a known shape, from_json into a struct is easier.
package json

import (
	"bytes"
	stdjson "encoding/json"
	"slices"
	"strings"
)

// Value is a piece of JSON. Asking for something that is not there gives an empty Value, never a crash: v.at("a").at("b").str() is "" then.
type Value struct{ v any }

// Parse reads JSON.
func Parse(text string) (*Value, error) {
	d := stdjson.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if d.More() {
		return nil, &stdjson.SyntaxError{Offset: d.InputOffset()}
	}
	return &Value{v}, nil
}

// Object makes {}, List makes [], Of makes a Value of a text, number, bool, list, map, struct or nil.
func Object() *Value { return &Value{map[string]any{}} }
func List() *Value   { return &Value{[]any{}} }
func Of(x any) *Value {
	if v, ok := x.(*Value); ok {
		return v
	}
	switch x.(type) {
	case nil, string, bool:
		return &Value{x}
	}
	b, err := encode(x)
	if err != nil {
		panic(err)
	}
	v, err := Parse(b)
	if err != nil {
		panic(err)
	}
	return v
}

func encode(x any) (string, error) {
	var b bytes.Buffer
	e := stdjson.NewEncoder(&b)
	e.SetEscapeHTML(false)
	err := e.Encode(x)
	return strings.TrimSuffix(b.String(), "\n"), err
}

// At gives a part: At("name") of an object, At(0) of a list; a negative number counts from the end.
func (j *Value) At(key any) *Value {
	if j != nil {
		switch k := key.(type) {
		case string:
			if m, ok := j.v.(map[string]any); ok {
				return &Value{m[k]}
			}
		case int:
			if l, ok := j.v.([]any); ok {
				if k < 0 {
					k += len(l)
				}
				if k >= 0 && k < len(l) {
					return &Value{l[k]}
				}
			}
		}
	}
	return &Value{}
}

// Has says if an object has the key, also when null is behind it.
func (j *Value) Has(key string) bool {
	if j == nil {
		return false
	}
	m, _ := j.v.(map[string]any)
	_, ok := m[key]
	return ok
}

// Set changes an object. What is not an object stays as it is.
func (j *Value) Set(key string, x any) *Value {
	if m, ok := j.v.(map[string]any); ok {
		m[key] = Of(x).v
	}
	return j
}

// Add puts something at the end of a list.
func (j *Value) Add(x any) *Value {
	if l, ok := j.v.([]any); ok {
		j.v = append(l, Of(x).v)
	}
	return j
}

// Kind is "object", "list", "str", "number", "bool" or "null".
func (j *Value) Kind() string {
	if j != nil {
		switch j.v.(type) {
		case map[string]any:
			return "object"
		case []any:
			return "list"
		case string:
			return "str"
		case stdjson.Number:
			return "number"
		case bool:
			return "bool"
		}
	}
	return "null"
}

// Str gives a text, or "" when it is something else.
func (j *Value) Str() string {
	if j == nil {
		return ""
	}
	s, _ := j.v.(string)
	return s
}

// Float gives a number, or 0.
func (j *Value) Float() float64 {
	if j == nil {
		return 0
	}
	n, _ := j.v.(stdjson.Number)
	f, _ := n.Float64()
	return f
}

// Int gives a whole number, or 0; 2.7 becomes 2.
func (j *Value) Int() int {
	if j == nil {
		return 0
	}
	n, _ := j.v.(stdjson.Number)
	if i, err := n.Int64(); err == nil {
		return int(i)
	}
	return int(j.Float())
}

// Bool gives true only for true.
func (j *Value) Bool() bool {
	if j == nil {
		return false
	}
	b, _ := j.v.(bool)
	return b
}

// Items gives the parts of a list.
func (j *Value) Items() []*Value {
	out := []*Value{}
	if j != nil {
		l, _ := j.v.([]any)
		for _, x := range l {
			out = append(out, &Value{x})
		}
	}
	return out
}

// Keys gives the keys of an object, sorted.
func (j *Value) Keys() []string {
	out := []string{}
	if j != nil {
		m, _ := j.v.(map[string]any)
		for k := range m {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// Text writes it as JSON on one line, with sorted keys.
func (j *Value) Text() string {
	if j == nil {
		return "null"
	}
	s, err := encode(j.v)
	if err != nil {
		panic(err)
	}
	return s
}

// String is for print.
func (j *Value) String() string { return j.Text() }
