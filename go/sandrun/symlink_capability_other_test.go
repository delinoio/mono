// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package sandrun

// isSymlinkPrivilegeError reports no error outside Windows, which has no
// separate symbolic link privilege.
func isSymlinkPrivilegeError(error) bool { return false }
