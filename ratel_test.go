package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The files in testdata hold programs, each behind a line "//// name", with what must come out:
// "// out: text" for every line in order, or "// has: text" for something that must be in it when the program is refused, crashes or fails a test.
// "// command: test --leaks" starts it in another way than ratel run.
func TestPrograms(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "ratel.exe")
	if b, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%s", b)
	}
	files, _ := filepath.Glob("testdata/*.ratel")
	if len(files) == 0 {
		t.Fatal("no programs in testdata")
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n//// ")[1:] {
			name, part, _ := strings.Cut(part, "\n")
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				path := filepath.Join(t.TempDir(), name+".ratel")
				if err := os.WriteFile(path, []byte(part), 0o644); err != nil {
					t.Fatal(err)
				}
				find := func(what string) (out []string) {
					for _, m := range regexp.MustCompile(`(?m)^// `+what+`: ?(.*)$`).FindAllStringSubmatch(part, -1) {
						out = append(out, m[1])
					}
					return
				}
				args := []string{"run"}
				if c := find("command"); c != nil {
					args = strings.Fields(c[0])
				}
				c := exec.Command(exe, append(args, path)...)
				c.Dir = filepath.Dir(path)
				b, err := c.CombinedOutput()
				got := strings.TrimRight(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
				if out := strings.Join(find("out"), "\n"); out != "" && got != out {
					t.Errorf("got\n%s\nwant\n%s", got, out)
				}
				has := find("has")
				if len(has) > 0 && (err == nil && args[0] != "test" || strings.Contains(got, "Go could not build this") || strings.Contains(got, "goroutine")) {
					t.Errorf("a clear message expected, got\n%s", got)
				}
				for _, w := range has {
					if !strings.Contains(got, w) {
						t.Errorf("%q is not in\n%s", w, got)
					}
				}
			})
		}
	}
}
