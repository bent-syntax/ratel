package main

import (
	"archive/tar"
	"archive/zip"
	"compress/bzip2"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"ratel.app/addon/native"
)

// The addons: packages in Go that come with Ratel. Some need models and a library, which "ratel get" downloads once.
//
//go:embed addon
var addonSource embed.FS

var addons = map[string]string{
	"camera": "pictures of a camera", "mic": "sound of a microphone",
	"speech": "speech to text", "wake": "wait for a wake word", "face": "find and recognise faces",
	"model": "run any .onnx model", "dll": "functions of Windows and other libraries", "regex": "patterns, as in Python", "task": "work beside the rest of the program", "json": "JSON of any shape",
	"whisper": "speech to text on a graphics card", "voice": "text to speech",
	"bus": "talk to other programs over D-Bus (Linux)", "access": "what is in the windows of other programs (Linux)", "input": "a mouse and keyboard of your own (Linux)",
	"glass": "pictures above everything, with text (Linux)", "tray": "an icon next to the clock, with a menu (Linux)",
}

// part is something to download. It always gives the same bytes: sha256 is checked before anything is used.
type part struct {
	folder, file, url, sha string
	mb                     int
	unpack                 []string // these files out of an archive .tar.bz2, .tar.gz or .zip
}

const sherpa = "https://github.com/k2-fsa/sherpa-onnx/releases/download/"
const parakeet = "https://huggingface.co/csukuangfj/sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8/resolve/1b9656b62082e659d631466eedad15e7fa75b2e0/"

var engines = map[string]part{
	"windows": {"engine-windows", "", sherpa + "v2.0.4/sherpa-onnx-v2.0.4-win-x64-shared-MT-Release-no-tts-lib.tar.bz2", "cb82aa455d4058ab68b64ba0db79f35aabc407c93b679608116555ea1b6a18ae", 8, []string{"onnxruntime.dll", "sherpa-onnx-c-api.dll"}},
	"linux":   {"engine-linux", "", sherpa + "v2.0.4/sherpa-onnx-v2.0.4-linux-x64-shared-no-tts-lib.tar.bz2", "dcf27991f0c4becbc631087df6bb7459ebd9a87cbf7d92d5fbd4c77a7ba61293", 10, []string{"libonnxruntime.so", "libsherpa-onnx-c-api.so"}},
}

const ggml = "https://github.com/ggml-org/whisper.cpp/releases/download/b5907/"
const ggmlModels = "https://huggingface.co/ggerganov/whisper.cpp/resolve/5359861c739e955e79d9a303bcbc70fb988958b1/"

// whisper.cpp 1.9.6. The one for Windows has the libraries of CUDA 12.4 with it; without an NVIDIA card it works on the processor.
var whispers = map[string]part{
	"windows": {"engine-whisper-windows", "", ggml + "whisper-bin-win-cuda-12.4.0-x64.zip", "34f872ce724ca1ff0a4afca481853e5ee74250f8cb22153e499f953562846039", 702, []string{"whisper.dll", "ggml.dll", "ggml-base.dll", "ggml-cuda.dll", "cublas64_12.dll", "cublasLt64_12.dll", "cudart64_12.dll", "ggml-cpu-x64.dll", "ggml-cpu-sse42.dll", "ggml-cpu-sandybridge.dll", "ggml-cpu-haswell.dll", "ggml-cpu-alderlake.dll", "ggml-cpu-skylakex.dll", "ggml-cpu-cannonlake.dll", "ggml-cpu-cascadelake.dll", "ggml-cpu-icelake.dll"}},
	"linux":   {"engine-whisper-linux", "", ggml + "whisper-bin-ubuntu-x64.tar.gz", "a6199027fe5b4239c84171d2bca4c0ff44ec86a515494d5a39b237b212d429bd", 10, []string{"libwhisper.so.1.9.6", "libggml.so.1.0.0", "libggml-base.so.1.0.0", "libggml-cpu-x64.so", "libggml-cpu-sse42.so", "libggml-cpu-sandybridge.so", "libggml-cpu-haswell.so", "libggml-cpu-alderlake.so", "libggml-cpu-skylakex.so", "libggml-cpu-icelake.so", "libggml-cpu-zen4.so"}},
}

