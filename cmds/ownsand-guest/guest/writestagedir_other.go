// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix

package guest

import "errors"

// pinStagingDir does nothing on this platform. An open directory handle
// would block the rename of the destination directory, which the helper does
// not control, so cleanup keeps using the staging path.
func (m *writeManager) pinStagingDir(*writeEntry, string) {}

// removePinnedStaging is unreachable here because no directory is pinned.
func (e *writeEntry) removePinnedStaging() error { return errors.ErrUnsupported }
