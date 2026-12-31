// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/protectedacl"
)

func lockWindowsISO(ctx context.Context, path string) (func(), error) {
	return lockWindowsISOWithContention(ctx, path, nil)
}

func lockWindowsISOWithContention(ctx context.Context, path string, onContention func()) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := imageBuildLockDirectory()
	if err != nil {
		return nil, err
	}
	directory, err := openISOLockDirectory(dir)
	if err != nil {
		return nil, fmt.Errorf("open the ISO lock directory: %w", err)
	}
	defer windows.CloseHandle(directory)
	return lockISOFile(ctx, dir, path, onContention)
}

func imageBuildLockDirectory() (string, error) {
	// Program Files restricts who can create the shared lock directory.
	programFiles, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", fmt.Errorf("find Program Files: %w", err)
	}
	return filepath.Join(programFiles, "OwnSand-ImageBuildLocks"), nil
}

// openISOLockDirectory gives elevated builders the same directory across
// sessions and users. Reject pre-existing directories with insecure ownership
// or permissions.
func openISOLockDirectory(dir string) (windows.Handle, error) {
	const sddl = "O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	expected, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return 0, &fs.PathError{Op: "prepare permissions for", Path: dir, Err: err}
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, &fs.PathError{Op: "encode", Path: dir, Err: err}
	}
	attributes := windows.SecurityAttributes{
		Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: expected,
	}
	if err := windows.CreateDirectory(name, &attributes); err != nil && !errors.Is(err, fs.ErrExist) {
		return 0, &fs.PathError{Op: "create", Path: dir, Err: err}
	}
	handle, err := windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES|windows.FILE_TRAVERSE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return 0, &fs.PathError{Op: "open", Path: dir, Err: err}
	}
	if err := checkISOLockDirectory(handle, expected); err != nil {
		windows.CloseHandle(handle)
		return 0, &fs.PathError{Op: "verify", Path: dir, Err: err}
	}
	return handle, nil
}

func checkISOLockDirectory(handle windows.Handle, expected *windows.SECURITY_DESCRIPTOR) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return errors.New("the image build lock directory must be a regular directory")
	}
	actual, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if !protectedacl.Matches(actual, expected) {
		return errors.New("the image build lock directory must be owned by Administrators and grant access only to SYSTEM and Administrators")
	}
	return nil
}

func lockISOFile(ctx context.Context, dir, path string, onContention func()) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := sha256.Sum256([]byte(isoLockKey(path)))
	handle, err := openPathLockFile(filepath.Join(dir, fmt.Sprintf("%x.lock", key)))
	if err != nil {
		return nil, fmt.Errorf("open the lock file: %w", err)
	}
	release, err := lockWindowsFile(ctx, handle, onContention)
	if err != nil {
		return nil, err
	}
	return func() { _ = release() }, nil
}

func openPathLockFile(path string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	// Keep the file after release so all processes continue to lock the same
	// file. Omit delete sharing while any builder has the file open.
	return windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
}

// lockWindowsFile owns handle. It closes it on failure or when the caller
// releases the lock.
func lockWindowsFile(ctx context.Context, handle windows.Handle, onContention func()) (func() error, error) {
	locked := false
	defer func() {
		if !locked {
			_ = windows.CloseHandle(handle)
		}
	}()
	const pollInterval = 50 * time.Millisecond
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var offset windows.Overlapped
		err := windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset)
		if err == nil {
			locked = true
			return func() error {
				unlockErr := windows.UnlockFileEx(handle, 0, 1, 0, &windows.Overlapped{})
				return errors.Join(unlockErr, windows.CloseHandle(handle))
			}, nil
		}
		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, fmt.Errorf("lock the file: %w", err)
		}
		if onContention != nil {
			onContention()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-poll.C:
		}
	}
}
