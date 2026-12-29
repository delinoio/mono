// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package images

import (
	"os"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/lockfile"
)

// openLockFile opens or creates a persistent image lock file. lockfile.Open
// keeps it usable under a restrictive umask and repairs a legacy file in place.
func openLockFile(path string) (*os.File, error) {
	return lockfile.Open(path, lockfile.ImageLock)
}
