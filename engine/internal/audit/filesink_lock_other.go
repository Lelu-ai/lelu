//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd)

package audit

import "os"

// lockFile is not implemented on this platform (Windows among them). The
// audit file is opened without a lock and the engine logs a warning at
// startup. Nothing stops a second engine from being pointed at the same file,
// so the operator has to.
func lockFile(*os.File) error { return errLockUnsupported }

func unlockFile(*os.File) error { return nil }
