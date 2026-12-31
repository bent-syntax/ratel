// Package ffmpeg runs the program ffmpeg for the addons camera and mic.
package ffmpeg

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// Stream gives the pieces that ffmpeg makes of one input. It can be used by several goroutines at once.
type Stream[T any] struct {
	pieces chan T
	cancel context.CancelCauseFunc
	name   string
	err    error       // why it stopped, for who finds pieces closed
	live   atomic.Bool // drop the oldest pieces when nobody takes them
}

// Open starts ffmpeg and waits until the first piece is there. what is "" for the first device, (a part of) the name of a device, a file or an address.
// kind is video or audio, keep is how many pieces can wait, read takes one piece out of what ffmpeg writes with the arguments out.
func Open[T any](kind, what string, keep int, read func(*bufio.Reader) (T, error), out ...string) (*Stream[T], error) {
	ways, name, live, err := input(kind, what)
	for _, in := range ways {
		ctx, cancel := context.WithCancelCause(context.Background())
		s := &Stream[T]{pieces: make(chan T, keep), cancel: cancel, name: name}
		s.live.Store(live)
		started := make(chan bool, 1)
		go s.run(ctx, kind, append(in, out...), read, started)
		if <-started {
			return s, nil
		}
		err = s.err
	}
	return nil, err
}

func (s *Stream[T]) run(ctx context.Context, kind string, args []string, read func(*bufio.Reader) (T, error), started chan bool) {
	runtime.LockOSThread() // see start
	defer runtime.UnlockOSThread()
	log := &tail{}
	if !slices.Contains(args, "file:"+s.name) {
		log.live = &s.live
	}
	c := command(ctx, log, args)
	pipe, err := c.StdoutPipe()
	if err == nil {
		err = start(c)
	}
	if err == nil {
		quiet := time.AfterFunc(20*time.Second, func() { s.cancel(fmt.Errorf("%s sends nothing", s.name)) })
		for r := bufio.NewReader(pipe); ; quiet.Reset(10 * time.Second) {
			x, err := read(r)
			quiet.Stop()
			if err != nil {
				break
			}
			s.put(ctx, x)
			select {
			case started <- true:
			default:
			}
		}
		pipe.Close()
		err = c.Wait()
	}
	switch why := context.Cause(ctx); {
	case why != nil:
		s.err = why
	case err != nil:
		s.err = fmt.Errorf("%s: %w", s.name, log.explain(kind, err))
	case s.live.Load():
		s.err = fmt.Errorf("%s stopped", s.name)
	default:
		s.err = fmt.Errorf("this is the end of %s", s.name)
	}
	close(s.pieces)
	select {
	case started <- false:
	default:
	}
}

func (s *Stream[T]) put(ctx context.Context, x T) {
	for s.live.Load() {
		select {
		case s.pieces <- x:
			return
		default:
		}
		select {
		case <-s.pieces:
		default:
		}
	}
	select {
	case s.pieces <- x:
	case <-ctx.Done():
	}
}

// Next waits for the next piece.
func (s *Stream[T]) Next() (T, error) {
	x, ok := <-s.pieces
	if !ok {
		return x, s.err
	}
	return x, nil
}

// Close stops ffmpeg and waits until it has gone, so that the device is free again.
func (s *Stream[T]) Close() {
	s.cancel(fmt.Errorf("%s is closed", s.name))
	for range s.pieces {
	}
}

// Run gives all that ffmpeg writes.
func Run(kind string, args ...string) ([]byte, error) {
	runtime.LockOSThread() // see start
	defer runtime.UnlockOSThread()
	log := &tail{}
	c := command(context.Background(), log, args)
	var out bytes.Buffer
	c.Stdout = &out
	err := start(c)
	if err == nil {
		err = c.Wait()
	}
	if err != nil {
		return nil, log.explain(kind, err)
	}
	return out.Bytes(), nil
}

func command(ctx context.Context, log *tail, args []string) *exec.Cmd {
	c := exec.CommandContext(ctx, "ffmpeg", append([]string{"-hide_banner", "-nostdin", "-nostats", "-loglevel", "level+info"}, args...)...)
	c.Stderr = log
	c.WaitDelay = 5 * time.Second
	return c
}

// tail keeps the end of the messages of ffmpeg.
type tail struct {
	text []byte
	live *atomic.Bool // of an address: true when it has no end
}

func (t *tail) Write(b []byte) (int, error) {
	t.text = append(t.text, b...)
	if t.live != nil && bytes.Contains(t.text, []byte("Duration: N/A")) {
		t.live.Store(true)
	}
	t.text = t.text[max(0, len(t.text)-8000):]
	return len(b), nil
}

var problem = regexp.MustCompile(`\[(?:error|fatal)\] (.*)`)

func (t *tail) explain(kind string, err error) error {
	text := string(t.text)
	has := func(s string) bool { return strings.Contains(text, s) }
	switch m := problem.FindStringSubmatch(text); {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, exec.ErrDot):
		how := "winget install Gyan.FFmpeg"
		if runtime.GOOS == "linux" {
			how = "sudo apt install ffmpeg"
		}
		return fmt.Errorf("this needs the program ffmpeg. Install it with: %s   and then open a new terminal", how)
	case has("already in use"), has("resource busy"):
		return errors.New("another program uses it now. Close that program and try again")
	case has("Permission denied"):
		return errors.New("you are not allowed to open it" + allow())
	case has("not contain any stream"):
		return fmt.Errorf("there is no %s in it", kind)
	case has("Unauthorized"):
		return errors.New("the user name or password is wrong. Write them in the address: http://name:password@...")
	case has("Connection to tcp:"):
		return errors.New("nothing answers at this address")
	case has("Error opening input: Invalid data"):
		return fmt.Errorf("this is not a file or address with %s", kind)
	case has("option 'fps_mode'"):
		return errors.New("this ffmpeg is too old. Install version 5.1 or newer")
	case m != nil:
		return errors.New(strings.TrimSpace(m[1]))
	}
	return err
}