var models = map[string][]part{
	"whisper": {
		{"whisper", "ggml-large-v3-q5_0.bin", ggmlModels + "ggml-large-v3-q5_0.bin", "d75795ecff3f83b5faa89d1900604ad8c780abd5739fae406de19f23ecd98ad1", 1031, nil},
		{"whisper", "ggml-small-q8_0.bin", ggmlModels + "ggml-small-q8_0.bin", "49c8fb02b65e6049d5fa6c04f81f53b867b5ec9540406812c643f177317f779f", 252, nil},
		{"whisper", "ggml-large-v3-turbo-q5_0.bin", ggmlModels + "ggml-large-v3-turbo-q5_0.bin", "394221709cd5ad1f40c46e6031ca61bce88931e6e088c188294c6d5a55ffa7e2", 547, nil},
	},
	"model": {}, // only the engine
	"voice": {espeak},
	"speech": {
		{"speech", "encoder.int8.onnx", parakeet + "encoder.int8.onnx", "75746d7d8c3c386eb12e4a853f97bc821c577f2635aba078777ed3466c5dfd2f", 623, nil},
		{"speech", "decoder.int8.onnx", parakeet + "decoder.int8.onnx", "0222a86147299d4dee90edf95b6d13827edb42ad8b7c9cf0b2582f030937c0b5", 11, nil},
		{"speech", "joiner.int8.onnx", parakeet + "joiner.int8.onnx", "cbd02f3696e9944970111fb439d9c3fd365a80374565f13f2b9c7007d253fc98", 6, nil},
		{"speech", "tokens.txt", parakeet + "tokens.txt", "d58544679ea4bc6ac563d1f545eb7d474bd6cfa467f0a6e2c1dc1c7d37e3c35d", 1, nil},
		{"speech", "silero_vad.onnx", sherpa + "asr-models/silero_vad.onnx", "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6", 1, nil},
	},
	"wake": {
		{"wake", "", sherpa + "kws-models/sherpa-onnx-kws-zipformer-gigaspeech-3.3M-2024-01-01.tar.bz2", "f170013b4716e41b62b9bfd809687c207cef798ef9bc6534d524e17af9b6561a", 16, []string{"encoder-epoch-12-avg-2-chunk-16-left-64.int8.onnx", "decoder-epoch-12-avg-2-chunk-16-left-64.onnx", "joiner-epoch-12-avg-2-chunk-16-left-64.int8.onnx", "tokens.txt", "bpe.model"}},
		{"wake", "embedding_model.onnx", "https://github.com/dscripka/openWakeWord/releases/download/v0.5.1/embedding_model.onnx", "70d164290c1d095d1d4ee149bc5e00543250a7316b59f31d056cff7bd3075c1f", 1, nil},
		{"wake", "melspectrogram.onnx", "https://github.com/dscripka/openWakeWord/releases/download/v0.5.1/melspectrogram.onnx", "ba2b0e0f8b7b875369a2c89cb13360ff53bac436f2895cced9f479fa65eb176f", 1, nil},
	},
	"face": {
		{"face", "face_detection_yunet_2023mar.onnx", "https://huggingface.co/opencv/face_detection_yunet/resolve/3cc26e7f1014a5ee5d74a42acee58bafc9d0a310/face_detection_yunet_2023mar.onnx", "8f2383e4dd3cfbb4553ea8718107fc0423210dc964f9f4280604804ed2552fa4", 1, nil},
		{"face", "face_recognition_sface_2021dec.onnx", "https://huggingface.co/opencv/face_recognition_sface/resolve/3d7082438a6e4551e840c9b2bb60b71e8da4b524/face_recognition_sface_2021dec.onnx", "0ba9fbfa01b5270c96627c4ef784da859931e02f04419c829e83484087c34e79", 37, nil},
	},
}

