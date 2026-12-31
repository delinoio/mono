// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"crypto/rand"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

func statWriteParent(dir string) (os.FileInfo, error) {
	// Keep the directory as an intermediate component during Win32 path
	// normalization so the lookup names the parent of files written there.
	// The child name is used only to normalize the path.
	path, err := verbatimWritePath(siblingPath(dir, "file"))
	if err != nil {
		return nil, err
	}
	return os.Stat(filepath.Dir(path))
}

func mkdirWriteReservation(path string) error {
	// Windows ignores Unix permission bits. Create the directory with a
	// protected ACL for the helper's account, inherited by the seed file.
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sid := user.User.Sid.String()
	descriptor, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return err
	}
	attributes := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: descriptor,
	}
	name, err := windows.UTF16PtrFromString(extendedPath(path))
	if err != nil {
		return err
	}
	if err := windows.CreateDirectory(name, &attributes); err != nil {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return nil
}

// restoreWriteWorkspaceAccess does nothing on Windows, where the protected ACL
// of the workspace grants access and checkWriteWorkspaceAccess verifies it.
func restoreWriteWorkspaceAccess(string, fs.FileInfo) error { return nil }

// repairWriteReservationDir does nothing on Windows, which ignores Unix
// permission bits. The protected ACL set at creation already grants access.
func repairWriteReservationDir(*os.Root, string) error { return nil }

func createWriteSeed(path, parent string) (*os.File, error) {
	// Create the seed in the destination directory so NTFS assigns its normal
	// inherited DACL. The caller holds the empty seed open without sharing
	// until its identity is recorded and the staging link exists. Closing the
	// handle removes the temporary source name and keeps the hard links.
	source := siblingPath(parent, ".ownsand-seed-"+rand.Text()+".tmp")
	name, err := windows.UTF16PtrFromString(extendedPath(source))
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES|windows.DELETE, 0, nil,
		windows.CREATE_NEW, windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create", Path: source, Err: err}
	}
	seed := os.NewFile(uintptr(handle), source)
	if err := os.Link(source, path); err != nil {
		seed.Close()
		return nil, err
	}
	return seed, nil
}

const writeVolumeMismatch = windows.ERROR_NOT_SAME_DEVICE

func checkWriteWorkspaceAccess(f *os.File) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	return checkWriteWorkspaceHandleAccess(windows.Handle(f.Fd()), user.User.Sid)
}

func checkWriteWorkspaceHandleAccess(handle windows.Handle, user *windows.SID) error {
	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	defer runtime.KeepAlive(sd)
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	if !owner.Equals(user) || control&windows.SE_DACL_PROTECTED == 0 {
		return errWriteWorkspaceRejected
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if acl == nil || acl.AceCount != 1 {
		return errWriteWorkspaceRejected
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(acl, 0, &ace); err != nil {
		return err
	}
	const (
		inherit       = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
		fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff
	)
	sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Header.AceFlags != inherit ||
		ace.Mask != fileAllAccess || !sid.Equals(user) {
		return errWriteWorkspaceRejected
	}
	return nil
}
