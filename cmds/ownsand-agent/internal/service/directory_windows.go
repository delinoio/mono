// SPDX-License-Identifier: FSL-1.1-ALv2

package service

import (
	"errors"
	"io/fs"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Program Files protects the installation from writes by standard users.
// Limit the launcher and its payloads to SYSTEM and Administrators as well.
func CreateLauncherDirectory(dir string) error {
	const acl = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	descriptor, err := windows.SecurityDescriptorFromString(acl)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	attributes := windows.SecurityAttributes{
		Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: descriptor,
	}
	if err := windows.CreateDirectory(name, &attributes); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	flags, err := windows.GetFileAttributes(name)
	if err != nil {
		return err
	}
	if flags&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || flags&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("the service launcher directory must be a regular directory")
	}
	actual, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if !matchesLauncherDirectoryACL(actual, descriptor) {
		return errors.New("the service launcher directory must be owned by Administrators and writable only by SYSTEM and Administrators")
	}
	return nil
}

func matchesLauncherDirectoryACL(actual, expected *windows.SECURITY_DESCRIPTOR) bool {
	owner, _, err := actual.Owner()
	wantOwner, _, _ := expected.Owner()
	if err != nil || owner == nil || !owner.Equals(wantOwner) {
		return false
	}
	control, _, err := actual.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	acl, _, err := actual.DACL()
	wantACL, _, _ := expected.DACL()
	if err != nil || acl == nil || acl.AceCount != wantACL.AceCount {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var entry, want *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &entry) != nil || windows.GetAce(wantACL, i, &want) != nil ||
			entry.Header != want.Header || entry.Mask != want.Mask ||
			!(*windows.SID)(unsafe.Pointer(&entry.SidStart)).Equals((*windows.SID)(unsafe.Pointer(&want.SidStart))) {
			return false
		}
	}
	return true
}
