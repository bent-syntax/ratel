package main

import (
	"bytes"
	"cmp"
	"compress/flate"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

// Two kinds of archive for the addon voice: espeak-ng gives its library only as an installer for Windows, and Debian has the one for Linux.
// Nothing is installed: only the files are taken out.

// msi gives the files of the installer of espeak-ng: its library, and its data in espeak-ng-data as espeak-ng wants it. The library comes last: when it is there, all is there.
// An .msi is a small disk (compound file) with a cabinet on it.
func msi(b []byte, use func(name string, r io.Reader) error) (err error) {
	defer func() {
		if e := recover(); e != nil { // the file has the right sha256, so only another file than this one can do that
			err = fmt.Errorf("this .msi is made in another way: %v", e)
		}
	}()
	u16 := func(b []byte, at int) int { return int(binary.LittleEndian.Uint16(b[at:])) }
	u32 := func(b []byte, at int) int { return int(binary.LittleEndian.Uint32(b[at:])) }
	const end = 0xFFFFFFF0 // from here on a number is not a sector
	size := 1 << u16(b, 30)
	sector := func(n int) []byte { return b[(n+1)*size:][:size] }
	var next []byte // which sector comes after each sector
	for i := 0; i < u32(b, 44); i++ {
		next = append(next, sector(u32(b[76:512], 4*i))...)
	}
	read := func(n int) (out []byte) {
		for ; n < end; n = u32(next, 4*n) {
			out = append(out, sector(n)...)
		}
		return
	}
	var cab []byte
	for dir := read(u32(b, 48)); len(dir) >= 128; dir = dir[128:] {
		if n := u32(dir, 120); n > len(cab) && dir[66] == 2 { // the biggest one
			cab = read(u32(dir, 116))[:n]
		}
	}
	if string(cab[:4]) != "MSCF" || u16(cab, 26) != 1 || u16(cab, 42) != 1 {
		return errors.New("no cabinet of the expected kind in this .msi")
	}
	var all []byte
	for i, at := 0, u32(cab, 36); i < u16(cab, 40); i++ { // each block can repeat what was in the one before
		packed := cab[at+8:][:u16(cab, at+4)]
		r := flate.NewReaderDict(bytes.NewReader(packed[2:]), all[max(0, len(all)-1<<15):])
		block, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		all = append(all, block...)
		at += 8 + len(packed)
	}
	type file struct {
		name string
		data []byte
	}
	var files []file
	for i, at := 0, u32(cab, 16); i < u16(cab, 28); i++ {
		n := bytes.IndexByte(cab[at+16:], 0)
		f := file{string(cab[at+16:][:n]), all[u32(cab, at+4):][:u32(cab, at)]}
		at += 17 + n
		switch {
		case strings.ContainsAny(f.name, `/\:`):
			continue
		case f.name == "libespeak_ng.dll":
			f.name = "libespeak-ng.dll"
		case strings.HasSuffix(f.name, "_dict"), f.name == "phontab", f.name == "phonindex", f.name == "phondata", f.name == "intonations":
			f.name = "espeak-ng-data/" + f.name
		case bytes.Contains(append([]byte("\n"), f.data...), []byte("\nlanguage ")) && !bytes.Contains(f.data, []byte("language variant")) && !strings.HasPrefix(f.name, "mb_"): // a language
			f.name = "espeak-ng-data/lang/" + strings.ReplaceAll(f.name, "_", "-")
		default:
			continue
		}
		files = append(files, f)
	}
	slices.SortFunc(files, func(a, b file) int { return cmp.Compare(a.name, b.name) }) // lib comes after espeak
	for _, f := range files {
		if err := use(f.name, bytes.NewReader(f.data)); err != nil {
			return err
		}
	}
	return nil
}

// deb gives the library in the package libespeak-ng1 of Debian. Go cannot read .xz, so tar does that; Windows and Linux have it.
func deb(b []byte, use func(name string, r io.Reader) error) error {
	const file = "data.tar.xz"
	for b = b[8:]; len(b) >= 60; {
		n, err := strconv.Atoi(strings.TrimSpace(string(b[48:58])))
		if err != nil || n < 0 || 60+n > len(b) {
			return errors.New("this .deb is broken")
		}
		if name := strings.TrimRight(string(b[:16]), " /"); name != file {
			b = b[min(len(b), 60+n+n%2):]
			continue
		}
		dir, err := os.MkdirTemp("", "ratel-deb")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		at := filepath.Join(dir, file)
		if err := os.WriteFile(at, b[60:][:n], 0o600); err != nil {
			return err
		}
		tar := "tar"
		if runtime.GOOS == "windows" {
			tar = filepath.Join(os.Getenv("SystemRoot"), "System32", "tar.exe") // another tar in the PATH may not know C:
		}
		const library = "./usr/lib/x86_64-linux-gnu/libespeak-ng.so.1.1.51"
		out, err := exec.Command(tar, "-xJOf", at, library).Output()
		if err != nil {
			return fmt.Errorf("tar cannot unpack this .deb (on Linux it needs xz): %w", err)
		}
		return use(library, bytes.NewReader(out))
	}
	return errors.New("no " + file + " in this .deb")
}
