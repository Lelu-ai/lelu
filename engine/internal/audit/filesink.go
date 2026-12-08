package audit

// A file destination for the audit log (LELU_AUDIT_LOG_PATH).
//
// By default the engine writes audit events to stdout. That is fine when
// stdout goes straight to a file, and fragile when something sits in between:
// a wrapper that relays stdout can mix it with log lines or lose the end of it
// on shutdown. A FileSink lets the engine write the events itself, to a file
// it has opened and locked.

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// EnvLogPath names the file the engine writes audit events to. Unset, events
// go to stdout.
const EnvLogPath = "LELU_AUDIT_LOG_PATH"

// ErrFileInUse is returned by OpenFileSink when another process holds the
// lock on the file. Two engines must not share an audit file: each keeps its
// own chain, and a file holding two chains cannot be verified.
var ErrFileInUse = errors.New("the file is locked by another process; each engine needs its own audit log file")

// errLockUnsupported is returned by lockFile on platforms where this package
// has no file lock. OpenFileSink treats it as "opened, not locked".
var errLockUnsupported = errors.New("file locking is not supported on this platform")

// FileSink is an append-only audit destination backed by a file.
type FileSink struct {
	f        *os.File
	path     string
	locked   bool
	existing int64
}

// OpenFileSink opens path for appending, creating it with mode 0600 if it
// does not exist, and takes an exclusive advisory lock on it. An existing
// file is never truncated: the chain continues across restarts, so the file
// does too.
//
// If another process holds the lock, the error wraps ErrFileInUse. On a
// platform without lock support the file is still opened and Locked reports
// false, so the caller can warn.
//
// If the file already has content that does not end in a newline, a previous
// writer stopped in the middle of a line. A newline is appended first, so the
// next event starts on a line of its own.
func OpenFileSink(path string) (*FileSink, error) {
	if path == "" {
		return nil, errors.New("audit log path is empty")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	s := &FileSink{f: f, path: path}
	switch err := lockFile(f); {
	case err == nil:
		s.locked = true
	case errors.Is(err, errLockUnsupported):
		// Opened without a lock; the caller warns.
	default:
		_ = f.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if st, err := f.Stat(); err == nil {
		s.existing = st.Size()
	}
	if s.existing > 0 && !endsWithNewline(path, s.existing) {
		if _, err := f.Write([]byte{'\n'}); err != nil {
			_ = s.Close()
			return nil, fmt.Errorf("%s: completing an unfinished last line: %w", path, err)
		}
	}
	return s, nil
}

// endsWithNewline reports whether the file's last byte is a newline. A file
// that cannot be read is reported as ending in one, so nothing is added to it.
func endsWithNewline(path string, size int64) bool {
	r, err := os.Open(path)
	if err != nil {
		return true
	}
	last := make([]byte, 1)
	_, err = r.ReadAt(last, size-1)
	_ = r.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		return true
	}
	return last[0] == '\n'
}

// Write appends p to the file.
func (s *FileSink) Write(p []byte) (int, error) { return s.f.Write(p) }

// Sync flushes the file to stable storage. The Writer calls it after every
// batch.
func (s *FileSink) Sync() error { return s.f.Sync() }

// Close releases the lock and closes the file.
func (s *FileSink) Close() error {
	if s.locked {
		_ = unlockFile(s.f)
		s.locked = false
	}
	return s.f.Close()
}

// Path returns the path the sink was opened with.
func (s *FileSink) Path() string { return s.path }

// Locked reports whether the sink holds an exclusive lock on the file.
func (s *FileSink) Locked() bool { return s.locked }

// ExistingBytes is the size the file had when it was opened. Zero means the
// file was new or empty.
func (s *FileSink) ExistingBytes() int64 { return s.existing }
