// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix && !linux

package guest

import "errors"

// syncFileSystemOf reports that this system has no file system flush that
// completes before it returns and reports its errors: sync(2) only schedules
// the writes. The helper therefore refuses to start when it cannot flush a
// directory in which it could have created a state path component.
func syncFileSystemOf(string) error { return errors.ErrUnsupported }
