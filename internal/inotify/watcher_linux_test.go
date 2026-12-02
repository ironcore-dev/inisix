//go:build linux

// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package inotify

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// await drains events until one satisfies match, failing after 3s.
func await(t *testing.T, w *Watcher, match func(Event) bool) Event {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev, ok := <-w.Events():
			if !ok {
				t.Fatal("event stream closed")
			}
			if match(ev) {
				return ev
			}
		case <-deadline:
			t.Fatal("timed out waiting for matching event")
		}
	}
}

func TestWatchRewriteInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json")
	if err := os.WriteFile(path, []byte(`{"n":1}`), 0o600); err != nil {
		t.Fatal(err)
	}

	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Errorf("close watcher: %v", err)
		}
	})
	if err := w.Add(path, CloseWrite); err != nil {
		t.Fatal(err)
	}

	// The producer pattern of the stores: truncate and rewrite in place.
	f, err := os.OpenFile(path, os.O_TRUNC|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"n":2}`); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	ev := await(t, w, func(e Event) bool { return e.Op&CloseWrite != 0 })
	if ev.Path != path || ev.Name != "" {
		t.Errorf("file watch event = %+v, want Path=%q, empty Name", ev, path)
	}
}

func TestWatchDirectory(t *testing.T) {
	dir := t.TempDir()

	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Errorf("close watcher: %v", err)
		}
	})
	if err := w.Add(dir, CloseWrite|MovedTo); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "vfs.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	ev := await(t, w, func(e Event) bool { return e.Name == "vfs.json" })
	if ev.Path != dir {
		t.Errorf("dir watch event Path = %q, want %q", ev.Path, dir)
	}
}

func TestRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Errorf("close watcher: %v", err)
		}
	})

	if err := w.Remove(path); err == nil {
		t.Error("Remove of unwatched path: expected error, got nil")
	}

	if err := w.Add(path, CloseWrite); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove(path); err != nil {
		t.Fatal(err)
	}

	// The kernel confirms the drop with a trailing Ignored event.
	await(t, w, func(e Event) bool { return e.Op&Ignored != 0 })
}

func TestCloseIdempotent(t *testing.T) {
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Errorf("second Close = %v, want nil", err)
	}
	if _, ok := <-w.Events(); ok {
		t.Error("event stream not closed")
	}
}
