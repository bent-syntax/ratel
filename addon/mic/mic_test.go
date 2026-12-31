package mic

import (
	"math"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// tone is a second of 440 Hz.
func tone(seconds float64) []float32 {
	x := make([]float32, int(16000*seconds))
	for i := range x {
		x[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/16000))
	}
	return x
}

func TestLoud(t *testing.T) {
	nan := float32(math.NaN())
	for _, c := range []struct {
		x    []float32
		want float64
	}{{nil, -100}, {make([]float32, 9), -100}, {[]float32{1, -1}, 0}, {tone(1), -9.03}, {[]float32{nan}, -100}} {
		if got := Loud(c.x); math.Abs(got-c.want) > 0.01 {
			t.Error(got, c.want)
		}
	}
}

func TestFile(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	wav := filepath.Join(dir, "-i a.wav")
	x := tone(1.01)
	copy(x, []float32{2, -2, float32(math.NaN())})
	if err := Save(wav, x); err != nil {
		t.Fatal(err)
	}
	y, err := Load(wav)
	if err != nil || len(y) != len(x) {
		t.Fatal(err, len(y))
	}
	copy(x, []float32{1, -1, 0})
	for i := range x {
		if math.Abs(float64(x[i]-y[i])) > 1.0/16384 {
			t.Fatal(i, x[i], y[i])
		}
	}
	m, err := Open(wav)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for err == nil {
		var p []float32
		if p, err = m.Next(); err == nil {
			if n++; len(p) != 1280 || p[5] != y[(n-1)*1280+5] {
				t.Fatal(n, len(p))
			}
		}
	}
	if n != 13 || !strings.Contains(err.Error(), "the end of") { // 16160 numbers, and silence behind them
		t.Error(n, err)
	}
	m.Close()
	video := filepath.Join(dir, "a.mkv") // stereo, 48000 a second, with pictures
	if b, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc2=d=2", "-f", "lavfi", "-i", "aevalsrc=0.5*sin(2*PI*440*t)|0.5*sin(2*PI*440*t):s=48000:d=2", video).CombinedOutput(); err != nil {
		t.Fatal(string(b))
	}
	if y, err = Load(video); err != nil || len(y) < 31900 || len(y) > 32300 || math.Abs(Loud(y)+9.03) > 1 {
		t.Error(err, len(y), Loud(y))
	}
	for _, bad := range []string{"", "nothing.wav", "mic.go", dir} {
		if _, err := Load(bad); err == nil {
			t.Error(bad)
		} else {
			t.Log(err)
		}
	}
}

// A live address: how late the sound is, and what a slow program gets.
func TestLive(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	begin := time.Now()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/basic")
		w.Write([]byte(".snd\x00\x00\x00\x18\xff\xff\xff\xff\x00\x00\x00\x03\x00\x00\x3e\x80\x00\x00\x00\x01")) // 16 bits, 16000 a second, no length
		for sent := 0; r.Context().Err() == nil; time.Sleep(10 * time.Millisecond) {
			for ; sent < int(time.Since(begin).Seconds()*16000); sent++ { // each number says when it was sent, in steps of 20 ms
				w.Write([]byte{byte(sent / 320 >> 8), byte(sent / 320)})
			}
			w.(http.Flusher).Flush()
		}
	}))
	defer s.Close()
	m, err := Open(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	t.Log("open", time.Since(begin))
	late := func() time.Duration {
		x, err := m.Next()
		if err != nil {
			t.Fatal(err)
		}
		return time.Since(begin) - time.Duration(x[1279]*32768)*20*time.Millisecond
	}
	for i := range 60 {
		if l := late(); i > 40 {
			if t.Log("late", l); l > 200*time.Millisecond {
				t.Error("too late")
			}
		}
	}
	time.Sleep(12 * time.Second) // two seconds are thrown away
	if l := late(); l < 9500*time.Millisecond || l > 10500*time.Millisecond {
		t.Error("the oldest sound", l)
	}
}
