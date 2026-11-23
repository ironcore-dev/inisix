//go:build !linux

// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package inotify

// Op values mirror the Linux inotify ABI (fixed since 2.6): they exist so
// portable importers keep compiling. No events are ever produced.
const (
	Create     Op = 0x100
	Delete     Op = 0x200
	CloseWrite Op = 0x8
	MovedFrom  Op = 0x40
	MovedTo    Op = 0x80

	DeleteSelf Op = 0x400
	MoveSelf   Op = 0x800

	Overflow Op = 0x4000
	Ignored  Op = 0x8000
	IsDir    Op = 0x40000000
)

// Watcher is the non-Linux stub: every method reports ErrUnsupported.
type Watcher struct{}

func NewWatcher() (*Watcher, error)              { return nil, ErrUnsupported }
func (w *Watcher) Add(path string, ops Op) error { return ErrUnsupported }
func (w *Watcher) Remove(path string) error      { return ErrUnsupported }
func (w *Watcher) Events() <-chan Event          { return nil }
func (w *Watcher) Close() error                  { return ErrUnsupported }
