//go:build !wasip1

package store

import (
	"errors"
	"os"
	"syscall"
	"time"
)

const (
	lockExclusive = syscall.LOCK_EX
	lockShared    = syscall.LOCK_SH
)

func acquireLock(file *os.File, how int) error {
	deadline := time.Now().Add(lockWaitTimeout)
	backoff := lockBackoffMin
	fd := int(file.Fd())
	for {
		err := tryLock(fd, how)
		if err == nil {
			return nil
		}
		if !isLockBusy(err) {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return readLockTimeout(file)
		}
		if backoff > remaining {
			backoff = remaining
		}
		time.Sleep(backoff)
		backoff *= 2
		if backoff > lockBackoffMax {
			backoff = lockBackoffMax
		}
	}
}

func tryLock(fd int, how int) error {
	for {
		err := syscall.Flock(fd, how|syscall.LOCK_NB)
		if err == syscall.EINTR {
			continue
		}
		return err
	}
}

func releaseLock(file *os.File) {
	clearLockHolder(file)
	fd := int(file.Fd())
	for {
		err := syscall.Flock(fd, syscall.LOCK_UN)
		if err == syscall.EINTR {
			continue
		}
		return
	}
}

func isLockBusy(err error) bool {
	return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
}
