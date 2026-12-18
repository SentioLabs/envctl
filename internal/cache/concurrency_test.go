//nolint:testpackage // Inspecting the keyring index requires same package
package cache

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func testEntry() *Entry {
	return &Entry{
		SecretData: map[string]string{"K": "v"},
		ExpiresAt:  time.Now().Add(time.Hour),
		CachedAt:   time.Now(),
		Version:    CacheVersion,
	}
}

// Each resolve call builds its own backend, so separate instances must not
// lose each other's index updates.
func TestKeyringBackend_ConcurrentInstancesKeepIndex(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	keyring.MockInit()
	const n = 40

	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			b := &KeyringBackend{}
			assert.NoError(t, b.Set(fmt.Sprintf("key-%d", i), testEntry()))
		})
	}
	wg.Wait()

	assert.Len(t, (&KeyringBackend{}).getIndex(), n)
}

// Get removes an expired entry from the index while other goroutines read,
// so it must hold the write lock.
func TestKeyringBackend_ConcurrentGetsOfExpiredEntries(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	keyring.MockInit()
	b := &KeyringBackend{}
	expired := testEntry()
	expired.ExpiresAt = time.Now().Add(-time.Minute)
	const n = 20
	for i := range n {
		require.NoError(t, b.Set(fmt.Sprintf("key-%d", i), expired))
	}

	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			got, err := b.Get(fmt.Sprintf("key-%d", i))
			if err != nil {
				t.Error(err)
			}
			assert.Nil(t, got)
		})
	}
	wg.Wait()

	assert.Empty(t, b.getIndex())
	stats, err := b.Stats()
	require.NoError(t, err)
	assert.Equal(t, int64(n), stats.MissCount)
}

// A reader in one instance must never see a half-written file from another.
func TestFileBackend_ConcurrentInstancesNeverTearEntries(t *testing.T) {
	dir := t.TempDir()
	writer, err := NewFileBackend(dir)
	require.NoError(t, err)
	reader, err := NewFileBackend(dir)
	require.NoError(t, err)
	require.NoError(t, writer.Set("k", testEntry()))

	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		for range 200 {
			assert.NoError(t, writer.Set("k", testEntry()))
		}
	})

	for range 200 {
		got, err := reader.Get("k")
		require.NoError(t, err)
		require.NotNil(t, got, "a torn read deletes the entry and reports a miss")
	}
}
