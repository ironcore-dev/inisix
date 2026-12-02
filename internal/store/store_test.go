// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type testData struct {
	N int `json:"n"`
}

func newTestDataStore(t *testing.T, n int) (*Store[testData], string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "store.json")
	raw, err := json.Marshal(testData{N: n})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return &Store[testData]{Path: path}, path
}

func TestMisuseSentinels(t *testing.T) {
	s, _ := newTestDataStore(t, 1)

	if err := s.unlock(true); !errors.Is(err, ErrNotLocked) {
		t.Errorf("unlock of unlocked store = %v, want ErrNotLocked", err)
	}
	if err := s.lock(true); err != nil {
		t.Fatalf("lock: %v", err)
	}
	if err := s.unlock(true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if err := s.unlock(true); !errors.Is(err, ErrNotLocked) {
		t.Errorf("second unlock = %v, want ErrNotLocked", err)
	}

	// The store may be re-locked after an unlock cycle.
	if err := s.lock(true); err != nil {
		t.Fatalf("re-lock: %v", err)
	}
	if err := s.unlock(true); err != nil {
		t.Fatalf("re-unlock: %v", err)
	}
}

// TestSeparateInstancesSerialize pins the concurrency contract concurrent
// users (DHCP handlers vs Reconcile, daemon vs CLI) rely on: two Store
// instances over the same path are separate open file descriptions, so a
// second instance's lock does not report ErrAlreadyLocked — it waits on
// the kernel flock until the holder releases.
func TestSeparateInstancesSerialize(t *testing.T) {
	s1, path := newTestDataStore(t, 1)
	s2 := &Store[testData]{Path: path}

	if err := s1.lock(true); err != nil {
		t.Fatalf("lock s1: %v", err)
	}

	locked := make(chan error, 1)
	go func() {
		locked <- s2.lock(true)
	}()

	select {
	case err := <-locked:
		t.Fatalf("s2.lock() = %v while s1 holds the flock, want a blocking wait", err)
	case <-time.After(50 * time.Millisecond):
	}

	if err := s1.unlock(false); err != nil {
		t.Fatalf("unlock s1: %v", err)
	}

	select {
	case err := <-locked:
		if err != nil {
			t.Fatalf("s2.lock() after s1.unlock() = %v, want nil", err)
		}
		if err := s2.unlock(false); err != nil {
			t.Fatalf("unlock s2: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("s2.lock() did not complete after s1 released the flock")
	}
}

// TestRewriteInPlace pins the write-back mechanics: unlock must truncate and
// rewrite the locked inode, never append. An appended second document would
// be invisible to the next load (which decodes the first one) — mutations
// silently lost, the file growing forever.
func TestRewriteInPlace(t *testing.T) {
	s, path := newTestDataStore(t, 1)

	if err := s.lock(true); err != nil {
		t.Fatalf("lock: %v", err)
	}
	s.Data.N = 42
	if err := s.unlock(true); err != nil {
		t.Fatalf("unlock: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	var v testData
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if v.N != 42 {
		t.Errorf("reloaded N = %d, want 42", v.N)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		t.Errorf("file holds more than one document, second decode = %v", err)
	}
}

// TestUnlockUnmodifiedSkipsWriteBack pins the read path: an unmodified
// unlock must leave the file byte-identical — no rewrite, and mutations to
// Data are discarded. The byte comparison catches a rewrite even of
// unchanged content (Encode appends a newline json.Marshal does not): with
// file watchers (inotify) consuming the store, a read that rewrites would
// retrigger them and feed back into the reconcile that caused the read.
func TestUnlockUnmodifiedSkipsWriteBack(t *testing.T) {
	s, path := newTestDataStore(t, 1)

	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if err := s.lock(false); err != nil {
		t.Fatalf("lock: %v", err)
	}
	s.Data.N = 42
	if err := s.unlock(false); err != nil {
		t.Fatalf("unlock: %v", err)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("unmodified unlock rewrote the store: %q -> %q", before, after)
	}

	if err := s.lock(false); err != nil {
		t.Fatalf("re-lock: %v", err)
	}
	if s.Data.N != 1 {
		t.Errorf("discarded mutation persisted: N = %d, want 1", s.Data.N)
	}
	if err := s.unlock(false); err != nil {
		t.Fatalf("unlock: %v", err)
	}
}

// TestFailedLoadLeavesFileUntouched: a store that fails to decode is unusable
// but must be left byte-identical on disk (and released — retrying must fail
// identically instead of blocking on a leaked flock).
func TestFailedLoadLeavesFileUntouched(t *testing.T) {
	s, path := newTestDataStore(t, 2)

	corrupt := []byte("{corrupt")
	if err := os.WriteFile(path, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}

	for i := range 2 {
		if err := s.lock(false); err == nil {
			t.Fatalf("lock #%d of corrupt store: expected error, got nil", i)
		}
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, corrupt) {
		t.Errorf("corrupt file modified by failed load: %q", got)
	}
}
