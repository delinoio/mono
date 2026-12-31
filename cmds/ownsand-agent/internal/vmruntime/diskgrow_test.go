// SPDX-License-Identifier: FSL-1.1-ALv2

package vmruntime

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestGrowDiskImage(t *testing.T) {
	t.Parallel()
	const initialSize = 1 << 20
	original := bytes.Repeat([]byte{0x12, 0x34, 0x56, 0x78}, initialSize/4)
	path := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, size := range []int64{initialSize / 2, initialSize} {
		if err := GrowDiskImage(path, size); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, original) {
			t.Fatalf("request for %d bytes changed the %d-byte disk", size, initialSize)
		}
	}
	const grownSize = 4 << 20
	if err := GrowDiskImage(path, grownSize); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != grownSize {
		t.Fatalf("disk size = %d, want %d", len(got), grownSize)
	}
	if !bytes.Equal(got[:initialSize], original) {
		t.Fatal("disk growth changed the original bytes")
	}
	if !bytes.Equal(got[initialSize:], make([]byte, grownSize-initialSize)) {
		t.Fatal("disk growth added nonzero bytes")
	}
}

func TestGrowDiskImageMissing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "missing.img")
	if err := GrowDiskImage(path, 1<<20); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("GrowDiskImage error = %v, want fs.ErrNotExist", err)
	}
}
