// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func newTestStore(t *testing.T, base string, size int) (*PrefixStore, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prefixes.json")
	s, err := CreatePrefix(path, netip.MustParsePrefix(base), size)
	if err != nil {
		t.Fatalf("CreatePrefixStore(%s, %d): %v", base, size, err)
	}
	return s, path
}

// reload returns a fresh handle to the store at path. State is loaded lazily
// on every operation, so construction alone touches nothing.
func reload(t *testing.T, path string) *PrefixStore {
	t.Helper()
	s, err := LoadPrefix(path)
	if err != nil {
		t.Fatalf("LoadPrefixStore: %v", err)
	}
	return s
}

// state returns a snapshot of the persisted state. It takes a full lock
// cycle, so it also exercises the reload-and-validate path.
func state(t *testing.T, s *PrefixStore) prefixState {
	t.Helper()
	if err := s.lock(false); err != nil {
		t.Fatalf("lock: %v", err)
	}
	st := *s.Data
	if err := s.unlock(false); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	return st
}

// --- prefixAt -------------------------------------------------------------

func TestPrefixAt(t *testing.T) {
	for _, tc := range []struct {
		base string
		size int
		i    uint64
		want string
	}{
		{"fd00::/64", 112, 0, "fd00::/112"},
		{"fd00::/64", 112, 1, "fd00::1:0/112"},
		{"fd00::/64", 112, 0xffff, "fd00::ffff:0/112"},
		{"fd00::/64", 112, 1<<48 - 1, "fd00::ffff:ffff:ffff:0/112"},
		// Index field crossing the hi/lo limb boundary (size < 64).
		{"2001:db8::/48", 80, 0x00010001, "2001:db8:0:1:1::/80"},
		// Unmasked base is canonicalized first.
		{"fd00::de:ad/64", 112, 1, "fd00::1:0/112"},
	} {
		p := prefixAt(netip.MustParsePrefix(tc.base), tc.size, tc.i)
		if got := p.String(); got != tc.want {
			t.Errorf("prefixAt(%s, %d, %d) = %s, want %s", tc.base, tc.size, tc.i, got, tc.want)
		}
		if p != p.Masked() {
			t.Errorf("prefixAt(%s, %d, %d) = %s is not canonical", tc.base, tc.size, tc.i, p)
		}
	}
}

func TestPrefixAtPanicsOutOfBounds(t *testing.T) {
	for _, tc := range []struct {
		base string
		size int
		i    uint64
	}{
		{"fd00::/64", 112, 1 << 48}, // one past the last valid index
		{"fd00::/64", 65, 2},        // capacity is 2
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("prefixAt(%s, %d, %d): expected panic", tc.base, tc.size, tc.i)
				}
			}()
			prefixAt(netip.MustParsePrefix(tc.base), tc.size, tc.i)
		}()
	}
}

// --- creation and validation ----------------------------------------------

func TestCreatePrefixStore(t *testing.T) {
	// OpenFile applies the process umask to the requested mode.
	umask := syscall.Umask(0)
	syscall.Umask(umask)

	s, path := newTestStore(t, "fd00::/64", 112)
	if s.Data.LastId != 1<<64-1 { // MaxUint64 sentinel
		t.Errorf("virgin store LastId = %d, want MaxUint64", s.Data.LastId)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	wantPerm := os.FileMode(0o660 &^ umask)
	if perm := fi.Mode().Perm(); perm != wantPerm {
		t.Errorf("store file mode = %o, want %o", perm, wantPerm)
	}

	// Header round-trips through the file.
	st := state(t, reload(t, path))
	if st.Prefix != s.Data.Prefix || st.PrefixSize != s.Data.PrefixSize || st.LastId != s.Data.LastId {
		t.Errorf("reloaded header = %+v, want %+v", st, *s.Data)
	}
}

func TestCreatePrefixStoreValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		base netip.Prefix
		size int
	}{
		{"invalid base", netip.Prefix{}, 112},
		{"size too large", netip.MustParsePrefix("fd00::/64"), 129},
		{"equal to base", netip.MustParsePrefix("fd00::/64"), 64},
		{"smaller than base", netip.MustParsePrefix("fd00::/64"), 48},
		{"field exceeds 63 bits", netip.MustParsePrefix("fd00::/64"), 128},
	} {
		_, err := CreatePrefix(filepath.Join(t.TempDir(), "prefixes.json"), tc.base, tc.size)
		if err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
}

func TestLoadErrorsSurfaceAtFirstUse(t *testing.T) {
	// Load is lazy: constructing a handle never touches the file system.
	// Every failure surfaces at the first operation instead.
	missing := filepath.Join(t.TempDir(), "missing", "prefixes.json")
	s, err := LoadPrefix(missing)
	if err != nil {
		t.Fatalf("LoadPrefixStore(missing dir): %v", err)
	}
	if _, err := s.Allocate("tap0", ""); err == nil {
		t.Error("Allocate on store in missing dir: expected error, got nil")
	}

	// Store never initialized (empty file): operations must fail, not
	// silently mint a fresh store. Notably the zero-value state must NOT
	// be written back over the file.
	empty := filepath.Join(t.TempDir(), "prefixes.json")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s = reload(t, empty)
	if _, err := s.Allocate("tap0", ""); err == nil {
		t.Error("Allocate on uninitialized store: expected error, got nil")
	}
	if fi, err := os.Stat(empty); err != nil || fi.Size() != 0 {
		t.Errorf("failed load wrote %d bytes into uninitialized store", fi.Size())
	}
}