// espeak-ng 1.52 for the addon voice, with its data. It gives no library for Linux: that one is of Debian.
var espeak = part{"voice", "", "https://github.com/espeak-ng/espeak-ng/releases/download/1.52.0/espeak-ng.msi", "7f673c709ea5dd579d3b5ebb98688cc575328a6ab7438d2bc405b88cedaeafb9", 12, []string{"libespeak-ng.dll"}}
var espeakLinux = part{"voice", "", "https://snapshot.debian.org/file/68f9061d6171bb76b966f0600622dd4f818ed17f/libespeak-ng1.deb", "1f127349885428e1db80fc4a077f731b22b2bf2fd2b202cf3b62927bfeef69be", 1, []string{"libespeak-ng.so.1.1.51"}}

// needs gives what has to be downloaded for an addon on a system.
func needs(addon, system string) (out []part) {
	if ps := models[addon]; ps != nil {
		engines := engines
		if addon == "whisper" {
			engines = whispers
		}
		for _, s := range []string{"windows", "linux"} {
			if system == s || system == "all" {
				out = append(out, engines[s])
			}
		}
		out = append(out, ps...)
		if addon == "voice" && system != "windows" {
			out = append(out, espeakLinux)
		}
	}
	return
}

func (p part) there(dir string) bool {
	files := p.unpack
	if files == nil {
		files = []string{p.file}
	}
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(dir, p.folder, f)); err != nil {
			return false
		}
	}
	return true
}

// get is "ratel get".
func get(args []string) error {
	system, names, small := runtime.GOOS, []string(nil), false
	for i := 0; i < len(args); i++ {
		if args[i] == "--small" {
			small = true
		} else if args[i] == "--os" {
			if i++; i >= len(args) || !slices.Contains([]string{"windows", "linux", "all"}, args[i]) {
				return errors.New("--os needs windows, linux or all behind it")
			}
			system = args[i]
		} else if addons[args[i]] == "" {
			return fmt.Errorf("I don't know the addon %s. These are there: %s", args[i], strings.Join(sorted(addons), ", "))
		} else {
			names = append(names, args[i])
		}
	}
	dir, err := native.Folder()
	if err != nil {
		return err
	}
	if len(names) == 0 {
		for _, n := range sorted(addons) {
			mb, state := 0, "ready"
			for _, p := range needs(n, system) {
				if mb += p.mb; !p.there(dir) {
					state = "not here yet: ratel get " + n
				}
			}
			fmt.Printf("%-8s %-26s %4d MB  %s\n", n, addons[n], mb, state)
		}
		fmt.Println("They are in", dir)
		return nil
	}
	for _, n := range names {
		for _, p := range needs(n, system) {
			if p.there(dir) || small && n == "whisper" && p.mb > 500 { // only the engine and whisper.small
				continue
			}
			if err := p.download(dir); err != nil {
				return fmt.Errorf("%s: %w", p.url, err)
			}
		}
		fmt.Printf("%s is ready: use %q\n", n, n)
	}
	return nil
}

func sorted(m map[string]string) (out []string) {
	for n := range m {
		out = append(out, n)
	}
	slices.Sort(out)
	return
}

