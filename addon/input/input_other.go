//go:build !linux

package input

import "errors"

// Ready always gives an error here.
func Ready() error { return errors.New("the addon input only works on Linux; ask os_name() first") }

func send(pointer bool, evs []event) error { return Ready() }
