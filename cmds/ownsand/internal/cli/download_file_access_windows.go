// SPDX-License-Identifier: Apache-2.0

//go:build windows

package cli

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// The security calls are variables so that a test can force a failure of
// each step. Nothing else replaces them.
var (
	getDownloadSecurity = windows.GetNamedSecurityInfo
	setDownloadSecurity = windows.SetNamedSecurityInfo
)

// preserveDownloadAccess gives the staging file f the discretionary access
// control list (DACL) of the existing destination, including whether the
// DACL is protected from inheritance. Go mode bits only change the read-only
// attribute on Windows, so without this call the renamed file would carry
// the default DACL that the staging file inherits from its directory and
// would lose restrictions that were set on the destination.
//
// The call runs before the CLI writes any content. On an error the caller
// removes the staging file, so the destination stays as it was.
func preserveDownloadAccess(f *os.File, destination string) error {
	sd, err := getDownloadSecurity(destination, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	control, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	// Without an explicit flag, the system derives inheritance from the
	// parent directory and could drop the protection of the destination.
	var info windows.SECURITY_INFORMATION = windows.DACL_SECURITY_INFORMATION | windows.UNPROTECTED_DACL_SECURITY_INFORMATION
	if control&windows.SE_DACL_PROTECTED != 0 {
		info = windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION
	}
	// Open the staging file by name: the handle of f has no WRITE_DAC access.
	if err := setDownloadSecurity(f.Name(), windows.SE_FILE_OBJECT, info, nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("apply the access control list of %s to the temporary file: %w", destination, err)
	}
	return nil
}
