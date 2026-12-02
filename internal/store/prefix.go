// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"os"
	"slices"
)

// PrefixStorePath is the file of the prefix store: INISIX_PREFIX_STORE
// if set, /var/lib/inisix/prefix.json otherwise.
func PrefixPath() string {
	p := os.Getenv("INISIX_PREFIX_STORE")
	if p != "" {
		return p
	}

	return "/var/lib/inisix/prefixes.json"
}

type PrefixStore struct {
	Store[prefixState]
}

func LoadPrefix(path string) (*PrefixStore, error) {
	return &PrefixStore{
		Store: Store[prefixState]{
			Path:     path,
			Validate: validatePrefixState,
		},
	}, nil
}

func CreatePrefix(path string, prefix netip.Prefix, size int) (_ *PrefixStore, err error) {
	err = divisiblePrefixSize(prefix, size)
	if err != nil {
		return nil, err
	}

	p := &PrefixStore{
		Store: Store[prefixState]{
			Data: &prefixState{
				// Ensure we wrap to 0 on the first element.
				LastId:     math.MaxUint64,
				Prefix:     prefix,
				PrefixSize: size,
			},
			Path:     path,
			Validate: validatePrefixState,
		},
	}

	// Operating on the file directly without holdind the lock is unsafe, but
	// since we are just now creating it we are guaranteed to be the only ones
	// using it.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o660)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()

	err = json.NewEncoder(f).Encode(p.Data)
	if err != nil {
		return nil, err
	}

	return p, nil
}

type Prefix struct {
	// Prefix assigned.
	Prefix netip.Prefix `json:"prefix"`
	// Link the prefix is assigned to. Used to discover dead prefixes and clean
	// them up.
	Link string `json:"link"`
	// Hostname of the guest, announced via DHCPv6.
	Hostname string `json:"hostname,omitempty"`
}

type prefixState struct {
	// LastId of the prefix that was allocated previously. This is not an
	// index in the Prefixes slices but rather the id of the prefix. By storing
	// the identity of the last prefix allocated we ensure we can cleanly
	// continue even if the item was already freed again and is no longer
	// available in the list of prefixes.
	LastId uint64
	// Prefix from which sub-prefixes can be allocated.
	Prefix netip.Prefix
	// PrefixSize with which this store was initialized. Changing the prefix
	// size of an existing store is not supported. This the number of bits which
	// will be allocated to each tap device.
	PrefixSize int
	// Prefixes allocated already.
	Prefixes []Prefix
}

// Allocate a prefix from the range of available prefixes. Idempotent, multiple
// calls for the same name will return the same prefix, updating the announced
// hostname of an existing allocation.
func (s *PrefixStore) Allocate(name, hostname string) (p netip.Prefix, err error) {
	err = s.lock(true)
	if err != nil {
		return netip.Prefix{}, err
	}
	defer func() { err = errors.Join(err, s.unlock(true)) }()

	p, err = s.Data.allocate(name, hostname)
	if err != nil {
		return netip.Prefix{}, err
	}

	return p, nil
}

func (s *PrefixStore) Free(name string) error {
	err := s.lock(true)
	if err != nil {
		return err
	}

	changed := false
	s.Data.Prefixes = slices.DeleteFunc(s.Data.Prefixes, func(e Prefix) bool {
		if e.Link == name {
			changed = true
			return true
		} else {
			return false
		}
	})

	return s.unlock(changed)
}

// Get returns the allocation record of the given name, or nil if no such
// allocation exists.
func (s *PrefixStore) Get(name string) (_ *Prefix, err error) {
	err = s.lock(false)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, s.unlock(false)) }()

	for _, p := range s.Data.Prefixes {
		if p.Link == name {
			return &p, nil
		}
	}

	return nil, nil
}

func (s *PrefixStore) Dump() (_ []Prefix, err error) {
	err = s.lock(false)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, s.unlock(false)) }()

	return slices.Clone(s.Data.Prefixes), nil
}

