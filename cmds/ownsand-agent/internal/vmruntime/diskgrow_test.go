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

	path := filepath.Join(t.TempDir(), "disk.img")
	if err := GrowDiskImage(path, 4<<20); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("grow missing disk: got %v, want %v", err, fs.ErrNotExist)
	}
	content := bytes.Repeat([]byte{7}, 1<<20)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := GrowDiskImage(path, 512<<10); err != nil {
		t.Fatal(err)
	}
	unchanged, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(unchanged, content) {
		t.Fatalf("smaller size changed the disk (got %d bytes, want %d)", len(unchanged), len(content))
	}
	if err := GrowDiskImage(path, 4<<20); err != nil {
		t.Fatal(err)
	}
	grown, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(grown) != 4<<20 {
		t.Fatalf("grown disk has %d bytes, want %d", len(grown), 4<<20)
	}
	if !bytes.Equal(grown[:len(content)], content) {
		t.Fatal("growth changed the original bytes")
	}
	for i, b := range grown[len(content):] {
		if b != 0 {
			t.Fatalf("extended byte %d is %d, want zero", i, b)
		}
	}
}
