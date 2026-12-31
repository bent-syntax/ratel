package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDownload(t *testing.T) {
	good := strings.Repeat("model", 1000)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/half" { // the line is cut
			w.Header().Set("Content-Length", "9999")
		}
		fmt.Fprint(w, good)
	}))
	defer s.Close()
	dir := t.TempDir()
	p := part{"x", "a.onnx", s.URL + "/a.onnx", fmt.Sprintf("%x", sha256.Sum256([]byte(good))), 1, nil}
	if err := p.download(dir); err != nil || !p.there(dir) {
		t.Fatal(err)
	}
	for _, bad := range []part{{"y", "b", s.URL + "/b", strings.Repeat("0", 64), 1, nil}, {"y", "b", s.URL + "/half", p.sha, 1, nil}, {"y", "b", s.URL, p.sha, 1, []string{"b"}}} {
		if err := bad.download(dir); err == nil || bad.there(dir) {
			t.Errorf("%s: accepted", bad.url)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "*", "part*")); len(left) > 0 {
		t.Error("left behind:", left)
	}
	for addon := range models {
		for _, p := range needs(addon, "all") {
			if len(p.sha) != 64 || !strings.HasPrefix(p.url, "https://") {
				t.Errorf("%s: %+v", addon, p)
			}
		}
	}
	if err := get([]string{"nothing"}); err == nil || !strings.Contains(err.Error(), "camera, ") {
		t.Error(err)
	}
	if _, err := os.Stat("addon/camera/camera.go"); err != nil {
		t.Error(err)
	}
}