func (s *prefixState) allocate(name, hostname string) (netip.Prefix, error) {
	for i, p := range s.Prefixes {
		if p.Link == name {
			s.Prefixes[i].Hostname = hostname
			return p.Prefix, nil
		}
	}

	field := s.PrefixSize - s.Prefix.Bits()
	capacity := uint64(1) << field // field is guaranteed to be <64

	// Walk the ring from the cursor onwards. On a virgin store LastId is
	// MaxUint64 and the increment wraps to 0 (unsigned overflow is defined
	// mod 2^n), so the first candidate is the first sub-prefix; on a drained
	// store the cursor resumes mid-ring and reuse-late holds. The walk
	// generates only candidates < capacity, so the sentinel can never be
	// mistaken for a completed circle.
	var np netip.Prefix
	id := s.LastId
	for {
		id++

		// Wrap around at capacity to ensure we never try to generate a prefix
		// out of bounds.
		if id >= capacity {
			id = 0
		}

		np = prefixAt(s.Prefix, s.PrefixSize, id)
		if !slices.ContainsFunc(s.Prefixes, func(e Prefix) bool { return e.Prefix == np }) {
			break
		}

		if id == s.LastId {
			return netip.Prefix{}, fmt.Errorf("prefix-store: exhausted")
		}
	}

	s.LastId = id

	i, _ := slices.BinarySearchFunc(s.Prefixes, np, func(e Prefix, t netip.Prefix) int {
		return e.Prefix.Addr().Compare(t.Addr())
	})
	s.Prefixes = slices.Insert(s.Prefixes, i, Prefix{
		Prefix:   np,
		Link:     name,
		Hostname: hostname,
	})

	return np, nil
}

// BindingAddr derives the guest's primary address from a delegated prefix:
// the first address inside it, stepping over the base address (subnet-router
// anycast). For a /128 the base address is the only choice.
func BindingAddr(prefix netip.Prefix) netip.Addr {
	if prefix.Bits() == 128 {
		return prefix.Addr()
	}
	return prefix.Addr().Next()
}

// prefixAt derives the i-th sub-prefix of the given size within base.
//
// The derivation is 128-bit unsigned addition: base + i<<(128-size), so the
// result is canonical for every valid i and membership of any candidate can
// be tested by plain equality, no prefix-to-index inverse is ever needed.
//
// base and size must have been validated by divisiblePrefixSize (which runs
// at store creation and on every load); prefixAt does not re-check them. It
// panics if i does not fit the index space (size - base.Bits() bits): for a
// validated store that can only mean a bug in the caller's walk, and for
// invalid configurations (field >= 64) the shift degenerates to 0, so every
// i panics instead of silently misallocating.
func prefixAt(base netip.Prefix, size int, i uint64) netip.Prefix {
	field := size - base.Bits()
	if i >= 1<<field {
		panic(fmt.Errorf("prefix-store: out of bounds prefix allocation"))
	}

	// Add i<<(128-size) to the masked base as two 64-bit limbs, so index
	// fields crossing the hi/lo boundary (size < 64) work as well. For any
	// in-space i the carry path is unreachable: a masked base has zero host
	// bits and i fits exactly into its field.
	a := base.Masked().Addr().As16()
	hi := binary.BigEndian.Uint64(a[:8])
	lo := binary.BigEndian.Uint64(a[8:])

	if shift := uint(128 - size); shift >= 64 {
		hi += i << (shift - 64)
	} else {
		nlo := lo + (i << shift)
		if nlo < lo {
			hi++ // carry out of the low limb
		}
		lo = nlo
		hi += i >> (64 - shift) // bits of i landing in the high limb
	}

	binary.BigEndian.PutUint64(a[:8], hi)
	binary.BigEndian.PutUint64(a[8:], lo)
	return netip.PrefixFrom(netip.AddrFrom16(a), size)
}

// validatePrefixState is the store validation hook: the header is checked
// on every load, so a hand-edited or torn file fails loudly instead of
// misallocating.
func validatePrefixState(s *prefixState) error {
	return divisiblePrefixSize(s.Prefix, s.PrefixSize)
}

func divisiblePrefixSize(prefix netip.Prefix, size int) error {
	if !prefix.IsValid() {
		return fmt.Errorf("prefix-store: invalid prefix")
	}
	if size > 128 {
		return fmt.Errorf("prefix-store: invalid prefix size %d, must be <=128", size)
	}
	field := size - prefix.Bits()
	if field <= 0 {
		return fmt.Errorf("prefix-store: %s cannot be subdivided into /%d prefixes", prefix, size)
	}
	// In Go, shifting a 64bit integer by 64 is defined as being equal to 0.
	// Since we rely on bit shifting in all sorts of places we restrict the
	// maximum field size to 63 to eliminate all the edge cases that brings with
	// it. Can be lifted later, but only with proper fixes to the code.
	if field >= 64 {
		return fmt.Errorf("prefix-store: maximum field supported is 63, currently %d", field)
	}
	return nil
}
