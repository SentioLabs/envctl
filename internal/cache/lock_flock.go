//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package cache

import (
	"errors"
	"os"
	"syscall"
	"time"
)

const (
	// lockPoll is how often lockFile retries a held lock.
	lockPoll = 10 * time.Millisecond
	// lockFilePerm is the lock file's mode. It holds no data.
	lockFilePerm = 0o600
)

// lockFile takes an exclusive flock on path, waiting up to lockWait for
// another process to release it. It reports false and returns a no-op unlock
// when the file can't be opened or the lock stays held, so a stuck process
// can't hang the cache.
func lockFile(path string) (unlock func(), locked bool) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, lockFilePerm)
	if err != nil {
		return func() {}, false
	}
	fd := int(f.Fd())

	deadline := time.Now().Add(lockWait)
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(fd, syscall.LOCK_UN)
				_ = f.Close()
			}, true
		}
		retry := errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR)
		if !retry || time.Now().After(deadline) {
			_ = f.Close()
			return func() {}, false
		}
		time.Sleep(lockPoll)
	}
}
