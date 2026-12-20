// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeFileInfo reports a logical size without any file on disk, so the size
// cases never allocate multi-GiB files (notably on non-sparse Windows volumes).
type fakeFileInfo struct {
	size int64
	mode fs.FileMode
}

func (f fakeFileInfo) Name() string       { return "rootfs.ext4" }
func (f fakeFileInfo) Size() int64        { return f.size }
func (f fakeFileInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (f fakeFileInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeFileInfo) Sys() any           { return nil }

func TestCheckLinuxBaseDiskSize(t *testing.T) {
	t.Parallel()
	const gib = 1 << 30
	for _, tc := range []struct {
		name         string
		bytes        int64
		requestedGiB int64
		wantError    string
	}{
		{"smaller", 2 * gib, 1, "needs at least 2 GiB of disk (requested 1 GiB)"},
		{"equal", 2 * gib, 2, ""},
		{"larger", 2 * gib, 3, ""},
		{"partial GiB rounds up", 2*gib + 1, 2, "needs at least 3 GiB of disk (requested 2 GiB)"},
		{"maximum valid request", 2*gib + 1, (1 << 33) - 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkLinuxBaseDiskInfo(fakeFileInfo{size: tc.bytes}, tc.requestedGiB)
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var sizeErr *DiskSizeError
			if !errors.Is(err, ErrUnsupported) || !errors.As(err, &sizeErr) || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("disk check = %v, want ErrUnsupported DiskSizeError with %q", err, tc.wantError)
			}
		})
	}
}

func TestCheckLinuxBaseDiskSizeRealFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	file := filepath.Join(dir, "rootfs.ext4")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckLinuxBaseDiskSize(file, 1); err != nil {
		t.Fatalf("small regular file: %v", err)
	}
	for name, path := range map[string]string{
		"missing":   filepath.Join(dir, "missing.ext4"),
		"directory": dir,
	} {
		err := CheckLinuxBaseDiskSize(path, 1)
		if !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "the Linux base image is missing") {
			t.Fatalf("%s: disk check = %v, want ErrUnsupported missing image", name, err)
		}
	}
}

// TestCheckLinuxBaseDiskSizeLookupFailure checks that a lookup failure other
// than an absent path keeps its cause and is not reported as a missing image.
func TestCheckLinuxBaseDiskSizeLookupFailure(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("creating a symbolic link needs a privilege on Windows")
	}
	dir := t.TempDir()
	loop := filepath.Join(dir, "loop.ext4")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	err := CheckLinuxBaseDiskSize(loop, 1)
	if err == nil {
		t.Fatal("disk check passed for a self-referencing link")
	}
	if errors.Is(err, ErrUnsupported) || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("disk check = %v, must be neither ErrUnsupported nor ErrNotExist", err)
	}
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("disk check = %v, want the underlying *fs.PathError", err)
	}
	if !strings.Contains(err.Error(), "the Linux base image lookup failed") || strings.Contains(err.Error(), "is missing") {
		t.Fatalf("disk check = %q, want a lookup failure message", err)
	}
}
