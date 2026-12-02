//go:build linux

// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package inotify

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	Create     Op = unix.IN_CREATE
	Delete     Op = unix.IN_DELETE
	CloseWrite Op = unix.IN_CLOSE_WRITE
	MovedFrom  Op = unix.IN_MOVED_FROM
	MovedTo    Op = unix.IN_MOVED_TO

	DeleteSelf Op = unix.IN_DELETE_SELF
	MoveSelf   Op = unix.IN_MOVE_SELF

	// Overflow reports a kernel-side event queue overrun (receive-only).
	Overflow Op = unix.IN_Q_OVERFLOW
	// Ignored reports the kernel dropping a watch, e.g. after DeleteSelf or
	// Remove; the entry is already gone from the Watcher (receive-only).
	Ignored Op = unix.IN_IGNORED
	// IsDir marks directory-entry events concerning a directory (receive-only).
	IsDir Op = unix.IN_ISDIR
)

// Watcher multiplexes inotify watches onto one event stream. A dedicated
// goroutine reads the descriptor; consumers receive parsed events from
// Events. If the consumer stalls, delivery blocks and the kernel queue
// eventually overruns, surfaced as an Overflow event: slow consumers are
// told to resync rather than losing notifications silently.
type Watcher struct {
	fd      int
	eventfd int
	events  chan Event
	done    chan struct{}
	once    sync.Once
	wg      sync.WaitGroup

	mu     sync.Mutex
	byPath map[string]int
	byWd   map[int]string
}

func NewWatcher() (*Watcher, error) {
	fd, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		return nil, fmt.Errorf("inotify: init: %w", err)
	}
	efd, err := unix.Eventfd(0, unix.EFD_CLOEXEC)
	if err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("inotify: init: %w", err)
	}

	w := &Watcher{
		fd:      fd,
		eventfd: efd,
		events:  make(chan Event, 16),
		done:    make(chan struct{}),
		byPath:  make(map[string]int),
		byWd:    make(map[int]string),
	}
	w.wg.Add(1)
	go w.loop()
	return w, nil
}

// Add watches path (file or directory) for the given ops. Re-adding a path
// replaces its mask (inotify itself merges onto the same descriptor).
func (w *Watcher) Add(path string, ops Op) error {
	mask := uint32(ops) & unix.IN_ALL_EVENTS
	wd, err := unix.InotifyAddWatch(w.fd, path, mask)
	if err != nil {
		return fmt.Errorf("inotify: watch %s: %w", path, err)
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.byPath[path] = wd
	w.byWd[wd] = path
	return nil
}

// Remove drops the watch of path. The kernel issues a trailing Ignored
// event for it, matching an implicit drop (DeleteSelf), so consumers can
// handle both uniformly.
func (w *Watcher) Remove(path string) error {
	w.mu.Lock()
	wd, ok := w.byPath[path]
	w.mu.Unlock()
	if !ok {
		return fmt.Errorf("inotify: %s not watched", path)
	}

	_, err := unix.InotifyRmWatch(w.fd, uint32(wd))
	if err != nil {
		return fmt.Errorf("inotify: unwatch %s: %w", path, err)
	}
	w.forget(wd)
	return nil
}

// Events delivers the parsed event stream; it is closed by Close.
func (w *Watcher) Events() <-chan Event {
	return w.events
}

// Close stops the reader goroutine, closes the event stream and releases
// the descriptors. Idempotent.
func (w *Watcher) Close() error {
	w.once.Do(func() {
		close(w.done)
		// Wake the poll; the goroutine observes done and returns.
		// eventfd takes exactly an 8-byte little-endian counter bump; a
		// short write fails with EINVAL and the poll would never wake.
		var b [8]byte
		b[0] = 1
		_, _ = unix.Write(w.eventfd, b[:])
		w.wg.Wait()
		_ = unix.Close(w.eventfd)
		_ = unix.Close(w.fd)
	})
	return nil
}

func (w *Watcher) forget(wd int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if path, ok := w.byWd[wd]; ok {
		delete(w.byPath, path)
	}
	delete(w.byWd, wd)
}

func (w *Watcher) lookup(wd int32) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.byWd[int(wd)]
}

func (w *Watcher) emit(ev Event) bool {
	select {
	case w.events <- ev:
		return true
	case <-w.done:
		return false
	}
}

func (w *Watcher) loop() {
	defer w.wg.Done()
	defer close(w.events)

	fds := []unix.PollFd{
		{Fd: int32(w.fd), Events: unix.POLLIN},
		{Fd: int32(w.eventfd), Events: unix.POLLIN},
	}
	for {
		_, err := unix.Poll(fds, -1)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return
		}
		if fds[1].Revents&(unix.POLLIN|unix.POLLHUP) != 0 {
			return
		}
		if fds[0].Revents&(unix.POLLERR|unix.POLLNVAL) != 0 {
			return
		}
		if fds[0].Revents&unix.POLLIN == 0 {
			continue
		}
		if !w.drain() {
			return
		}
	}
}

// drain reads all pending inotify records and emits them. False return
// means the loop must terminate: stop requested or the fd broke.
func (w *Watcher) drain() bool {
	var buf [64 * (unix.SizeofInotifyEvent + unix.NAME_MAX)]byte
	for {
		n, err := unix.Read(w.fd, buf[:])
		if errors.Is(err, unix.EAGAIN) {
			return true
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false
		}

		for off := 0; off+unix.SizeofInotifyEvent <= n; {
			raw := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
			off += unix.SizeofInotifyEvent
			name := ""
			if raw.Len > 0 {
				end := off + int(raw.Len)
				b := bytes.TrimRight(buf[off:end], "\x00")
				name = string(b)
				off = end
			}

			if raw.Wd < 0 { // wd == -1: queue overflow prefix
				if !w.emit(Event{Op: Overflow}) {
					return false
				}
				continue
			}

			path := w.lookup(raw.Wd)
			if Op(raw.Mask)&Ignored != 0 {
				w.forget(int(raw.Wd))
			}
			if !w.emit(Event{Path: path, Name: name, Op: Op(raw.Mask)}) {
				return false
			}
		}
	}
}
