// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix && !windows

package guest

import (
	"errors"
	"io/fs"
)

// mkdirWriteReservation is unsupported here: the helper has no way to pin the
// workspace, and checkWriteWorkspaceAccess already rejects every workspace.
func mkdirWriteReservation(string) error { return errors.ErrUnsupported }

// restoreWriteWorkspaceAccess changes nothing here: checkWriteWorkspaceAccess
// rejects every workspace.
func restoreWriteWorkspaceAccess(string, fs.FileInfo) error { return nil }
