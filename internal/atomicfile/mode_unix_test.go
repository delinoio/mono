// SPDX-License-Identifier: Apache-2.0

//go:build unix

package atomicfile

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestWriteFileSetsModeAndReplacesContents(t *testing.T) { //nolint:paralleltest // Changes the process umask.
	// Not parallel: umask affects the entire test process.
	path := filepath.Join(t.TempDir(), "record.json")
	mask := syscall.Umask(0o077)
	defer syscall.Umask(mask)

	for _, content := range []string{"a", "b"} {
		if err := WriteFile(path, []byte(content), Options{Perm: 0o640, BeforeWrite: func(f *os.File) error {
			info, err := f.Stat()
			if err == nil && info.Mode().Perm() != 0o640 {
				t.Fatalf("mode before write = %v, want 0640", info.Mode().Perm())
			}
			return err
		}}); err != nil {
			t.Fatal(err)
		}
	}
	checkContent(t, path, "b")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("destination mode = %v, want 0640", info.Mode().Perm())
	}
	checkOnlyDestination(t, path)
}
