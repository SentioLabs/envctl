//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

//nolint:testpackage // lockFile is unexported
package cache

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// shortLockWait makes a held lock give up quickly.
func shortLockWait(t *testing.T) {
	t.Helper()
	saved := lockWait
	lockWait = 50 * time.Millisecond
	t.Cleanup(func() { lockWait = saved })
}

// flock locks belong to an open file, so two opens in one process contend
// the same way two envctl processes do.
func TestLockFile_ExcludesOtherHolders(t *testing.T) {
	shortLockWait(t)
	path := filepath.Join(t.TempDir(), keyringLockName)

	unlock, locked := lockFile(path)
	require.True(t, locked)

	start := time.Now()
	unlockOther, lockedOther := lockFile(path)
	unlockOther()
	assert.False(t, lockedOther, "a second holder must not get the lock")
	assert.GreaterOrEqual(t, time.Since(start), lockWait, "it waits for the holder first")

	unlock()
	unlockAgain, lockedAgain := lockFile(path)
	defer unlockAgain()
	assert.True(t, lockedAgain, "the lock is free once released")
}

// A lock file that can't be created must not block the cache.
func TestLockFile_MissingDirDoesNotLock(t *testing.T) {
	unlock, locked := lockFile(filepath.Join(t.TempDir(), "missing", keyringLockName))
	unlock()
	assert.False(t, locked)
}

// A keyring write waits for another process that holds the index lock.
func TestKeyringBackend_SetWaitsForIndexLock(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	keyring.MockInit()
	shortLockWait(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(keyringLockPath()), dirPerm))

	unlock, locked := lockFile(keyringLockPath())
	require.True(t, locked)
	defer unlock()

	start := time.Now()
	require.NoError(t, (&KeyringBackend{}).Set("k", testEntry()))
	assert.GreaterOrEqual(t, time.Since(start), lockWait)
}

// The file backend shares the cache dir, and its Clear must not delete a
// lock another process holds.
func TestFileBackend_ClearKeepsKeyringLock(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	keyring.MockInit()
	require.NoError(t, (&KeyringBackend{}).Set("k", testEntry()))

	fb, err := NewFileBackend(GetCacheDir())
	require.NoError(t, err)
	require.NoError(t, fb.Set("k", testEntry()))
	require.NoError(t, fb.Clear())

	_, err = os.Stat(keyringLockPath())
	require.NoError(t, err)
	stats, err := fb.Stats()
	require.NoError(t, err)
	assert.Zero(t, stats.EntryCount)
}
