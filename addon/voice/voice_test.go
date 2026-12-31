package voice

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

// What Python's piper-tts 1.9.2 makes of the same texts.
func TestSounds(t *testing.T) {
	if err := start(); err != nil {
		t.Skip(err)
	}
	b, err := os.ReadFile("testdata/sounds.json")
	if err != nil {
		t.Fatal(err)
	}
	var all []struct{ Text, Language, Sounds string }
	if err := json.Unmarshal(b, &all); err != nil || len(all) < 100 {
		t.Fatal(len(all), err)
	}
	for _, c := range all {
		if got := (&Voice{language: c.Language}).Sounds(c.Text); got != c.Sounds {
			t.Errorf("%s %.200q\n  got  %.300q\n  want %.300q", c.Language, c.Text, got, c.Sounds)
		}
		if drift > 0 {
			t.Fatalf("%.200q: not at the same place in the text as espeak-ng", c.Text)
		}
	}
	if _, err := Sounds("none", "a"); err == nil {
		t.Error("a language that is not there")
	}
}

func TestNumbers(t *testing.T) {
	v := Voice{ids: map[string][]int{"^": {1}, "_": {0}, "$": {2}, "a": {14}, "aɪ": {161}, "ɪ": {74}}, clusters: map[string]bool{"aɪ": true}, longest: 2}
	if got := fmt.Sprint(v.numbers(v.split([]rune("aaɪXɪ")))); got != "[1 0 14 0 161 0 74 0 2]" {
		t.Error(got)
	}
	if _, err := Open("testdata/sounds"); err == nil {
		t.Error("this is not a voice")
	}
}
