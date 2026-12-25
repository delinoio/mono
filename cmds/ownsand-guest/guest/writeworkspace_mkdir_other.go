// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix && !windows

package guest

import "errors"

// mkdirWriteReservation is unsupported here: the helper has no way to pin the
// workspace, and checkWriteWorkspaceAccess already rejects every workspace.
func mkdirWriteReservation(string) error { return errors.ErrUnsupported }
