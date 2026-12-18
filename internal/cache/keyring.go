package cache

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/zalando/go-keyring"
)

// keyringTimeout is how long to wait for keyring operations during availability check.
const keyringTimeout = 2 * time.Second

// errKeyringTimeout is returned when the keyring doesn't respond in time.
var errKeyringTimeout = errors.New("keyring timeout: secret-service not responding")

const (
	// keyringService is the service name used in the OS keyring.
	keyringService = "envctl"
	// keyringIndexKey is the key used to store the index of cached entries.
	keyringIndexKey = "_index"
)

// keyringMu guards the keyring for the whole process. Every backend
// instance shares one keyring and one index entry, so a lock per instance
// would let two instances lose each other's index updates.
var keyringMu sync.RWMutex

// lockWait is how long a keyring write waits for another envctl process to
// release the index lock before it goes ahead without it.
var lockWait = 2 * time.Second

// keyringLockName is the file other envctl processes lock before they
// rewrite the keyring index. It lives in a subdirectory of the cache dir,
// which the file backend's Clear and Stats skip.
const (
	keyringLockDir  = "locks"
	keyringLockName = "keyring.lock"
)

// keyringLockPath is where lockKeyring takes its cross-process lock.
func keyringLockPath() string {
	return filepath.Join(GetCacheDir(), keyringLockDir, keyringLockName)
}

// lockKeyring serializes keyring index updates across goroutines and, where
// flock exists, across processes. The cross-process lock is best effort.
func lockKeyring() (unlock func()) {
	keyringMu.Lock()
	unlockFile := func() {}
	path := keyringLockPath()
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err == nil {
		unlockFile, _ = lockFile(path)
	}
	return func() {
		unlockFile()
		keyringMu.Unlock()
	}
}

// KeyringBackend stores cache entries in the OS keyring.
type KeyringBackend struct {
	hitCount  int64
	missCount int64
}

// NewKeyringBackend creates a new keyring-based cache backend.
func NewKeyringBackend() (*KeyringBackend, error) {
	return openKeyringBackend(context.Background())
}

// openKeyringBackend returns a backend once the keyring answers a probe. It
// stops waiting when ctx ends.
func openKeyringBackend(ctx context.Context) (*KeyringBackend, error) {
	if err := checkKeyring(ctx); err != nil {
		return nil, err
	}
	return &KeyringBackend{}, nil
}

// Name returns the backend name.
func (k *KeyringBackend) Name() string {
	return "keyring"
}

// Get retrieves a cached entry from the keyring.
// It takes the write lock because an expired entry also leaves the index.
func (k *KeyringBackend) Get(key string) (*Entry, error) {
	unlock := lockKeyring()
	defer unlock()

	data, err := keyring.Get(keyringService, key)
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			k.missCount++
			return nil, nil //nolint:nilnil // nil,nil indicates cache miss (not an error)
		}
		return nil, err
	}

	var entry Entry
	if err := json.Unmarshal([]byte(data), &entry); err != nil {
		// Corrupted - delete and return nil
		_ = keyring.Delete(keyringService, key)
		k.missCount++
		return nil, nil //nolint:nilnil // nil,nil indicates cache miss (not an error)
	}

	// Check validity
	if !entry.IsValid() {
		_ = keyring.Delete(keyringService, key)
		_ = k.removeFromIndex(key)
		k.missCount++
		return nil, nil //nolint:nilnil // nil,nil indicates cache miss (not an error)
	}

	k.hitCount++
	return &entry, nil
}

// Set stores a cache entry in the keyring.
func (k *KeyringBackend) Set(key string, entry *Entry) error {
	unlock := lockKeyring()
	defer unlock()

	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}

	if err := keyring.Set(keyringService, key, string(data)); err != nil {
		return err
	}

	// Update index
	return k.addToIndex(key)
}

// Delete removes a cache entry from the keyring.
func (k *KeyringBackend) Delete(key string) error {
	unlock := lockKeyring()
	defer unlock()

	err := keyring.Delete(keyringService, key)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}

	return k.removeFromIndex(key)
}

// Clear removes all cache entries from the keyring.
func (k *KeyringBackend) Clear() error {
	unlock := lockKeyring()
	defer unlock()

	// Get index
	keys := k.getIndex()

	// Delete all entries
	for _, key := range keys {
		_ = keyring.Delete(keyringService, key)
	}

	// Delete index
	_ = keyring.Delete(keyringService, keyringIndexKey)

	k.hitCount = 0
	k.missCount = 0

	return nil
}

// Stats returns cache statistics.
func (k *KeyringBackend) Stats() (*Stats, error) {
	keyringMu.RLock()
	defer keyringMu.RUnlock()

	keys := k.getIndex()

	return &Stats{
		Backend:    "keyring",
		EntryCount: len(keys),
		HitCount:   k.hitCount,
		MissCount:  k.missCount,
		Size:       -1, // Size not available for keyring
	}, nil
}

// getIndex retrieves the list of cached keys.
func (k *KeyringBackend) getIndex() []string {
	data, err := keyring.Get(keyringService, keyringIndexKey)
	if err != nil {
		return nil
	}

	var keys []string
	_ = json.Unmarshal([]byte(data), &keys)
	return keys
}

// addToIndex adds a key to the index.
func (k *KeyringBackend) addToIndex(key string) error {
	keys := k.getIndex()

	// Check if already exists
	for _, existing := range keys {
		if existing == key {
			return nil
		}
	}

	keys = append(keys, key)
	data, _ := json.Marshal(keys)
	return keyring.Set(keyringService, keyringIndexKey, string(data))
}

// removeFromIndex removes a key from the index.
func (k *KeyringBackend) removeFromIndex(key string) error {
	keys := k.getIndex()

	// Filter out the key
	filtered := make([]string, 0, len(keys))
	for _, existing := range keys {
		if existing != key {
			filtered = append(filtered, existing)
		}
	}

	if len(filtered) == 0 {
		_ = keyring.Delete(keyringService, keyringIndexKey)
		return nil
	}

	data, _ := json.Marshal(filtered)
	return keyring.Set(keyringService, keyringIndexKey, string(data))
}

// keyringProbe reads the index entry to learn whether the keyring answers.
// A missing entry still proves the keyring works. Tests replace it.
var keyringProbe = func() error {
	_, err := keyring.Get(keyringService, keyringIndexKey)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// keyringCheck is the outcome of the process's one keyring probe. err is set
// before done is closed.
type keyringCheck struct {
	done chan struct{}
	err  error
}

var (
	keyringCheckMu sync.Mutex
	keyringChecked *keyringCheck
)

// checkKeyring reports whether the OS keyring answers. The first call starts
// one probe for the whole process and every later call reuses its result, so
// a hung secret-service daemon costs keyringTimeout at most once. A caller
// whose ctx ends stops waiting, but the probe keeps running for the next one.
func checkKeyring(ctx context.Context) error {
	keyringCheckMu.Lock()
	c := keyringChecked
	if c == nil {
		c = &keyringCheck{done: make(chan struct{})}
		keyringChecked = c
		go func() {
			c.err = probeKeyring()
			close(c.done)
		}()
	}
	keyringCheckMu.Unlock()

	select {
	case <-c.done:
		return c.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// probeKeyring runs keyringProbe and gives up after keyringTimeout. A probe
// that hangs is left running, since go-keyring calls can't be cancelled.
func probeKeyring() error {
	result := make(chan error, 1)
	go func() { result <- keyringProbe() }()

	select {
	case err := <-result:
		return err
	case <-time.After(keyringTimeout):
		return errKeyringTimeout
	}
}
