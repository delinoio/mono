// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io/fs"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func publishWriteFile(e *writeEntry, identity fileIdentity) error {
	source, err := windows.UTF16PtrFromString(extendedPath(e.tmp))
	if err != nil {
		return err
	}
	// Open the staging name for rename without sharing delete access. The
	// verified handle is also the source of the rename.
	handle, err := windows.CreateFile(source, windows.DELETE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return errUnverifiedStaging
		}
		// A replacement can deny DELETE access. Check identity with a
		// handle that requests no access before returning the open error.
		if owned, lookupErr := checkWriteIdentity(e.tmp, identity); lookupErr == nil && !owned {
			return errUnverifiedStaging
		}
		return err
	}
	defer windows.CloseHandle(handle)
	current, err := identityOfHandle(syscall.Handle(handle))
	if err != nil {
		return err
	}
	if current != identity {
		return errUnverifiedStaging
	}
	if err := renameWriteHandle(handle, e.target); err != nil {
		return err
	}
	// The handle-based rename consumes the staging name or leaves it as
	// the destination if both paths resolve to the same entry.
	e.recordOnly = true
	return nil
}

func renameWriteHandle(handle windows.Handle, target string) error {
	name, err := windows.UTF16FromString(extendedReadPath(target))
	if err != nil {
		return err
	}
	// FILE_RENAME_INFO has a variable-length UTF-16 name. Include the
	// terminator in the buffer and exclude it from FileNameLength.
	type renameInfo struct {
		ReplaceIfExists uint32
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [1]uint16
	}
	nameOffset := int(unsafe.Offsetof(renameInfo{}.FileName)) / 2
	buffer := make([]uint16, nameOffset+len(name))
	info := (*renameInfo)(unsafe.Pointer(&buffer[0]))
	info.ReplaceIfExists = 1
	info.FileNameLength = uint32((len(name) - 1) * 2)
	copy(buffer[nameOffset:], name)
	return windows.SetFileInformationByHandle(handle, windows.FileRenameInfo,
		(*byte)(unsafe.Pointer(info)), uint32(len(buffer)*2))
}
