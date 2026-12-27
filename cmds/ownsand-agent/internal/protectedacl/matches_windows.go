// SPDX-License-Identifier: FSL-1.1-ALv2

package protectedacl

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Matches reports whether actual has the owner of expected and a DACL that is
// protected against inheritance and holds the same entries as the DACL of
// expected, in the same order. Entries are read with the layout of
// ACCESS_ALLOWED_ACE, so expected must be a descriptor whose DACL holds only
// access-allowed entries.
func Matches(actual, expected *windows.SECURITY_DESCRIPTOR) bool {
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
