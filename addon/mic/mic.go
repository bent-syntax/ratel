// Package mic gives the sound of a microphone or a file, always as 16000 numbers a second from -1 to 1.
package mic

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"runtime"

	"ratel.app/addon/camera/ffmpeg"
)

const piece = 1280

var out = []string{"-vn", "-sn", "-dn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", "-f", "s16le", "-flush_packets", "1", "pipe:1"}

// Mic is an open microphone.
type Mic struct{ s *ffmpeg.Stream[[]float32] }

// List gives the names of the microphones.
func List() ([]string, error) { return ffmpeg.List("audio") }

// Open opens a microphone: "" is the first one, or (a part of) a name of List. It also opens a sound or video file or an address that starts with http, https or rtsp.
func Open(what string) (*Mic, error) {
	s, err := ffmpeg.Open("audio", what, 10*16000/piece, read, out...)
	if err != nil {
		return nil, err
	}
	m := &Mic{s}
	runtime.SetFinalizer(m, (*Mic).Close)
	return m, nil
}

func read(r *bufio.Reader) ([]float32, error) {
	b := make([]byte, 2*piece) // the last piece of a file ends with silence
	if n, err := io.ReadFull(r, b); n == 0 {
		return nil, err
	}
	return numbers(b), nil
}

func numbers(b []byte) []float32 {
	x := make([]float32, len(b)/2)
	for i := range x {
		x[i] = float32(int16(binary.LittleEndian.Uint16(b[2*i:]))) / 32768
	}
	return x
}

// Next waits for the next piece of 1280 numbers (80 ms). At the end of a file it gives an error.
// A microphone keeps the last 10 seconds for who is too slow.
func (m *Mic) Next() ([]float32, error) {
	defer runtime.KeepAlive(m)
	return m.s.Next()
}

// Close stops the microphone.
func (m *Mic) Close() { m.s.Close() }

// Load reads all sound of a sound or video file.
func Load(file string) ([]float32, error) {
	if info, err := os.Stat(file); err != nil || info.IsDir() {
		return nil, fmt.Errorf("there is no file %q", file)
	}
	b, err := ffmpeg.Run("audio", append([]string{"-i", "file:" + file}, out...)...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return numbers(b), nil
}

// Save writes sound as a wav file.
func Save(file string, sound []float32) error {
	n := uint32(2 * len(sound))
	b := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, 36+n)...)
	b = append(b, "WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x80\x3e\x00\x00\x00\x7d\x00\x00\x02\x00\x10\x00data"...) // 16000 a second, 1 channel, 16 bits
	b = binary.LittleEndian.AppendUint32(b, n)
	for _, x := range sound {
		if x != x {
			x = 0
		}
		b = binary.LittleEndian.AppendUint16(b, uint16(int16(math.Round(float64(max(-32768, min(32767, x*32768)))))))
	}
	return os.WriteFile(file, b, 0o644)
}

// Loud says how loud sound is, in dB: 0 is the loudest there can be, talking is about -40 to -20, and silence is -100.
func Loud(sound []float32) float64 {
	sum := 0.0
	for _, x := range sound {
		if x == x {
			sum += float64(x) * float64(x)
		}
	}
	return max(-100, 10*math.Log10(sum/float64(max(1, len(sound)))))
}