func TestLoadRejectsCorruptConfig(t *testing.T) {
	s, path := newTestStore(t, "fd00::/64", 112)
	if _, err := s.Allocate("tap0", ""); err != nil {
		t.Fatalf("allocate: %v", err)
	}

	// Simulate hand-editing: bump the prefix size out of range.
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc["PrefixSize"] = 129
	raw, err = json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// The validation error surfaces at first use.
	s2 := reload(t, path)
	if _, err := s2.Allocate("tap1", ""); err == nil {
		t.Error("expected validation error on corrupt header, got nil")
	}

	// The failed load must leave the corrupt file untouched: overwriting it
	// with zero-value state would lose the live allocations.
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(raw) {
		t.Error("failed load modified the store file")
	}
}

// --- allocation -----------------------------------------------------------

func TestAllocateSequence(t *testing.T) {
	s, _ := newTestStore(t, "fd00::/64", 112)
	want := []string{"fd00::/112", "fd00::1:0/112", "fd00::2:0/112"}
	seen := map[string]bool{}
	for i, name := range []string{"tap0", "tap1", "tap2"} {
		p, err := s.Allocate(name, "")
		if err != nil {
			t.Fatalf("allocate %s: %v", name, err)
		}
		if p.String() != want[i] {
			t.Errorf("allocation #%d = %s, want %s", i, p, want[i])
		}
		seen[p.String()] = true
	}
	if len(seen) != len(want) {
		t.Errorf("duplicate prefixes handed out: %v", seen)
	}
	if st := state(t, s); st.LastId != 2 {
		t.Errorf("LastId = %d, want 2", st.LastId)
	}
}

func TestAllocateIdempotentPerName(t *testing.T) {
	s, path := newTestStore(t, "fd00::/64", 112)
	p1, err := s.Allocate("tap0", "")
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}

	// Same handle, same name: no new allocation.
	p2, err := s.Allocate("tap0", "")
	if err != nil {
		t.Fatalf("re-allocate: %v", err)
	}
	if st := state(t, s); p2 != p1 || st.LastId != 0 {
		t.Errorf("same handle: got %s (LastId %d), want %s (LastId 0)", p2, st.LastId, p1)
	}

	// Fresh handle (a retried one-shot invocation): same result, and the
	// store must still hold exactly one entry.
	s2 := reload(t, path)
	p3, err := s2.Allocate("tap0", "")
	if err != nil {
		t.Fatalf("allocate after reload: %v", err)
	}
	if p3 != p1 {
		t.Errorf("after reload: got %s, want %s", p3, p1)
	}
	if st := state(t, s2); len(st.Prefixes) != 1 {
		t.Errorf("store holds %d entries, want 1", len(st.Prefixes))
	}
}

// --- wrap around and exhaustion, exercised on tiny rings -------------------

func TestAllocateWrapAndExhaustion(t *testing.T) {
	s, _ := newTestStore(t, "fd00::/64", 65) // capacity 2
	if _, err := s.Allocate("tap0", ""); err != nil {
		t.Fatalf("allocate tap0: %v", err)
	}
	if _, err := s.Allocate("tap1", ""); err != nil {
		t.Fatalf("allocate tap1: %v", err)
	}
	_, err := s.Allocate("tap2", "")
	if err == nil || !strings.Contains(err.Error(), "exhausted") {
		t.Fatalf("third allocation: got %v, want exhaustion", err)
	}
}

func TestFreeAndReuseLate(t *testing.T) {
	s, path := newTestStore(t, "fd00::/64", 66) // capacity 4
	st := state(t, s)
	at := func(i uint64) netip.Prefix { return prefixAt(st.Prefix, st.PrefixSize, i) }
	alloc := func(name string) netip.Prefix {
		t.Helper()
		p, err := s.Allocate(name, "")
		if err != nil {
			t.Fatalf("allocate %s: %v", name, err)
		}
		return p
	}

	alloc("a")      // #0
	b := alloc("b") // #1
	alloc("c")      // #2

	if err := s.Free("b"); err != nil {
		t.Fatalf("free: %v", err)
	}

	// The freed slot #1 must NOT be reused immediately: the ring continues.
	if p := alloc("d"); p != at(3) {
		t.Errorf("reuse-late violated: d = %s, want %s", p, at(3))
	}
	// Wrapping the ring reclaims it (skipping the still-allocated #0).
	if p := alloc("e"); p != b {
		t.Errorf("wrap reuse: e = %s, want freed %s", p, b)
	}

	// Double-free and unknown names are no-ops; state on disk reflects it.
	if err := s.Free("b"); err != nil {
		t.Fatalf("double free: %v", err)
	}
	if err := s.Free("nope"); err != nil {
		t.Fatalf("free unknown: %v", err)
	}
	if st := state(t, reload(t, path)); len(st.Prefixes) != 4 {
		t.Errorf("store holds %d entries, want 4", len(st.Prefixes))
	}

	// A fully drained store resumes mid-ring; it does not reset to 0.
	for _, name := range []string{"a", "c", "d", "e"} {
		if err := s.Free(name); err != nil {
			t.Fatalf("free %s: %v", name, err)
		}
	}
	if p := alloc("f"); p == at(0) {
		t.Errorf("drained store reset to #0, want resume after LastId (%d)", state(t, s).LastId)
	}
}

