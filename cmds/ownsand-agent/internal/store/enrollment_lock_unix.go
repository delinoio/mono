// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !windows

package store

import (
	"os"
	"path/filepath"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/lockfile"
)

// openEnrollmentLock opens or creates the enrollment lock of dir.
// lockfile.Open keeps it usable under a restrictive umask and repairs a legacy
// file in place.
func openEnrollmentLock(dir string) (*os.File, error) {
	return lockfile.Open(filepath.Join(dir, EnrollmentLockFile), lockfile.EnrollmentLock)
}
