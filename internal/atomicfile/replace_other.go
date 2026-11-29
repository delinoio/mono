// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package atomicfile

import (
	"os"
	"time"
)

// Replace renames src over dst. On this platform, readers do not prevent
// replacement, so there is no retry.
func Replace(src, dst string, _ time.Duration) error {
	return os.Rename(src, dst)
}
