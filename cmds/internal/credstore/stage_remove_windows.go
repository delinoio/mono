// SPDX-License-Identifier: Apache-2.0

//go:build windows

package credstore

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// removeAbandonedStage removes an abandoned credential stage. The caller holds
// the store lock, so any writer that held this stage open has either released
// the lock without publishing or stopped. A handle opened without
// FILE_SHARE_DELETE can still deny removal; leave such a stage for a later
// recovery instead of failing the unrelated operation. It reports whether the
// file is now absent.
func removeAbandonedStage(path string) (removed bool, err error) {
	err = os.Remove(path)
	switch {
	case err == nil, errors.Is(err, os.ErrNotExist):
		return true, nil
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION),
		errors.Is(err, windows.ERROR_ACCESS_DENIED),
		errors.Is(err, windows.ERROR_LOCK_VIOLATION):
		return false, nil
	default:
		return false, err
	}
}
