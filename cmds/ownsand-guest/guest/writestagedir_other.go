// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix

package guest

import (
	"errors"
	"os"
)

// pinStagingDir does nothing on this platform. An open directory handle
// would block the rename of the destination directory, which the helper does
// not control, so cleanup keeps using the staging path.
func (m *writeManager) pinStagingDir(*writeEntry, string) {}

// removePinnedStaging is unreachable here because no directory is pinned.
func (m *writeManager) removePinnedStaging(*writeEntry) error { return errors.ErrUnsupported }

func (m *writeManager) removeStagingByPath(e *writeEntry) error {
	return m.removeStagingName(e, os.Remove)
}
