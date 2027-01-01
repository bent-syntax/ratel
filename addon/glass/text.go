package glass

import (
	"errors"
	"os/exec"
	"strings"
	"sync"
	"unsafe"

	"ratel.app/addon/native"
)

// Font draws text with FreeType, in the letters that the desktop uses.
type Font struct {
	face uintptr
	lock sync.Mutex
	px   int
}

var ft struct {
	once    sync.Once
	err     error
	lib     uintptr
	newFace func(lib uintptr, file string, n int, face *uintptr) int32
	size    func(face uintptr, w, h uint32) int32
	load    func(face uintptr, letter uint64, flags int32) int32
	done    func(face uintptr) int32
}

// NewFont opens letters of so many points high; weight is 100 to 900, 400 is normal.
func NewFont(px, weight int) (*Font, error) {
	ft.once.Do(func() {
		l, err := native.System("libfreetype.so.6")
		if err != nil {
			ft.err = err
			return
		}
		var start func(*uintptr) int32
		l.Func(&start, "FT_Init_FreeType")
		l.Func(&ft.newFace, "FT_New_Face")
		l.Func(&ft.size, "FT_Set_Pixel_Sizes")
		l.Func(&ft.load, "FT_Load_Char")
		l.Func(&ft.done, "FT_Done_Face")
		if start(&ft.lib) != 0 {
			ft.err = errors.New("glass: FreeType does not start")
		}
	})
	if ft.err != nil {
		return nil, ft.err
	}
	kind := "sans"
	if weight > 450 {
		kind = "sans:medium"
	}
	out, _ := exec.Command("fc-match", "-f", "%{file}", kind).Output()
	f := &Font{px: px}
	if file := strings.TrimSpace(string(out)); file == "" || ft.newFace(ft.lib, file, 0, &f.face) != 0 {
		return nil, errors.New("glass: this desktop has no letters")
	}
	if ft.size(f.face, 0, uint32(px)) != 0 {
		f.Close()
		return nil, errors.New("glass: these letters have no size of their own")
	}
	return f, nil
}

// at reads what C wrote, n bytes behind p. Not built into its caller: there Go reads two of them on one line from the same place.
//
//go:noinline
func at[T any](p uintptr, n uintptr) T {
	p += n
	return **(**T)(unsafe.Pointer(&p))
}

// each loads letter after letter: x is where it starts, slot is what FreeType made of it.
func (f *Font) each(text string, draw bool, do func(x int, slot uintptr)) int {
	f.lock.Lock()
	defer f.lock.Unlock()
	x, flags := 0, int32(0)
	if draw {
		flags = 4 // FT_LOAD_RENDER
	}
	for _, c := range text {
		if f.face == 0 || ft.load(f.face, uint64(c), flags) != 0 {
			continue
		}
		slot := at[uintptr](f.face, 152) // FT_FaceRec.glyph
		do(x, slot)
		x += int(at[int64](slot, 128)) // advance.x, in 64 parts of a point
	}
	return (x + 63) / 64
}

// Width gives how many points wide the text is.
func (f *Font) Width(text string) int { return f.each(text, false, func(int, uintptr) {}) }

// Fits gives how many letters fit in so many points.
func (f *Font) Fits(text string, most int) int {
	n := 0
	f.each(text, false, func(x int, slot uintptr) {
		if x+int(at[int64](slot, 128)) <= 64*most {
			n++
		}
	})
	return n
}

// Tall gives how high a small letter is.
func (f *Font) Tall() int {
	n := 0
	f.each("x", true, func(_ int, slot uintptr) { n = int(at[int32](slot, 196)) })
	return n
}

// Cover gives how much of every point of a picture of w by h the text fills, 0 to 255. The text starts at left and stands on the line base.
func (f *Font) Cover(text string, w, h, left, base int) []byte {
	out := make([]byte, w*h)
	f.each(text, true, func(x int, slot uintptr) {
		rows, wide, pitch := int(at[uint32](slot, 152)), int(at[uint32](slot, 156)), int(at[int32](slot, 160))
		from := at[uintptr](slot, 168)
		if from == 0 || pitch < wide || at[uint8](slot, 178) != 2 { // only the kind with 256 steps
			return
		}
		x0, y0 := left+x/64+int(at[int32](slot, 192)), base-int(at[int32](slot, 196))
		for r := range rows {
			for c := range wide {
				if px, py := x0+c, y0+r; px >= 0 && px < w && py >= 0 && py < h {
					out[py*w+px] = max(out[py*w+px], at[byte](from, uintptr(r*pitch+c)))
				}
			}
		}
	})
	return out
}

// Close gives the letters back.
func (f *Font) Close() {
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.face != 0 {
		ft.done(f.face)
		f.face = 0
	}
}