func (p part) download(dir string) error {
	at := filepath.Join(dir, p.folder)
	if err := os.MkdirAll(at, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(at, "part")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	c := http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 20 * time.Second, ResponseHeaderTimeout: 30 * time.Second, ForceAttemptHTTP2: true}}
	r, err := c.Get(p.url)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return errors.New(r.Status)
	}
	h := sha256.New()
	name := path.Base(p.url)
	done, shown := int64(0), time.Time{}
	stall := time.AfterFunc(time.Minute, func() { r.Body.Close() }) // no news for a minute
	defer stall.Stop()
	for buf := make([]byte, 1<<20); ; {
		n, err := r.Body.Read(buf)
		stall.Reset(time.Minute)
		if _, bad := f.Write(buf[:n]); bad != nil {
			return bad
		}
		h.Write(buf[:n])
		done += int64(n)
		if time.Since(shown) > time.Second || err == io.EOF {
			shown = time.Now()
			fmt.Fprintf(os.Stderr, "\r%s: %d of %d MB ", name, done>>20, max(r.ContentLength, done)>>20)
		}
		if err == io.EOF {
			fmt.Fprintln(os.Stderr)
			break
		}
		if err != nil {
			fmt.Fprintln(os.Stderr)
			return fmt.Errorf("the download stopped: %v", err)
		}
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != p.sha {
		return fmt.Errorf("this is not the file that Ratel expects (sha256 %s), so it was thrown away", got)
	}
	if p.unpack == nil {
		if err := f.Close(); err != nil {
			return err
		}
		return into(f.Name(), filepath.Join(at, p.file))
	}
	if err := unpack(f, p.url, func(name string, r io.Reader) error {
		if data := "espeak-ng-data/"; strings.HasSuffix(p.url, ".msi") && strings.HasPrefix(name, data) { // msi chose these names itself
			if err := os.MkdirAll(filepath.Join(at, data, "lang"), 0o755); err != nil {
				return err
			}
		} else if name = path.Base(name); !slices.Contains(p.unpack, name) { // only the names in our own list
			return nil
		}
		part, err := os.CreateTemp(at, "part") // some are too big to hold in memory
		if err != nil {
			return err
		}
		defer os.Remove(part.Name())
		_, err = io.Copy(part, r)
		if err := errors.Join(err, part.Close()); err != nil {
			return err
		}
		return into(part.Name(), filepath.Join(at, name))
	}); err != nil {
		return err
	}
	if !p.there(dir) {
		return errors.New("a file is missing in this archive")
	}
	return nil
}

// unpack gives every file in an archive to use. The end of name says what kind it is.
func unpack(f *os.File, name string, use func(name string, r io.Reader) error) error {
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if strings.HasSuffix(name, ".msi") || strings.HasSuffix(name, ".deb") {
		b, err := io.ReadAll(f)
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, ".msi") {
			return msi(b, use)
		}
		return deb(b, use)
	}
	if strings.HasSuffix(name, ".zip") {
		z, err := zip.NewReader(f, size)
		if err != nil {
			return err
		}
		for _, e := range z.File {
			if e.FileInfo().IsDir() {
				continue
			}
			r, err := e.Open()
			if err != nil {
				return err
			}
			err = use(e.Name, r)
			r.Close()
			if err != nil {
				return err
			}
		}
		return nil
	}
	var r io.Reader = bzip2.NewReader(f)
	if strings.HasSuffix(name, ".gz") {
		if r, err = gzip.NewReader(f); err != nil {
			return err
		}
	}
	for t := tar.NewReader(r); ; {
		e, err := t.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if e.Typeflag == tar.TypeReg {
			if err := use(e.Name, t); err != nil {
				return err
			}
		}
	}
}

// addonHash is for the cache: another version of an addon is another program.
func addonHash() string {
	text := ""
	eachAddon(func(name, code string) error { text += name + "\x00" + code + "\x00"; return nil })
	return hash(text)
}

func eachAddon(f func(name, code string) error) error {
	return fs.WalkDir(addonSource, "addon", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(name, "_test.go") || strings.Contains(name, "/testdata/") {
			return err
		}
		b, err := addonSource.ReadFile(name)
		if err != nil {
			return err
		}
		return f(name, string(b))
	})
}

// writeAddons puts the addons in the project of a program that uses one.
func writeAddons(dir string) error {
	mark := filepath.Join(dir, "addon", "complete")
	if _, err := os.Stat(mark); err == nil {
		return nil
	}
	if err := eachAddon(func(name, code string) error { return save(filepath.Join(dir, filepath.FromSlash(name)), code) }); err != nil {
		return err
	}
	return save(mark, "")
}
