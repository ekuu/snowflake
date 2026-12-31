//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd || windows)

package file

import (
	"errors"
	"os"
)

// Fail closed on platforms without a supported exclusive lock.
func lockFile(string) (*os.File, error) { return nil, errors.ErrUnsupported }

func replaceFile(string, string) error { return errors.ErrUnsupported }
