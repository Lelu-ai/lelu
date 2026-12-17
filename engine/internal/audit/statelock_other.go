//go:build !windows

package audit

import (
	"errors"
	"os"
)

// openLocked opens path and takes an exclusive lock on it. Where there is no
// file lock (see lockFile) the file is opened without one.
func openLocked(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	switch err := lockFile(f); {
	case err == nil, errors.Is(err, errLockUnsupported):
		return f, nil
	case errors.Is(err, ErrFileInUse):
		_ = f.Close()
		return nil, ErrStateInUse
	default:
		_ = f.Close()
		return nil, err
	}
}
