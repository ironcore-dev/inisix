// SPDX-FileCopyrightText: Contributors to the IronCore project
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
)

// ErrNotLocked is the error returned by Unlock when the Store is not locked.
var ErrNotLocked = errors.New("flock: not locked")

type Store[T any] struct {
	Path     string
	Data     *T
	Validate func(*T) error

	mu   sync.Mutex
	file *os.File
}

func NewStore[T any](path string) (*Store[T], error) {
	return &Store[T]{
		Path: path,
	}, nil
}

func (s *Store[T]) lock(write bool) (err error) {
	s.mu.Lock()
	defer func() {
		if err != nil {
			s.abort()
		}
	}()

	var flags int
	if write {
		flags = os.O_RDWR
	} else {
		flags = os.O_RDONLY
	}

	s.file, err = os.OpenFile(s.Path, flags, 0o660)
	if err != nil {
		return fmt.Errorf("flock %s: lock: %w", s.Path, err)
	}

	for {
		err = syscall.Flock(int(s.file.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("flock %s: lock: %w", s.Path, err)
	}

	s.Data = new(T)
	if err := json.NewDecoder(s.file).Decode(s.Data); err != nil {
		return fmt.Errorf("store %s: load: %w", s.Path, err)
	}
	if s.Validate == nil {
		return nil
	}

	err = s.Validate(s.Data)
	if err != nil {
		return fmt.Errorf("store %s: load: %w", s.Path, err)
	}

	return nil
}

// abort releases the flock and fd after a failed load inside lock. Unlike
// unlock it writes nothing back: partial or corrupt on-disk state stays
// exactly as found for the operator to inspect. It must only be called while
// holding s.mu which it will then release.
func (s *Store[T]) abort() {
	f := s.file
	s.file = nil
	s.Data = nil
	if f != nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
	s.mu.Unlock()
}

func (s *Store[T]) unlock(modified bool) (err error) {
	if s.file == nil {
		return ErrNotLocked
	}

	f := s.file
	data := s.Data
	s.file = nil
	s.Data = nil

	defer func() {
		// Closing the file release the lock associated with the file
		// descriptor.
		err = errors.Join(err, f.Close())
		s.mu.Unlock()
	}()

	if !modified {
		return nil
	}

	err = f.Truncate(0)
	if err != nil {
		return err
	}
	_, err = f.Seek(0, io.SeekStart)
	if err != nil {
		return err
	}

	return json.NewEncoder(f).Encode(data)
}
