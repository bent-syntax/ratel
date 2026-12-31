package face

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"ratel.app/addon/camera"
)

// Book is a list of people with codes of their faces, in a file on this computer. It is sent nowhere.
// A code says who somebody is, so ask people first, and do not put the file where others can read it.
type Book struct {
	lock  sync.Mutex
	file  string
	codes map[string][][]float32
}

// Open opens a book. It makes the file when it is not there.
func Open(file string) (*Book, error) {
	b := &Book{file: file}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return b, b.set("", nil)
	}
	if err != nil {
		return nil, err
	}
	bad := json.Unmarshal(data, &b.codes) != nil
	for _, codes := range b.codes {
		bad = bad || slices.ContainsFunc(codes, func(c []float32) bool { return len(c) != 128 })
	}
	if bad {
		return nil, fmt.Errorf("%s is not a book of faces, or it is damaged. Take another name, or delete it and learn the faces again", file)
	}
	return b, nil
}

// set changes the codes of a name, no codes is forget, and saves the book.
func (b *Book) set(name string, codes [][]float32) error {
	next := map[string][][]float32{}
	maps.Copy(next, b.codes)
	if next[name] = codes; codes == nil {
		delete(next, name)
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(b.file), filepath.Base(b.file)) // only this user can read it
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), b.file); err != nil { // in one go: a crash leaves the old book or the new one
		return err
	}
	b.codes = next
	return nil
}

// Learn adds the face in p to the book. There must be one face in the picture. The last 5 pictures of a name are kept: take different ones, with and without glasses.
func (b *Book) Learn(name string, p *camera.Picture) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("a name is needed to learn a face")
	}
	faces, err := Find(p)
	if err != nil {
		return err
	}
	if len(faces) != 1 {
		return fmt.Errorf("to learn a face there must be one face in the picture, but there are %d", len(faces))
	}
	code, err := Code(p, faces[0])
	if err != nil {
		return err
	}
	b.lock.Lock()
	defer b.lock.Unlock()
	old := b.codes[name]
	return b.set(name, append(slices.Clone(old[max(0, len(old)-4):]), code))
}

// Who gives the name of a face that Find saw in p, or "" when it is nobody in the book.
func (b *Book) Who(p *camera.Picture, f Face) (string, error) {
	code, err := Code(p, f)
	if err != nil {
		return "", err
	}
	b.lock.Lock()
	defer b.lock.Unlock()
	who, best := "", .363
	for name, codes := range b.codes {
		for _, c := range codes {
			if s := Same(code, c); s > best {
				who, best = name, s
			}
		}
	}
	return who, nil
}

// Names gives everybody in the book.
func (b *Book) Names() []string {
	b.lock.Lock()
	defer b.lock.Unlock()
	return slices.Sorted(maps.Keys(b.codes))
}

// Forget takes somebody out of the book.
func (b *Book) Forget(name string) error {
	b.lock.Lock()
	defer b.lock.Unlock()
	if _, there := b.codes[name]; !there {
		return fmt.Errorf("%s is not in this book of faces", name)
	}
	return b.set(name, nil)
}
