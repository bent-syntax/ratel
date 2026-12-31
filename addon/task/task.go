// Package task does work beside the rest of the program: Start, a Queue to hand things over, and a Flag to wait for.
package task

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// Start does f beside the rest of the program. A crash in f is shown and ends only f.
func Start(f func()) {
	go func() {
		if err := Try(f); err != nil {
			fmt.Fprintln(os.Stderr, "a task crashed:", err)
		}
	}()
}

// Try does f now. A crash in f becomes an error.
func Try(f func()) (err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("%v", e)
		}
	}()
	f()
	return
}

// Queue hands things from one task to another, in order. It has no limit.
type Queue[T any] struct {
	lock  sync.Mutex
	items []T
	more  chan struct{} // closed when something comes
}

// NewQueue makes a queue for the type of the (empty) list: let none: [Msg] = [] and then task.newQueue(none).
func NewQueue[T any](kind []T) *Queue[T] { return &Queue[T]{items: append([]T(nil), kind...)} }

// ErrEmpty is the error of Take and Wait.
var ErrEmpty = errors.New("the queue is empty")

// Put adds something at the end.
func (q *Queue[T]) Put(x T) {
	q.lock.Lock()
	defer q.lock.Unlock()
	q.items = append(q.items, x)
	if q.more != nil {
		close(q.more)
		q.more = nil
	}
}

func (q *Queue[T]) take() (x T, ok bool, more chan struct{}) {
	q.lock.Lock()
	defer q.lock.Unlock()
	if len(q.items) > 0 {
		x = q.items[0]
		var zero T
		q.items[0] = zero
		q.items = q.items[1:]
		return x, true, nil
	}
	if q.more == nil {
		q.more = make(chan struct{})
	}
	return x, false, q.more
}

// Get waits until there is something.
func (q *Queue[T]) Get() T {
	for {
		x, ok, more := q.take()
		if ok {
			return x
		}
		<-more
	}
}

// Wait waits a number of seconds at most; then the error is ErrEmpty.
func (q *Queue[T]) Wait(seconds float64) (T, error) {
	t := time.NewTimer(time.Duration(seconds * 1e9))
	defer t.Stop()
	for {
		x, ok, more := q.take()
		if ok {
			return x, nil
		}
		select {
		case <-more:
		case <-t.C:
			return x, ErrEmpty
		}
	}
}

// Take does not wait.
func (q *Queue[T]) Take() (T, error) {
	x, ok, _ := q.take()
	if !ok {
		return x, ErrEmpty
	}
	return x, nil
}

// Size says how much is waiting.
func (q *Queue[T]) Size() int {
	q.lock.Lock()
	defer q.lock.Unlock()
	return len(q.items)
}

// Clear throws everything away.
func (q *Queue[T]) Clear() {
	q.lock.Lock()
	defer q.lock.Unlock()
	q.items = nil
}

// Flag is off or on, and others can wait for it.
type Flag struct {
	lock sync.Mutex
	on   chan struct{}
	set  bool
}

// NewFlag makes a flag that is off.
func NewFlag() *Flag { return &Flag{on: make(chan struct{})} }

// Set puts the flag on.
func (f *Flag) Set() {
	f.lock.Lock()
	defer f.lock.Unlock()
	if !f.set {
		f.set = true
		close(f.on)
	}
}

// Clear puts the flag off.
func (f *Flag) Clear() {
	f.lock.Lock()
	defer f.lock.Unlock()
	if f.set {
		f.set, f.on = false, make(chan struct{})
	}
}

// IsSet says if the flag is on.
func (f *Flag) IsSet() bool {
	f.lock.Lock()
	defer f.lock.Unlock()
	return f.set
}

// Wait waits until the flag is on, or a number of seconds. It says if the flag is on.
func (f *Flag) Wait(seconds float64) bool {
	f.lock.Lock()
	on := f.on
	f.lock.Unlock()
	t := time.NewTimer(time.Duration(seconds * 1e9))
	defer t.Stop()
	select {
	case <-on:
		return true
	case <-t.C:
		return false
	}
}
