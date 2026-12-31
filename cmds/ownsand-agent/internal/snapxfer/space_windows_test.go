// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build windows

package snapxfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// TestIsOutOfSpaceMatchesWin32Errors checks that the codes that Windows
// returns for a full volume and a used-up quota count as out of space when
// they are wrapped the way the local filesystem calls wrap them, and that
// other local errors do not.
func TestIsOutOfSpaceMatchesWin32Errors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		cause syscall.Errno
		want  bool
	}{
		{"disk full", windows.ERROR_DISK_FULL, true},
		{"handle disk full", windows.ERROR_HANDLE_DISK_FULL, true},
		{"disk quota exceeded", windows.ERROR_DISK_QUOTA_EXCEEDED, true},
		{"access denied", windows.ERROR_ACCESS_DENIED, false},
		{"sharing violation", windows.ERROR_SHARING_VIOLATION, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, wrapped := range []error{
				&os.PathError{Op: "write", Path: "a.tar", Err: tc.cause},
				&os.LinkError{Op: "rename", Old: "a", New: "b", Err: tc.cause},
			} {
				local := fmt.Errorf("snapxfer: download part 1: %w", &LocalError{Err: wrapped})
				if got := IsOutOfSpace(local); got != tc.want {
					t.Errorf("IsOutOfSpace(%v) = %t, want %t", local, got, tc.want)
				}
				if got := IsDiskExhausted(wrapped); got != tc.want {
					t.Errorf("IsDiskExhausted(%v) = %t, want %t", wrapped, got, tc.want)
				}
				// Only a local error is out of space for a transfer.
				if IsOutOfSpace(wrapped) {
					t.Errorf("IsOutOfSpace(%v) = true for an error that is not local", wrapped)
				}
			}
		})
	}
}

// TestImportReportsWin32DiskFull checks that a Win32 disk-full error from the
// write of the temporary archive is out of space, and that the import keeps
// no temporary archive, staging directory or content.
func TestImportReportsWin32DiskFull(t *testing.T) {
	t.Parallel()
	b, parts := storeSnapshot(t, strings.Repeat("snapshot-", 2000), 4096)
	for _, cause := range []syscall.Errno{windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL} {
		tempDir := t.TempDir()
		tr := &Transfer{HTTP: b.srv.Client(), URLs: b, Logger: quietLogger(), TempDir: tempDir, archiveWriter: func(f *os.File) io.Writer {
			return &failingWriter{w: f, limit: 100, err: &os.PathError{Op: "write", Path: f.Name(), Err: cause}}
		}}
		base := t.TempDir()
		err := tr.Import(context.Background(), "snap", parts, filepath.Join(base, "content"))
		if !IsOutOfSpace(err) || !errors.Is(err, cause) {
			t.Fatalf("Import with Win32 error %d = %v, want a local out-of-space error", cause, err)
		}
		if left := listDir(t, tempDir); len(left) != 0 {
			t.Fatalf("temporary archive left behind: %v", left)
		}
		if left := listDir(t, base); len(left) != 0 {
			t.Fatalf("content or staging left behind: %v", left)
		}
	}
}
