// SPDX-License-Identifier: Apache-2.0

//go:build unix

package atomicfile

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Not parallel: syscall.Umask changes the umask of the whole process.
func TestWriteFileSetsModeDespiteUmask(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
	old := syscall.Umask(0o077)
	t.Cleanup(func() { syscall.Umask(old) })
	dir := t.TempDir()
	path := filepath.Join(dir, "p")
	for _, content := range []string{"a", "b"} {
		if err := WriteFile(path, []byte(content), Options{Perm: 0o640}); err != nil {
			t.Fatal(err)
		}
	}
	if got := readString(t, path); got != "b" {
		t.Fatalf("content = %q, want b", got)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, want 0640", st.Mode().Perm())
	}
	if names := dirNames(t, dir); len(names) != 1 {
		t.Fatalf("directory entries = %v, want only the destination", names)
	}
}