// --- Get -------------------------------------------------------------------

func TestGet(t *testing.T) {
	s, path := newTestStore(t, "fd00::/64", 112)
	want, err := s.Allocate("tap0", "")
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}

	p, err := s.Get("tap0")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if p == nil || p.Prefix != want {
		t.Errorf("get = %v, want %s", p, want)
	}

	if p, err := s.Get("nope"); err != nil || p != nil {
		t.Errorf("get unknown = %v, %v; want nil, nil", p, err)
	}

	// A fresh handle sees the persisted allocation.
	p, err = reload(t, path).Get("tap0")
	if err != nil {
		t.Fatalf("get after reload: %v", err)
	}
	if p == nil || p.Prefix != want {
		t.Errorf("get after reload = %v, want %s", p, want)
	}
}

// --- hostname ---------------------------------------------------------------

func TestAllocateHostnameRoundTrip(t *testing.T) {
	s, path := newTestStore(t, "fd00::/64", 112)
	want, err := s.Allocate("tap0", "vm-a3f9")
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}

	assert := func(s *PrefixStore, hostname string) {
		t.Helper()
		rec, err := s.Get("tap0")
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if rec == nil || rec.Prefix != want || rec.Hostname != hostname {
			t.Errorf("get = %+v, want prefix %s hostname %q", rec, want, hostname)
		}
	}

	// Stored, and visible to other handles — inisixd runs in another process.
	assert(s, "vm-a3f9")
	assert(reload(t, path), "vm-a3f9")

	// A repeated ADD with a changed hostname keeps the prefix and updates
	// the announcement; an empty hostname disables it again.
	if p, err := s.Allocate("tap0", "vm-b711"); err != nil || p != want {
		t.Errorf("re-allocate = %s, %v; want %s, nil", p, err, want)
	}
	assert(reload(t, path), "vm-b711")
	if _, err := s.Allocate("tap0", ""); err != nil {
		t.Fatalf("re-allocate: %v", err)
	}
	assert(reload(t, path), "")

	if st := state(t, s); len(st.Prefixes) != 1 {
		t.Errorf("store holds %d entries, want 1", len(st.Prefixes))
	}
}

// A store written before the hostname existed carries no hostname: the
// omitempty member stays out of the JSON, loads as empty and is picked up on
// the next ADD.
func TestHostnameBackwardCompatible(t *testing.T) {
	s, path := newTestStore(t, "fd00::/64", 112)
	if _, err := s.Allocate("tap0", ""); err != nil {
		t.Fatalf("allocate: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"hostname"`) {
		t.Errorf("hostname disabled but file contains the member: %s", raw)
	}

	rec, err := reload(t, path).Get("tap0")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if rec.Hostname != "" {
		t.Errorf("hostname = %q, want empty", rec.Hostname)
	}
}

// --- BindingAddr -------------------------------------------------------------

func TestBindingAddr(t *testing.T) {
	for _, tc := range []struct {
		prefix string
		want   string
	}{
		{"fd00::/64", "fd00::1"}, // first non-zero address
		{"2001:db8:4000:100::/64", "2001:db8:4000:100::1"},
		{"fd00::/128", "fd00::"},         // the only choice
		{"fd00::beef/128", "fd00::beef"}, // /128 off the base address
	} {
		if got := BindingAddr(netip.MustParsePrefix(tc.prefix)); got.String() != tc.want {
			t.Errorf("BindingAddr(%s) = %s, want %s", tc.prefix, got, tc.want)
		}
	}
}

// --- cross-process behavior (same machine, separate handles) ----------------

func TestConcurrentAllocateDistinct(t *testing.T) {
	_, path := newTestStore(t, "2001:db8::/64", 112)

	const n = 16
	var wg sync.WaitGroup
	got := make([]netip.Prefix, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s, err := LoadPrefix(path) // one handle per "invocation"
			if err != nil {
				errs[i] = err
				return
			}
			got[i], errs[i] = s.Allocate(fmt.Sprintf("tap-%d", i), "")
		}(i)
	}
	wg.Wait()

	seen := map[netip.Prefix]bool{}
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("allocation %d: %v", i, errs[i])
		}
		seen[got[i]] = true
	}
	if len(seen) != n {
		t.Errorf("concurrent allocations produced duplicates: %v", seen)
	}

	if st := state(t, reload(t, path)); len(st.Prefixes) != n {
		t.Errorf("store holds %d entries, want %d", len(st.Prefixes), n)
	}
}
