//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows

package file

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

func openStorage(t *testing.T, path string) *storage {
	t.Helper()
	s, err := NewStorage(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func checkTimestamp(t *testing.T, s *storage, want int64) {
	t.Helper()
	got, err := s.Get()
	if err != nil || got != want {
		t.Fatalf("Get() = (%d, %v), want (%d, nil)", got, err, want)
	}
}

func TestStorageLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "时间.dat")
	s := openStorage(t, path)
	checkTimestamp(t, s, 0)
	for _, v := range []int64{1234567891234, 12} {
		if err := s.Save(v); err != nil {
			t.Fatal(err)
		}
		checkTimestamp(t, s, v)
		checkTimestamp(t, s, v)
	}
	if err := s.Save(-1); err == nil {
		t.Fatal("Save accepted a negative timestamp")
	}
	checkTimestamp(t, s, 12)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Get on closed storage returned %v", err)
	}
	if err := s.Save(13); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Save on closed storage returned %v", err)
	}
	checkTimestamp(t, openStorage(t, path), 12)
}

func TestStorageExistingFiles(t *testing.T) {
	for _, record := range []string{"123456", "", "-1", "bad", "9223372036854775808", "000000000000000000001"} {
		t.Run("record="+record, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "time")
			if err := os.WriteFile(path, []byte(record), 0600); err != nil {
				t.Fatal(err)
			}
			s := openStorage(t, path)
			if record == "123456" {
				checkTimestamp(t, s, 123456)
			} else if _, err := s.Get(); err == nil {
				t.Fatalf("accepted malformed timestamp %q", record)
			}
		})
	}
}

func TestStorageExclusive(t *testing.T) {
	const key = "SNOWFLAKE_TEST_LOCK_PATH"
	if path := os.Getenv(key); path != "" {
		if s, err := NewStorage(path); err == nil {
			s.Close()
			t.Fatal("second process acquired the lock")
		}
		return
	}
	path := filepath.Join(t.TempDir(), "time")
	owner := openStorage(t, path)
	if err := owner.Save(42); err != nil {
		t.Fatal(err)
	}
	if s, err := NewStorage(path); err == nil {
		s.Close()
		t.Fatal("second handle acquired the lock")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestStorageExclusive$")
	cmd.Env = append(os.Environ(), key+"="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("concurrent open: %v\n%s", err, out)
	}
	if err := owner.Close(); err != nil {
		t.Fatal(err)
	}
	checkTimestamp(t, openStorage(t, path), 42)
}

func TestStorageFailedReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "time")
	s := openStorage(t, path)
	// Simulate the destination becoming unavailable after opening storage.
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(42); err == nil {
		t.Fatal("Save did not report replacement failure")
	}
	if files, err := filepath.Glob(filepath.Join(dir, ".snowflake-*")); err != nil || len(files) != 0 {
		t.Fatalf("temporary files after failed Save: %v, %v", files, err)
	}
}

func TestStorageConcurrentUse(t *testing.T) {
	s := openStorage(t, filepath.Join(t.TempDir(), "time"))
	var wg sync.WaitGroup
	for i := 1; i <= 8; i++ {
		wg.Add(1)
		go func(v int64) {
			defer wg.Done()
			if err := s.Save(v); err != nil {
				t.Error(err)
				return
			}
			if got, err := s.Get(); err != nil || got < 1 || got > 8 {
				t.Errorf("concurrent Get() = %d, %v", got, err)
			}
		}(int64(i))
	}
	wg.Wait()
}
func TestStorageEmptyPath(t *testing.T) {
	if _, err := NewStorage(""); !errors.Is(err, os.ErrInvalid) {
		t.Fatalf("NewStorage with an empty path returned %v", err)
	}
}
