// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckSnapshotDiskBytes(t *testing.T) {
	t.Parallel()
	const gib = 1 << 30
	for _, tc := range []struct {
		name         string
		bytes        int64
		requestedGiB int64
		wantError    string
	}{
		{"below actual capacity", 2 * gib, 1, "needs at least 2 GiB, not the requested 1 GiB"},
		{"equal to actual capacity", 2 * gib, 2, ""},
		{"above actual capacity", 2 * gib, 3, ""},
		{"partial GiB rounds up", 2*gib + 1, 2, "needs at least 3 GiB, not the requested 2 GiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := CheckSnapshotDiskBytes(tc.bytes, tc.requestedGiB)
			if tc.wantError == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var sizeErr *DiskSizeError
			if !errors.Is(err, ErrUnsupported) || !errors.As(err, &sizeErr) || sizeErr.Kind != DiskSizeSnapshot ||
				!strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("check = %v, want ErrUnsupported snapshot DiskSizeError with %q", err, tc.wantError)
			}
		})
	}
}

func TestCheckSnapshotRawDiskSize(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	disk := filepath.Join(dir, "disk.ext4")
	if err := os.WriteFile(disk, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A sparse file reports its logical length, which is what the VM sees.
	if err := os.Truncate(disk, 2<<30); err != nil {
		t.Skipf("the file system cannot hold a 2 GiB sparse file: %v", err)
	}
	if err := CheckSnapshotRawDiskSize(disk, 1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("1 GiB request = %v, want ErrUnsupported", err)
	}
	for _, gib := range []int64{2, 3} {
		if err := CheckSnapshotRawDiskSize(disk, gib); err != nil {
			t.Fatalf("%d GiB request: %v", gib, err)
		}
	}
	for name, path := range map[string]string{"missing": filepath.Join(dir, "missing"), "directory": dir} {
		err := CheckSnapshotRawDiskSize(path, 8)
		if err == nil || errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s: check = %v, want a plain error that is not ErrUnsupported", name, err)
		}
	}
}
