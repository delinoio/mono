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
func (m *writeManager) pinStagingDir(*writeEntry, string) error { return nil }

// linkStaging creates the staging name as a hard link to seed, by path.
func linkStaging(seed string, _ *os.File, staging string) error {
	return os.Link(seed, staging)
}

// openPinnedReservation is unreachable here because no directory is pinned.
func (e *writeEntry) openPinnedReservation() (reservationDirectory, error) {
	return nil, errors.ErrUnsupported
}

// reservationBelow returns an empty string: no directory is pinned, so cleanup
// reaches every reservation by its path.
func (e *writeEntry) reservationBelow(string) string { return "" }

// stagingMayHaveMoved reports false: this platform does not search for a moved
// destination directory.
func (m *writeManager) stagingMayHaveMoved(*writeEntry) bool { return false }

// locateMovedStaging does nothing on this platform, because cleanup uses the
// recorded path.
func (m *writeManager) locateMovedStaging(*writeEntry) error { return nil }

// removePinnedStaging is unreachable here because no directory is pinned.
func (m *writeManager) removePinnedStaging(*writeEntry) error { return errors.ErrUnsupported }

// removeFallbackStaging does nothing on this platform, because cleanup never
// moves a staging entry.
func (m *writeManager) removeFallbackStaging(*writeEntry) error { return nil }

func (m *writeManager) removeStagingByPath(e *writeEntry) error {
	return m.removeStagingName(e, os.Remove)
}

// syncStagingDir does nothing on this platform, which has no known directory
// flush. Implement it with the first guest image for this platform.
func (m *writeManager) syncStagingDir(*writeEntry) error { return nil }
