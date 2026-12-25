// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// requireSymlinks skips the test only when this host cannot create symbolic
// links on the volume of the temporary directory. It probes with one
// independent link before the fixture creates its own links, so every error of
// a fixture link must fail the test.
func requireSymlinks(t *testing.T) {
	t.Helper()
	denied, err := probeSymlinkCreation(t.TempDir(), os.Symlink, isSymlinkCapabilityError, false)
	if err != nil {
		t.Fatal(err)
	}
	if denied != nil {
		t.Skipf("the destination does not support symbolic links: %v", denied)
	}
}

// isSymlinkCapabilityError reports whether err means that the host or the
// filesystem cannot create symbolic links. Linux reports EPERM for a filesystem
// without them. A denied directory (EACCES), an existing name or any other
// error is a broken fixture.
func isSymlinkCapabilityError(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) || errors.Is(err, syscall.EPERM) || isSymlinkPrivilegeError(err)
}
