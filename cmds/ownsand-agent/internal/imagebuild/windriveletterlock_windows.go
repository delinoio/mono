// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/protectedacl"
)

const driveLetterLockFile = "drive-letters.lock"

func lockDriveLetters(ctx context.Context, dir string, logger *slog.Logger) (func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	directory, err := openISOLockDirectory(dir)
	if err != nil {
		return nil, fmt.Errorf("open the image build lock directory: %w", err)
	}
	handle, err := openDriveLetterLockFile(directory)
	if err != nil {
		_ = windows.CloseHandle(directory)
		return nil, fmt.Errorf("open the drive-letter lock file: %w", err)
	}
	release, err := lockWindowsFile(ctx, handle, sync.OnceFunc(func() {
		logger.InfoContext(ctx, "waiting for the Windows image build drive-letter lock")
	}))
	if err != nil {
		_ = windows.CloseHandle(directory)
		return nil, err
	}
	return func() error {
		return errors.Join(release(), windows.CloseHandle(directory))
	}, nil
}

func openDriveLetterLockFile(directory windows.Handle) (windows.Handle, error) {
	expected, err := windows.SecurityDescriptorFromString("O:BAD:P(A;;FA;;;SY)(A;;FA;;;BA)")
	if err != nil {
		return 0, err
	}
	name, err := windows.NewNTUnicodeString(driveLetterLockFile)
	if err != nil {
		return 0, err
	}
	// Resolve the file against the verified directory handle. Set its owner
	// and DACL at creation so only elevated builders can take the lock.
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory:      directory,
		ObjectName:         name,
		Attributes:         windows.OBJ_CASE_INSENSITIVE,
		SecurityDescriptor: expected,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var handle windows.Handle
	var iosb windows.IO_STATUS_BLOCK
	if err := windows.NtCreateFile(&handle, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE,
		&attrs, &iosb, nil, windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		windows.FILE_OPEN_IF, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT|windows.FILE_SYNCHRONOUS_IO_NONALERT,
		0, 0); err != nil {
		return 0, err
	}
	if err := checkDriveLetterLockFile(handle, expected); err != nil {
		_ = windows.CloseHandle(handle)
		return 0, err
	}
	return handle, nil
}

func checkDriveLetterLockFile(handle windows.Handle, expected *windows.SECURITY_DESCRIPTOR) error {
	if err := checkImageBuildEntry(handle, false); err != nil {
		return err
	}
	actual, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if !protectedacl.Matches(actual, expected) {
		return errors.New("the drive-letter lock file must be owned by Administrators and grant access only to SYSTEM and Administrators")
	}
	return nil
}
