// SPDX-License-Identifier: Apache-2.0

package sandrun

import (
	"errors"

	"golang.org/x/sys/windows"
)

// isSymlinkPrivilegeError reports whether Windows denied a symbolic link
// because the process lacks the privilege to create one.
func isSymlinkPrivilegeError(err error) bool {
	return errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD)
}
