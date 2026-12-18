package audit

// One engine per chain state file.
//
// The state file holds one chain's last hash and sequence number. Two engines
// writing it left the numbers of whichever flushed last, so a verifier given
// that file could accept the other engine's log with its end deleted
// (GHSA-mw3g-mf9x-7m37). An engine therefore claims its state file for as long
// as it runs.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrStateInUse is returned when another engine holds the chain state file.
var ErrStateInUse = errors.New("another engine is using this chain state file; each engine needs its own")

// maxStateFiles bounds the numbered files ClaimState tries.
const maxStateFiles = 64

// StateClaim is an engine's hold on a chain state file. The operating system
// drops it when the process ends, however it ends.
type StateClaim struct {
	path string
	lock *os.File
}

// Path is the claimed state file.
func (c *StateClaim) Path() string { return c.path }

// Release gives the file up. Call it only after the Writer is closed.
func (c *StateClaim) Release() error { return c.lock.Close() }

// ClaimState claims the chain state file at path, waiting up to wait for an
// engine that is shutting down to let go of it.
//
// When it stays in use and numbered is true, the next free file beside it is
// claimed instead: audit-chain-2.json, audit-chain-3.json and so on. Several
// local engines may share a directory, and each then has a chain and a
// high-water mark of its own. With numbered false the error wraps
// ErrStateInUse: the operator named this file, so using another would surprise.
func ClaimState(path string, numbered bool, wait time.Duration) (*StateClaim, error) {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	deadline := time.Now().Add(wait)
	for {
		c, err := claimOne(path)
		if err == nil || !errors.Is(err, ErrStateInUse) {
			return c, err
		}
		if !time.Now().Before(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if numbered {
		ext := filepath.Ext(path)
		stem := strings.TrimSuffix(path, ext)
		for i := 2; i <= maxStateFiles; i++ {
			c, err := claimOne(fmt.Sprintf("%s-%d%s", stem, i, ext))
			if err == nil || !errors.Is(err, ErrStateInUse) {
				return c, err
			}
		}
	}
	return nil, fmt.Errorf("%s: %w", path, ErrStateInUse)
}

// claimOne locks path+".lock". The state file itself can't carry the lock: it
// is replaced by a rename on every save.
func claimOne(path string) (*StateClaim, error) {
	f, err := openLocked(path + ".lock")
	if err != nil {
		return nil, err
	}
	return &StateClaim{path: path, lock: f}, nil
}
