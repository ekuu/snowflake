// Package file persists the logical timestamp reserved by one snowflake node.
package file

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

type storage struct {
	mu   sync.Mutex
	path string
	lock *os.File
}

// NewStorage opens a decimal timestamp file for one node, creating it with
// value 0 if it does not exist. Keep the storage open until the node stops.
// The companion .lock file must not be removed, even when it appears empty.
func NewStorage(path string) (*storage, error) {
	if path == "" {
		return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrInvalid}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// The data file is replaced on every save. Lock a stable file instead.
	lock, err := lockFile(path + ".lock")
	if err != nil {
		return nil, fmt.Errorf("lock storage %q: %w", path, err)
	}
	s := &storage{path: path, lock: lock}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		err = s.Save(0)
	case err == nil && !info.Mode().IsRegular():
		err = fmt.Errorf("storage %q is not a regular file", path)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *storage) Get() (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return 0, os.ErrClosed
	}
	f, err := os.Open(s.path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	// A non-negative int64 fits in 19 digits. Read one more to detect
	// oversized records without loading an arbitrarily large file.
	b, err := io.ReadAll(io.LimitReader(f, 20))
	if err != nil {
		return 0, err
	}
	t, err := strconv.ParseUint(string(b), 10, 63)
	if err != nil || len(b) > 19 {
		return 0, fmt.Errorf("invalid timestamp in %q", s.path)
	}
	return int64(t), nil
}

// Save flushes the complete new record before replacing the previous one.
func (s *storage) Save(t int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return os.ErrClosed
	}
	if t < 0 {
		return fmt.Errorf("invalid negative timestamp %d", t)
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), ".snowflake-*")
	if err != nil {
		return err
	}
	_, err = f.WriteString(strconv.FormatInt(t, 10))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = replaceFile(f.Name(), s.path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// Close releases the exclusive lock. It is safe to call more than once.
func (s *storage) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return nil
	}
	err := s.lock.Close()
	s.lock = nil
	return err
}
