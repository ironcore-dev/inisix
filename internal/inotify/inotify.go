// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

// Package inotify exposes Linux inotify(7) as a typed event stream: watches
// on files or directories (the package does not distinguish), events carry
// the watched path, the entry name for directory events, and the op mask.
// Only Linux produces events; other platforms compile against an
// ErrUnsupported stub so importers stay portable.
package inotify

import "errors"

// ErrUnsupported is returned by all Watcher methods on non-Linux platforms.
var ErrUnsupported = errors.New("inotify: unsupported platform")

// Op is an inotify event/wait mask. Create, Delete, CloseWrite, MovedFrom,
// MovedTo, DeleteSelf and MoveSelf are requestable per Add; Overflow,
// Ignored and IsDir only occur in delivered events. For producers that
// rewrite in place (the inisix stores), CloseWrite is the change signal;
// MovedTo/MovedFrom cover rename-based editors. Overflow means the kernel
// dropped events: consumers must resync from the observed state directly.
type Op uint32

// Event is one inotify record: Path is the watched path the event belongs
// to, Name the directory entry for directory watches ("" for file watches).
// On Op&Overflow neither is set.
type Event struct {
	Path string
	Name string
	Op   Op
}

func (o Op) String() string {
	if o&Overflow != 0 {
		return "Overflow"
	}

	var s string
	for _, e := range []struct {
		op   Op
		name string
	}{
		{Create, "Create"},
		{Delete, "Delete"},
		{CloseWrite, "CloseWrite"},
		{MovedFrom, "MovedFrom"},
		{MovedTo, "MovedTo"},
		{DeleteSelf, "DeleteSelf"},
		{MoveSelf, "MoveSelf"},
		{Ignored, "Ignored"},
	} {
		if o&e.op == 0 {
			continue
		}
		if s != "" {
			s += "|"
		}
		s += e.name
	}

	if s == "" {
		return "Op(0)"
	}
	if o&IsDir != 0 {
		s += "|IsDir"
	}
	return s
}
