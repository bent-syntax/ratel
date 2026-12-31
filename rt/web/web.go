// Package web stands apart from rt: programs without http_get stay small and build faster.
package web

import (
	"fmt"
	"io"
	"net/http"
	"time"

	"ratel.app/rt"
)

var web = &http.Client{Timeout: 30 * time.Second}

func HTTPGet(url string) (string, error) {
	rt.Outside.Store(true)
	r, err := web.Get(url)
	if err != nil {
		return "", err
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err == nil && r.StatusCode >= 400 {
		err = fmt.Errorf("%s: %s", url, r.Status)
	}
	return string(b), err
}