func allow() string {
	if runtime.GOOS == "linux" {
		return ". A camera or microphone needs once: sudo usermod -aG video,audio $USER   and then log in again"
	}
	return ""
}

// input gives the arguments that open what, in the ways to try one after the other, and its name for in a message.
func input(kind, what string) (ways [][]string, name string, live bool, err error) {
	if u, err := url.Parse(what); err == nil && u.Host != "" && slices.Contains([]string{"http", "https", "rtsp"}, u.Scheme) {
		if u.Scheme == "rtsp" {
			return [][]string{{"-rtsp_transport", "tcp", "-timeout", "5000000", "-thread_type", "slice", "-i", u.String()}}, u.Redacted(), true, nil
		}
		return [][]string{{"-thread_type", "slice", "-i", u.String()}}, u.Redacted(), false, nil // a thread for each picture would keep pictures back
	}
	if info, err := os.Stat(what); err == nil && info.Mode().IsRegular() {
		return [][]string{{"-i", "file:" + what}}, what, false, nil
	}
	all, err := devices(kind)
	if err != nil {
		return nil, "", false, err
	}
	d, err := pick(all, kind, what)
	return d.ways, d.name, true, err
}

type device struct {
	id, name string
	ways     [][]string
}

func pick(all []device, kind, what string) (device, error) {
	thing := map[string]string{"video": "camera", "audio": "microphone"}[kind]
	if len(all) == 0 && what == "" {
		return device{}, fmt.Errorf("there is no %s on this computer, or you are not allowed to use it%s", thing, allow())
	}
	low := strings.ToLower(what)
	i := slices.IndexFunc(all, func(d device) bool { return strings.ToLower(d.name) == low || d.id == what })
	if i < 0 {
		i = slices.IndexFunc(all, func(d device) bool { return strings.Contains(strings.ToLower(d.name), low) })
	}
	if i < 0 {
		return device{}, fmt.Errorf("there is no %s, file or address %q. These %ss are there: %s", thing, what, thing, cmp.Or(strings.Join(names(all), ", "), "none"))
	}
	return all[i], nil
}

func names(all []device) (out []string) {
	for _, d := range all {
		out = append(out, d.name)
	}
	return
}

// List gives the names of the devices, the first one is the one of Open("").
func List(kind string) ([]string, error) {
	all, err := devices(kind)
	return names(all), err
}

// devices asks ffmpeg. A program only gets the id of a device from here, never a name that somebody typed.
func devices(kind string) ([]device, error) {
	systems := map[string][]string{"video": {"v4l2"}, "audio": {"pulse", "alsa"}}[kind]
	if runtime.GOOS == "windows" {
		systems = []string{"dshow"}
	}
	var failed error
	for _, system := range systems {
		b, err := Run(kind, "-sources", system)
		if all := parse(string(b), system, kind); len(all) > 0 {
			return all, nil
		}
		failed = err
	}
	return nil, failed
}

// One device is: the id, [the name], which can have more lines, and (video) or (audio), which old versions leave out. A star is the one that is chosen in the settings.
var source = regexp.MustCompile(`(?ms)^([* ]) (\S.*?) \[(.*?)\](?: \(([a-z, ]*)\))?\r?$`)

func parse(text, system, kind string) (all []device) {
	for _, m := range source.FindAllStringSubmatch(text, -1) {
		d := device{id: m[2], name: strings.Join(strings.Fields(m[3]), " ")}
		switch system {
		case "dshow": // sound comes in pieces of half a second when you do not ask for less
			d.ways = [][]string{{"-audio_buffer_size", "40", "-f", system, "-i", "audio=" + d.id}}
			if kind == "video" { // many cameras give 8 pictures a second when you do not ask for more
				plain := []string{"-rtbufsize", "64M", "-f", system, "-i", "video=" + d.id}
				d.ways = [][]string{append([]string{"-video_size", "1280x720", "-framerate", "30"}, plain...), plain}
			}
		case "v4l2":
			plain := []string{"-f", system, "-i", d.id}
			d.ways = [][]string{append([]string{"-input_format", "mjpeg", "-video_size", "1280x720", "-framerate", "30"}, plain...), plain}
		default:
			d.ways = [][]string{{"-f", system, "-i", d.id}}
		}
		switch {
		case system == "dshow" && !strings.Contains(m[4], kind), system == "alsa" && d.id == "null":
		case m[1] == "*", system == "alsa" && d.id == "default":
			all = slices.Insert(all, 0, d)
		default:
			all = append(all, d)
		}
	}
	if system == "v4l2" { // Linux gives them in any order
		slices.SortFunc(all, func(a, b device) int { return strings.Compare(a.id, b.id) })
	}
	for i, d := range all { // two of the same: the id shows which is which
		if slices.ContainsFunc(all[:i], func(o device) bool { return o.name == d.name }) {
			all[i].name += " (" + d.id + ")"
		}
	}
	return
}
