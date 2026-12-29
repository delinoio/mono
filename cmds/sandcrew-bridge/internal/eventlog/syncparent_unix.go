// SPDX-License-Identifier: Apache-2.0

//go:build unix

package eventlog

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// SyncParentDirectory flushes the directory entry for path after its contents
// were synced. Some file systems cannot sync directories and report EINVAL or
// ENOTSUP. They retain file-content sync only.
func SyncParentDirectory(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil && !errors.Is(syncErr, syscall.EINVAL) && !errors.Is(syncErr, syscall.ENOTSUP) {
		return syncErr
	}
	return closeErr
}
