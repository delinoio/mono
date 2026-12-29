// SPDX-License-Identifier: FSL-1.1-ALv2

// Package lockfile holds the file lock operations that the image locks of
// package images and the enrollment lock of package store share: a lock and
// an unlock that do not block, and on Linux and macOS the open of a persistent
// lock file that repairs its permissions in place.
//
// It depends on neither package, because package store imports package images
// on Windows. On Windows each package opens its lock file with its own rules.
package lockfile

// Mode selects the access of a lock.
type Mode uint8

const (
	// Exclusive excludes every other holder.
	Exclusive Mode = iota
	// Shared admits other shared holders and excludes an exclusive holder.
	Shared
)
