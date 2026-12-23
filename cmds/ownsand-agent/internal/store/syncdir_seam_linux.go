// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package store

// SetSyncDirForTest replaces the directory flush of the Store, so that a test
// in another package can record the flushes of a command or make one fail. It
// returns the function that restores the previous flush. It is not safe for
// concurrent use and production code never calls it.
func SetSyncDirForTest(fn func(path string) error) (restore func()) {
	orig := syncDir
	syncDir = fn
	return func() { syncDir = orig }
}
