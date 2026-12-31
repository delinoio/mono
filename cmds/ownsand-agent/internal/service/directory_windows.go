// SPDX-License-Identifier: FSL-1.1-ALv2

package service

import (
	"errors"
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/protectedacl"
)

// Program Files protects the installation from writes by standard users.
// Limit the launcher and its payloads to SYSTEM and Administrators as well.
// The boolean reports whether this call created the directory.
func CreateLauncherDirectory(dir string) (bool, error) {
	const acl = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	descriptor, err := windows.SecurityDescriptorFromString(acl)
	if err != nil {
		return false, err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return false, err
	}
	attributes := windows.SecurityAttributes{
		Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: descriptor,
	}
	err = windows.CreateDirectory(name, &attributes)
	created := err == nil
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return false, err
	}
	flags, err := windows.GetFileAttributes(name)
	if err != nil {
		return created, err
	}
	if flags&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || flags&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return created, errors.New("the service launcher directory must be a regular directory")
	}
	actual, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return created, err
	}
	if !protectedacl.Matches(actual, descriptor) {
		return created, errors.New("the service launcher directory must be owned by Administrators and writable only by SYSTEM and Administrators")
	}
	return created, nil
}
