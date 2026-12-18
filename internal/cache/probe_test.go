//nolint:testpackage // Replacing the keyring probe requires same package
package cache

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// errNoKeyring stands in for a keyring that answers with an error.
var errNoKeyring = errors.New("no keyring")

// withKeyringProbe replaces the keyring probe and forgets any earlier result,
// so each test starts with no probe run yet.
func withKeyringProbe(t *testing.T, probe func() error) {
	t.Helper()
	saved := keyringProbe
	reset := func() {
		keyringCheckMu.Lock()
		keyringChecked = nil
		keyringCheckMu.Unlock()
	}
	keyringProbe = probe
	reset()
	t.Cleanup(func() {
		keyringProbe = saved
		reset()
	})
}

// A failing keyring is probed once per process, not once per manager.
func TestNewManager_ProbesKeyringOnce(t *testing.T) {
	if !ShouldCache() {
		t.Skip("caching is off when running as root")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	var calls atomic.Int32
	withKeyringProbe(t, func() error {
		calls.Add(1)
		return errNoKeyring
	})

	for range 3 {
		mgr, err := NewManager(Options{Enabled: true, TTL: time.Minute, Backend: BackendAuto})
		require.NoError(t, err)
		assert.Equal(t, string(BackendFile), mgr.BackendName())
	}
	assert.Equal(t, int32(1), calls.Load())
}

// A caller whose ctx ends stops waiting for a hung keyring. The probe still
// finishes, and the next caller gets its result without probing again.
func TestNewManagerContext_StopsWaitingWhenCtxEnds(t *testing.T) {
	if !ShouldCache() {
		t.Skip("caching is off when running as root")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	release := make(chan struct{})
	var calls atomic.Int32
	withKeyringProbe(t, func() error {
		calls.Add(1)
		<-release
		return nil
	})

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := NewManagerContext(ctx, Options{Enabled: true, TTL: time.Minute, Backend: BackendAuto})
	require.ErrorIs(t, err, context.DeadlineExceeded)

	close(release)
	mgr, err := NewManagerContext(t.Context(), Options{Enabled: true, TTL: time.Minute, Backend: BackendAuto})
	require.NoError(t, err)
	assert.Equal(t, "keyring", mgr.BackendName())
	assert.Equal(t, int32(1), calls.Load())
}
