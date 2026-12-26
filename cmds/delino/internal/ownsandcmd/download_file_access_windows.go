// SPDX-License-Identifier: Apache-2.0

//go:build windows

package ownsandcmd

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The security calls are variables so that a test can force a failure of
// each step, or observe the staging file between the steps. Nothing else
// replaces them.
var (
	getDownloadSecurity       = windows.GetNamedSecurityInfo
	getDownloadHandleSecurity = windows.GetSecurityInfo
	createDownloadStaging     = windows.CreateFile
	setDownloadSecurity       = windows.SetKernelObjectSecurity
)

// downloadSecurity returns the security descriptor of destination with the
// parts that information selects: its discretionary access control list
// (DACL), and optionally its owner.
func downloadSecurity(destination string, information windows.SECURITY_INFORMATION) (*windows.SECURITY_DESCRIPTOR, error) {
	sd, err := getDownloadSecurity(destination, windows.SE_FILE_OBJECT, information)
	if err != nil {
		return nil, fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	return sd, nil
}

// hasOwnerRightsEntry reports whether sd holds an access control entry for the
// Owner Rights SID (S-1-3-4) that applies to the object itself. Windows
// resolves that SID against the current owner of the object, so the entry
// grants or denies access to whoever owns the file, and it also replaces the
// rights that the owner has implicitly (read the DACL and change it).
//
// A file DACL holds only the standard allow and deny entries and their
// callback forms, which all keep the SID at SidStart. An entry that is
// inherit-only does not apply to the object that holds it.
func hasOwnerRightsEntry(sd *windows.SECURITY_DESCRIPTOR) (bool, error) {
	acl, _, err := sd.DACL()
	if err != nil {
		if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
			// No DACL: everyone has full access, so no entry exists.
			return false, nil
		}
		return false, err
	}
	if acl == nil {
		return false, nil
	}
	ownerRights, err := windows.CreateWellKnownSid(windows.WinCreatorOwnerRightsSid)
	if err != nil {
		return false, err
	}
	for i := range uint32(acl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return false, err
		}
		switch ace.Header.AceType {
		case windows.ACCESS_ALLOWED_ACE_TYPE, windows.ACCESS_DENIED_ACE_TYPE,
			accessAllowedCallbackAceType, accessDeniedCallbackAceType:
		default:
			continue
		}
		if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(ownerRights) {
			return true, nil
		}
	}
	return false, nil
}

// The callback forms of the allow and deny entries (ACCESS_ALLOWED_CALLBACK_ACE_TYPE
// and ACCESS_DENIED_CALLBACK_ACE_TYPE). golang.org/x/sys/windows has no names
// for them. They start like the standard entries.
const (
	accessAllowedCallbackAceType = 9
	accessDeniedCallbackAceType  = 10
)

// createStagingFile creates the staging file name of a download. For a new
// destination (info is nil), openStaging creates it, and it inherits the DACL
// of its directory. For an existing destination, the create call itself gives
// the file the DACL of that destination. Windows checks access only when a
// handle opens, so a DACL that a later call applies does not revoke a handle
// that another principal opened while an inherited DACL was in effect.
//
// The returned handle can write the contents and, for preserveDownloadAccess,
// change the DACL, and for a destination with an Owner Rights entry it can
// also read and change the owner. Windows grants both to the creator of a file, also when the
// DACL denies them.
func createStagingFile(openStaging openStagingFunc, name, destination string, info os.FileInfo) (*os.File, error) {
	const flag = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if info == nil {
		return openStaging(name, flag, stagingCreateMode(info))
	}
	sd, err := downloadSecurity(destination, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	// A staging file for a destination with an Owner Rights entry may need a
	// new owner (see preserveOwnerRights). Windows grants no WRITE_OWNER
	// through the DACL of a file that the create call makes, so ask for the
	// rights on the create handle, and only when an entry makes them needed.
	access := uint32(windows.GENERIC_WRITE | windows.WRITE_DAC)
	ownerRights, err := hasOwnerRightsEntry(sd)
	if err != nil {
		return nil, fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	if ownerRights {
		access |= windows.READ_CONTROL | windows.WRITE_OWNER
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	// The share mode is the one that os.OpenFile uses.
	h, err := createDownloadStaging(
		path,
		access,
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
// An Owner Rights entry (S-1-3-4) depends on the owner of the file, not only
// on the DACL, so copying the DACL is not enough when the staging file has
// another owner than the destination. preserveOwnerRights handles that case
// before the DACL is applied.
//
// The call runs before the CLI writes any content. On an error the caller
// removes the staging file, so the destination stays as it was.
func preserveDownloadAccess(f *os.File, destination string) error {
	sd, err := downloadSecurity(destination, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if err := preserveOwnerRights(f, destination, sd); err != nil {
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

// preserveOwnerRights gives the staging file f the owner of the destination
// when the DACL of the destination has an Owner Rights entry and the owners
// differ. Windows resolves that entry against the current owner of a file, so
// the renamed file would otherwise grant or deny access to another principal
// than the destination did, although the DACLs are equal. sd holds the DACL
// and the owner of the destination.
//
// Windows lets a process assign only its own user, a group that it may set as
// owner, or any SID with SeRestorePrivilege. The CLI does not enable a
// privilege. When it cannot read the owners or cannot assign the owner, it
// returns an error and the caller removes the staging file, so a download
// never replaces the destination with a file whose effective access differs.
func preserveOwnerRights(f *os.File, destination string, sd *windows.SECURITY_DESCRIPTOR) error {
	ownerRights, err := hasOwnerRightsEntry(sd)
	if err != nil {
		return fmt.Errorf("read the access control list of %s: %w", destination, err)
	}
	if !ownerRights {
		return nil
	}
	want, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("read the owner of %s, which its Owner Rights entry depends on: %w", destination, err)
	}
	if want == nil {
		return fmt.Errorf("read the owner of %s, which its Owner Rights entry depends on: %w", destination, errNoOwner)
	}
	staged, err := getDownloadHandleSecurity(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("read the owner of the temporary file for %s: %w", destination, err)
	}
	have, _, err := staged.Owner()
	if err != nil {
		return fmt.Errorf("read the owner of the temporary file for %s: %w", destination, err)
	}
	if have != nil && have.Equals(want) {
		return nil
	}
	// The security descriptor of the destination selects its owner; the
	// DACL bit stays out of the request.
	if err := setDownloadSecurity(windows.Handle(f.Fd()), windows.OWNER_SECURITY_INFORMATION, sd); err != nil {
		return fmt.Errorf("give the temporary file the owner of %s, which its Owner Rights entry depends on: %w", destination, err)
	}
	return nil
}

var errNoOwner = errors.New("the destination has no owner")
