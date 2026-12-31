// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package credstore

import (
	"errors"
	"os"
)

// removeAbandonedStage removes an abandoned credential stage. It reports
// whether the file is now absent; a missing file counts as removed.
func removeAbandonedStage(path string) (removed bool, err error) {
	err = os.Remove(path)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	return false, err
}
