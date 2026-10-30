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

// ErrAlreadyLocked is the error returned by Lock when the flock is
// already held by this object.
var ErrAlreadyLocked = errors.New("flock: already locked")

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
	defer s.mu.Unlock()

	if s.file != nil {
		return ErrAlreadyLocked
	}

	var flags, how int
	if write {
		flags, how = os.O_RDWR, syscall.LOCK_EX
	} else {
		flags, how = os.O_RDONLY, syscall.LOCK_SH
	}

	f, err := os.OpenFile(s.Path, flags, 0o660)
	if err != nil {
		return fmt.Errorf("flock %s: lock: %w", s.Path, err)
	}

	for {
		err = syscall.Flock(int(f.Fd()), how)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("flock %s: lock: %w", s.Path, err)
	}

	s.file = f
	s.Data = new(T)
	if err := json.NewDecoder(f).Decode(s.Data); err != nil {
		s.abort()
		return fmt.Errorf("store %s: load: %w", s.Path, err)
	}
	if s.Validate == nil {
		return nil
	}

	err = s.Validate(s.Data)
	if err != nil {
		s.abort()
		return fmt.Errorf("store %s: load: %w", s.Path, err)
	}

	return nil
}

// abort releases the flock and fd after a failed load inside lock. Unlike
// unlock it writes nothing back: partial or corrupt on-disk state stays
// exactly as found for the operator to inspect.
func (s *Store[T]) abort() {
	f := s.file
	s.file = nil
	s.Data = nil
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

func (s *Store[T]) unlock(modified bool) (err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.file == nil {
		return ErrNotLocked
	}

	f := s.file
	data := s.Data
	s.file = nil
	s.Data = nil

	defer func() {
		err = errors.Join(err, f.Close())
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
