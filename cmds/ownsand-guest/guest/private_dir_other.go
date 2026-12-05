// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build !unix

package guest

import "os"

// mkdirPrivateAll creates dir and its missing parents. Windows has no umask
// and its directory access comes from inherited ACLs, so the mode argument
// only mirrors the Unix call.
func mkdirPrivateAll(dir string) error {
	return os.MkdirAll(dir, 0o700)
}

// repairPrivateDir does nothing: Windows has no umask, and directory access
// comes from inherited ACLs.
func repairPrivateDir(string) error { return nil }

// repairPrivateFile does nothing: Windows has no umask, and (*os.File).Chmod
// there only toggles the read-only attribute.
func repairPrivateFile(*os.File) error { return nil }
