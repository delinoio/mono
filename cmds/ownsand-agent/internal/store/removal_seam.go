// SPDX-License-Identifier: FSL-1.1-ALv2

package store

import "context"

// SetRemoveAllForTest replaces the tree deletion of the Store, so that a test
// in another package can make the final cleanup of a device removal fail for
// one entry. It returns the function that restores the previous deletion. It
// is not safe for concurrent use and production code never calls it.
func SetRemoveAllForTest(fn func(path string) error) (restore func()) {
	orig := removeAll
	removeAll = fn
	return func() { removeAll = orig }
}

// SetReplaceFileForTest replaces the rename that PublishSnapshot uses, so that
// a test in another package can make the promotion of a staged record fail or
// observe it. It returns the function that restores the previous rename. It is
// not safe for concurrent use and production code never calls it.
func SetReplaceFileForTest(fn func(ctx context.Context, oldPath, newPath string) error) (restore func()) {
	orig := replaceSnapshotFile
	replaceSnapshotFile = fn
	return func() { replaceSnapshotFile = orig }
}
