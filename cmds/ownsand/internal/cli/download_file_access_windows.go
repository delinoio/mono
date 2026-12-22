// SPDX-License-Identifier: Apache-2.0

//go:build windows

package cli

import (
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The security calls are variables so that a test can force a failure of
// each step, or observe the staging file between the steps. Nothing else
// replaces them.
var (
	getDownloadSecurity   = windows.GetNamedSecurityInfo
	createDownloadStaging = windows.CreateFile
	setDownloadSecurity   = windows.SetKernelObjectSecurity
)

// downloadSecurity returns the security descriptor of destination with its
// discretionary access control list (DACL).
func downloadSecurity(destination string) (*windows.SECURITY_DESCRIPTOR, error) {
	sd, err := getDownloadSecurity(destination, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	return sd, nil
}

// createStagingFile creates the staging file name of a download. For a new
// destination (info is nil), openStaging creates it, and it inherits the DACL
// of its directory. For an existing destination, the create call itself gives
// the file the DACL of that destination. Windows checks access only when a
// handle opens, so a DACL that a later call applies does not revoke a handle
// that another principal opened while an inherited DACL was in effect.
//
// The returned handle can write the contents and, for preserveDownloadAccess,
// change the DACL. Windows grants both to the creator of a file, also when the
// DACL denies them.
func createStagingFile(openStaging openStagingFunc, name, destination string, info os.FileInfo) (*os.File, error) {
	const flag = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if info == nil {
		return openStaging(name, flag, stagingCreateMode(info))
	}
	sd, err := downloadSecurity(destination)
	if err != nil {
		return nil, err
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	// The share mode is the one that os.OpenFile uses.
	h, err := createDownloadStaging(
		path,
		windows.GENERIC_WRITE|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		&windows.SecurityAttributes{
			Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
			SecurityDescriptor: sd,
		},
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(h), name), nil
}

// preserveDownloadAccess gives the staging file f the DACL of the existing
// destination, including whether the DACL is protected from inheritance and
// whether the system marked it as auto-inherited. Go mode bits only change the
// read-only attribute on Windows, so without the DACL the renamed file would
// lose restrictions that were set on the destination.
//
// createStagingFile already created f with these access control entries, but a
// create does not keep the auto-inherited mark. The call below stores the DACL
// as it is. It must not be SetNamedSecurityInfo, which computes the inherited
// entries again from the parent directory and can add access that the
// destination does not grant.
//
// The call runs before the CLI writes any content. On an error the caller
// removes the staging file, so the destination stays as it was.
func preserveDownloadAccess(f *os.File, destination string) error {
	sd, err := downloadSecurity(destination)
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	// The system drops the auto-inherited mark unless the request bit is set.
	if control&windows.SE_DACL_AUTO_INHERITED != 0 {
		if err := sd.SetControl(windows.SE_DACL_AUTO_INHERIT_REQ, windows.SE_DACL_AUTO_INHERIT_REQ); err != nil {
			return fmt.Errorf("read the access control list of %s: %w", destination, err)
		}
	}
	if err := setDownloadSecurity(windows.Handle(f.Fd()), windows.DACL_SECURITY_INFORMATION, sd); err != nil {
		return fmt.Errorf("apply the access control list of %s to the temporary file: %w", destination, err)
	}
	return nil
}
