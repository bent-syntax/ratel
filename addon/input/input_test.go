package input

import (
	"reflect"
	"testing"
)

func TestCodes(t *testing.T) {
	for _, c := range []struct {
		combo  []string
		layout string
		want   []uint16
	}{{[]string{"ctrl", "a"}, "be", []uint16{29, 16}}, {[]string{"ctrl", "a"}, "us", []uint16{29, 30}}, {[]string{"z"}, "de,us", []uint16{21}}, {[]string{"m"}, "fr", []uint16{39}}, {[]string{"ctrl", "v"}, "be", []uint16{29, 47}}} {
		if got, err := codes(c.combo, Layout(c.layout)); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Error(c, got, err)
		}
	}
	for _, c := range [][]string{{}, {"ctrl", "é"}} {
		if _, err := codes(c, "qwerty"); err == nil {
			t.Error(c, "is taken")
		}
	}
}
