package ffmpeg

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// This test program is ffmpeg too, with a camera that only works at its own size, one that is in use, and one that stops.
func TestMain(m *testing.M) {
	if os.Getenv("RATEL_FAKE") == "" {
		os.Exit(m.Run())
	}
	words := strings.Join(os.Args, " ")
	switch {
	case strings.Contains(words, "-sources"):
		fmt.Println("Auto-detected sources for x:\n  /dev/video3 [Fine] (video)\n  /dev/video1 [Busy: \"it\" [2]] (video)\n  /dev/video2 [Fine] (video)")
	case strings.Contains(words, "video1"):
		fmt.Fprintln(os.Stderr, "[x @ 1] [error] Device or resource busy")
		os.Exit(1)
	case strings.Contains(words, "-video_size"):
		fmt.Fprintln(os.Stderr, "[x @ 1] [error] Could not set video options")
		os.Exit(1)
	default:
		for i := range 100 {
			fmt.Println(i)
			time.Sleep(10 * time.Millisecond)
		}
	}
	os.Exit(0)
}

func TestDevice(t *testing.T) {
	me, _ := os.Executable()
	b, err := os.ReadFile(me)
	name := filepath.Join(t.TempDir(), "ffmpeg")
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err != nil || os.WriteFile(name, b, 0o755) != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(name))
	t.Setenv("RATEL_FAKE", "1")
	open := func(what string) (*Stream[string], error) {
		return Open("video", what, 1, func(r *bufio.Reader) (string, error) { return r.ReadString('\n') })
	}
	if _, err := open("busy"); err == nil || !strings.Contains(err.Error(), "another program") {
		t.Error(err)
	}
	s, err := open("fine")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	if x, err := s.Next(); err != nil || len(strings.TrimSpace(x)) != 2 { // not one of the first ten
		t.Error(x, err)
	}
	for err == nil {
		_, err = s.Next()
	}
	if err.Error() != "Fine stopped" {
		t.Error(err)
	}
}

func TestParse(t *testing.T) {
	for _, c := range []struct{ system, kind, text, want, first string }{
		{"dshow", "video", "Auto-detected sources for dshow:\r\n  @device_pnp_\\\\?\\usb#a\\global [Cam [x] (y)] (video)\r\n  @device_cm_{1}\\wave_{2} [Mic: \"a\"] (audio)\r\n  @device_sw_{3} [Both] (video, audio)\r\n", "Cam [x] (y)|Both", "@device_pnp_\\\\?\\usb#a\\global"},
		{"v4l2", "video", "Auto-detected sources for v4l2:\n  /dev/video1 [Cam: Cam]\n  /dev/video0 [Cam: Cam]\n", "Cam: Cam|Cam: Cam (/dev/video1)", "/dev/video0"},
		{"pulse", "audio", "Auto-detected sources for pulse:\n  out.monitor [Monitor of Out] (audio)\n* in.analog [Built-in] (audio)\n", "Built-in|Monitor of Out", "in.analog"},
		{"alsa", "audio", "Auto-detected sources for alsa:\n  null [Discard all samples] (none)\n  hw:CARD=PCH,DEV=0 [HDA Intel\nDirect hardware] (audio)\n  default [Default Device] (audio)\n", "Default Device|HDA Intel Direct hardware", "default"},
		{"pulse", "audio", "Auto-detected sources for pulse:\nCannot list sources: not there\n", "", ""},
	} {
		all := parse(c.text, c.system, c.kind)
		if got := strings.Join(names(all), "|"); got != c.want || got != "" && all[0].id != c.first {
			t.Error(c.system, got, all)
		}
	}
	two := parse("  a [Camera 2] (video)\n  b [Camera] (video)\n", "dshow", "video")
	for what, id := range map[string]string{"": "a", "camera": "b", "era 2": "a", "b": "b"} {
		if d, err := pick(two, "video", what); err != nil || d.id != id || !slices.Contains(d.ways[1], "video="+id) {
			t.Error(what, d, err)
		}
	}
	for _, what := range []string{"", "x.mp4"} {
		if _, err := pick(nil, "video", what); err == nil || !strings.Contains(err.Error(), what) {
			t.Error(what, err)
		}
	}
}
