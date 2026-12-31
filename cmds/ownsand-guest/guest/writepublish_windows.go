// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func publishWriteFile(e *writeEntry, identity fileIdentity) error {
	return publishWriteWithDirectory(e, identity, openWritePublishDirectory)
}

func publishWriteWithDirectory(e *writeEntry, identity fileIdentity, openDirectory func(string) (windows.Handle, error)) error {
	targetDir, _ := splitTarget(e.target)
	stageDir, _ := splitTarget(e.tmp)
	if stageDir != targetDir {
		return errUnverifiedStaging
	}
	source, err := writePublicationPath(extendedPath(e.tmp))
	if err != nil {
		return err
	}
	dir, staging := splitTarget(source)
	target, err := writePublicationPath(e.target)
	if err != nil {
		return err
	}
	target = filepath.Base(target)
	if isDirectoryName(target) {
		return windows.ERROR_INVALID_NAME
	}
	parent, err := openDirectory(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, windows.ERROR_DIRECTORY) {
			return errUnverifiedStaging
		}
		return err
	}
	defer windows.CloseHandle(parent)
	if err := publishWriteInDirectory(parent, staging, target, identity); err != nil {
		return err
	}
	// The handle-based rename consumes the staging name or leaves it as
	// the destination if both names resolve to the same entry.
	e.recordOnly = true
	return nil
}

// Normalize ordinary paths while the last component is still present. The
// extended prefix preserves the parent spelling when it is opened separately.
// A verbatim path already specifies the spelling to use.
func writePublicationPath(path string) (string, error) {
	if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\??\`) {
		return path, nil
	}
	full, err := syscall.FullPath(path)
	if err != nil {
		return "", err
	}
	if suffix, device := strings.CutPrefix(full, `\\.\`); device {
		// An ordinary path can normalize to a DOS device name. It has no
		// corresponding entry to replace in the directory.
		if !strings.HasPrefix(path, `\\.\`) {
			return "", windows.ERROR_INVALID_NAME
		}
		return `\\?\` + suffix, nil
	}
	return prefixLongPath(full), nil
}

func openWritePublishDirectory(dir string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	// Follow directory junctions when opening the parent. All publication
	// operations after this open use the resulting directory handle.
	handle, err := windows.CreateFile(name, windows.FILE_TRAVERSE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return 0, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		windows.CloseHandle(handle)
		return 0, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		windows.CloseHandle(handle)
		return 0, windows.ERROR_DIRECTORY
	}
	return handle, nil
}

func publishWriteInDirectory(parent windows.Handle, staging, target string, identity fileIdentity) error {
	// Open the staging name for rename without sharing delete access. The
	// verified handle is also the source of the rename.
	handle, err := openWriteStagingAt(parent, staging, windows.DELETE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return errUnverifiedStaging
		}
		// A replacement can deny DELETE access. Check identity with a
		// metadata-only open in the same directory before returning the error.
		lookup, lookupErr := openWriteStagingAt(parent, staging, 0,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE)
		if errors.Is(lookupErr, fs.ErrNotExist) {
			return errUnverifiedStaging
		}
		if lookupErr == nil {
			defer windows.CloseHandle(lookup)
			current, identityErr := identityOfHandle(syscall.Handle(lookup))
			if identityErr == nil && current != identity {
				return errUnverifiedStaging
			}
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
	return renameWriteHandle(parent, handle, target)
}

func openWriteStagingAt(parent windows.Handle, staging string, access, share uint32) (windows.Handle, error) {
	name, err := windows.NewNTUnicodeString(staging)
	if err != nil {
		return 0, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: parent,
		ObjectName:    name,
		Attributes:    windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, access|windows.SYNCHRONIZE, &attrs, &iosb, nil, 0, share, windows.FILE_OPEN,
		windows.FILE_OPEN_REPARSE_POINT|windows.FILE_OPEN_FOR_BACKUP_INTENT|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	return handle, writeNTError(err)
}

func renameWriteHandle(parent, handle windows.Handle, target string) error {
	name, err := windows.UTF16FromString(target)
	if err != nil {
		return err
	}
	// FILE_RENAME_INFORMATION has a variable-length UTF-16 name. Reserve
	// space for the structure and name, and exclude the terminator from FileNameLength.
	type renameInfo struct {
		ReplaceIfExists uint32
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [1]uint16
	}
	nameOffset := int(unsafe.Offsetof(renameInfo{}.FileName)) / 2
	buffer := make([]uint16, int(unsafe.Sizeof(renameInfo{}))/2+len(name))
	info := (*renameInfo)(unsafe.Pointer(&buffer[0]))
	info.ReplaceIfExists = 1
	info.RootDirectory = parent
	info.FileNameLength = uint32((len(name) - 1) * 2)
	copy(buffer[nameOffset:], name)
	var iosb windows.IO_STATUS_BLOCK
	return writeNTError(windows.NtSetInformationFile(handle, &iosb, (*byte)(unsafe.Pointer(info)),
		uint32(len(buffer)*2), windows.FileRenameInformation))
}

func writeNTError(err error) error {
	if status, ok := err.(windows.NTStatus); ok {
		return status.Errno()
	}
	return err
}
