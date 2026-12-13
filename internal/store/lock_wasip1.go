package store

import (
	"os"
	"syscall"
)

// WASI Preview 1 has no flock. A host must explicitly supply these imports.
// For a private in-memory mount the host holds the outer transaction from
// before loading the files until after commit. See docs/api/stdio.md.
const (
	lockShared    = 1
	lockExclusive = 2
)

//go:wasmimport tasks lock
func hostLock(fd, mode int32) int32

//go:wasmimport tasks unlock
func hostUnlock(fd int32)

func acquireLock(file *os.File, how int) error {
	if hostLock(int32(file.Fd()), int32(how)) != 1 {
		return syscall.EACCES
	}
	return nil
}

func releaseLock(file *os.File) {
	clearLockHolder(file)
	hostUnlock(int32(file.Fd()))
}
