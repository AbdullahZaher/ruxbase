//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows)

package core

// tryLockFile has no lock on this platform, so concurrent restores are not detected.
func tryLockFile(string) (func(), error) {
	return func() {}, nil
}
