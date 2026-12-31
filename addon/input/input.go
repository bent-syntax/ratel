// Package input is a mouse and a keyboard for a Linux desktop, whatever that desktop is (X11, KDE, GNOME, Hyprland, Sway): the kernel shows them as real ones, through /dev/uinput.
// The user needs the right to write there; the package of Nova gives it to who sits at the computer.
package input

import (
	"errors"
	"fmt"
	"strings"
)

type event struct {
	kind, code uint16
	value      int32
}

const wide = 65535 // steps of the mouse from one side of all screens to the other

var keys = map[string]uint16{
	"esc": 1, "1": 2, "2": 3, "3": 4, "4": 5, "5": 6, "6": 7, "7": 8, "8": 9, "9": 10, "0": 11, "-": 12, "minus": 12, "=": 13, "plus": 13, "backspace": 14, "tab": 15,
	"q": 16, "w": 17, "e": 18, "r": 19, "t": 20, "y": 21, "u": 22, "i": 23, "o": 24, "p": 25, "[": 26, "]": 27, "enter": 28, "ctrl": 29, "a": 30, "s": 31, "d": 32, "f": 33, "g": 34,
	"h": 35, "j": 36, "k": 37, "l": 38, ";": 39, "'": 40, "`": 41, "shift": 42, "\\": 43, "z": 44, "x": 45, "c": 46, "v": 47, "b": 48, "n": 49, "m": 50, ",": 51, ".": 52, "/": 53,
	"alt": 56, "space": 57, "capslock": 58, "f1": 59, "f2": 60, "f3": 61, "f4": 62, "f5": 63, "f6": 64, "f7": 65, "f8": 66, "f9": 67, "f10": 68, "f11": 87, "f12": 88,
	"home": 102, "up": 103, "pageup": 104, "left": 105, "right": 106, "end": 107, "down": 108, "pagedown": 109, "insert": 110, "delete": 111, "mute": 113, "volumedown": 114, "volumeup": 115,
	"pause": 119, "win": 125, "menu": 127, "next": 163, "playpause": 164, "previous": 165, "stop": 166, "printscreen": 99,
}

// Where letters are on keyboards that are not QWERTY: the key of a letter is the one that has this name in keys.
var moved = map[string]map[string]string{
	"azerty": {"a": "q", "q": "a", "z": "w", "w": "z", "m": ";", ",": "m", ";": ",", "1": "1", "/": ".", "-": "=", "=": "/"},
	"qwertz": {"y": "z", "z": "y", "-": "/"},
}

// Layout gives the kind of keyboard for a layout of X11, such as "be".
func Layout(xkb string) string {
	switch x, _, _ := strings.Cut(strings.TrimSpace(xkb), ","); x {
	case "be", "fr":
		return "azerty"
	case "de", "at", "ch", "cz", "hu", "pl(qwertz)", "si", "hr":
		return "qwertz"
	}
	return "qwerty"
}

func codes(combo []string, layout string) ([]uint16, error) {
	var out []uint16
	for _, k := range combo {
		if m := moved[layout][k]; m != "" {
			k = m
		}
		c := keys[k]
		if c == 0 {
			return nil, fmt.Errorf("input: there is no key %q", k)
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, errors.New("input: no keys")
	}
	return out, nil
}

// Press presses keys together, such as ["ctrl", "s"].
func Press(combo []string, layout string) error {
	cs, err := codes(combo, layout)
	if err != nil {
		return err
	}
	var evs []event
	for _, c := range cs {
		evs = append(evs, event{1, c, 1}, event{})
	}
	for n := range cs {
		evs = append(evs, event{1, cs[len(cs)-1-n], 0}, event{})
	}
	return send(false, evs)
}

// Move puts the mouse at a part of all screens together: 0, 0 is the corner left above and 1, 1 the one right below.
func Move(x, y float64) error {
	at := func(f float64) int32 { return int32(min(max(f, 0), 1)*wide + 0.5) }
	// a step aside first: a place where the mouse already was is no event
	return send(true, []event{{3, 0, at(x) ^ 1}, {3, 1, at(y)}, {}, {3, 0, at(x)}, {3, 1, at(y)}, {}})
}

// Click presses a button of the mouse, times times.
func Click(right bool, times int) error {
	b := uint16(0x110)
	if right {
		b++
	}
	var evs []event
	for range times {
		evs = append(evs, event{1, b, 1}, event{}, event{1, b, 0}, event{})
	}
	return send(true, evs)
}

// Scroll turns the wheel: steps up (or down when below 0), or to the right.
func Scroll(steps int, sideways bool) error {
	axis, one := uint16(8), int32(1)
	if sideways {
		axis = 6
	}
	if steps < 0 {
		steps, one = -steps, -1
	}
	var evs []event
	for range min(steps, 100) {
		evs = append(evs, event{2, axis, one}, event{})
	}
	return send(true, evs)
}
