//nolint:testpackage // Building a Manager around a test backend requires same package
package cache

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestManager(t *testing.T, ttl time.Duration) *Manager {
	t.Helper()
	backend, err := NewFileBackend(t.TempDir())
	require.NoError(t, err)
	return &Manager{backend: backend, ttl: ttl, enabled: true}
}

func TestManager_GetHonorsReaderTTL(t *testing.T) {
	long := newTestManager(t, time.Hour)
	require.NoError(t, long.Set(testRegion, "app/dev", map[string]string{"K": "v"}))

	// A reader with a shorter TTL shares the backend but must not accept
	// an entry older than its own TTL, even though the entry hasn't expired.
	short := &Manager{backend: long.backend, ttl: time.Nanosecond, enabled: true}
	time.Sleep(time.Millisecond)

	got, err := short.Get(testRegion, "app/dev")
	require.NoError(t, err)
	assert.Nil(t, got)

	got, err = long.Get(testRegion, "app/dev")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"K": "v"}, got)
}
