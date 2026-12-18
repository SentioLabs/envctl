//go:build !(darwin || dragonfly || freebsd || linux || netbsd || openbsd)

package cache

// lockFile does nothing where flock isn't available. The keyring backend
// still serializes its own goroutines with keyringMu.
func lockFile(string) (unlock func(), locked bool) {
	return func() {}, false
}
