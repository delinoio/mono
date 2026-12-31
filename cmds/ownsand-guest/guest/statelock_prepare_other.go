// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package guest

import (
	"fmt"
	"path/filepath"
)

func lockStateDir(dir string) (*stateLock, error) {
	if err := mkdirPrivateAll(dir); err != nil {
		return nil, fmt.Errorf("guest: create state directory: %w", pathFree(err))
	}
	// Resolve symlinks once after creation, including a `..` that follows a
	// symlink, so all subsequent state paths name the same directory.
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, fmt.Errorf("guest: resolve state directory: %w", pathFree(err))
	}
	return lockPreparedStateDir(dir)
}
