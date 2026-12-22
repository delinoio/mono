// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeCleanupTB records the errors that removeWorkOnCleanup reports and
// runs the registered cleanups in reverse order, like testing.T.
type fakeCleanupTB struct {
	cleanups []func()
	errors   []string
}

func (f *fakeCleanupTB) Helper()           {}
func (f *fakeCleanupTB) Cleanup(fn func()) { f.cleanups = append(f.cleanups, fn) }
func (f *fakeCleanupTB) Errorf(format string, args ...any) {
	f.errors = append(f.errors, fmt.Sprintf(format, args...))
}

func (f *fakeCleanupTB) runCleanups() {
	for i := len(f.cleanups) - 1; i >= 0; i-- {
		f.cleanups[i]()
	}
}

// makeReadOnlyState creates the layout of the export fixture: a read-only
// directory with a data file in it, below a fake agent state directory.
func makeReadOnlyState(t *testing.T, work string) (dir string) {
	t.Helper()
	dir = filepath.Join(work, "agent-0", "state", "read-only")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "data.bin"), []byte("data"), 0o664); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	return dir
}

func TestRemoveWorkOnCleanupReadOnlyState(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the read-only directory fixture is checked on Linux")
	}
	if os.Geteuid() == 0 {
		t.Skip("root removes a file below a read-only directory without the fix")
	}
	work := t.TempDir()
	dir := makeReadOnlyState(t, work)
	t.Cleanup(func() {
		// A failed assertion must not leave a read-only directory behind
		// for the TempDir cleanup.
		_ = os.Chmod(dir, 0o755)
	})

	f := &fakeCleanupTB{}
	removeWorkOnCleanup(f, work)
	// A stand-in for the stop callback of a service: registered after the
	// removal, so it runs before it and still sees the state.
	var modeInStop os.FileMode
	var statErr error
	f.Cleanup(func() {
		info, err := os.Stat(dir)
		if err != nil {
			statErr = err
			return
		}
		modeInStop = info.Mode().Perm()
	})
	f.runCleanups()

	if statErr != nil {
		t.Fatalf("stop callback: Stat: %v, want the state to exist", statErr)
	}
	if modeInStop != 0o555 {
		t.Errorf("mode in the stop callback = %o, want 555", modeInStop)
	}
	if _, err := os.Lstat(work); !os.IsNotExist(err) {
		t.Errorf("Lstat(work) = %v, want not exist", err)
	}
	if len(f.errors) != 0 {
		t.Errorf("reported errors %q, want none", f.errors)
	}
}

func TestRemoveWorkOnCleanupReportsRemovalError(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("a read-only parent directory is checked on Linux")
	}
	if os.Geteuid() == 0 {
		t.Skip("root removes a directory below a read-only parent")
	}
	parent := t.TempDir()
	work := filepath.Join(parent, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	// The parent cannot be written, so work cannot be unlinked, and
	// fsutil.RemoveAll only makes the directories below work writable.
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

	f := &fakeCleanupTB{}
	removeWorkOnCleanup(f, work)
	f.runCleanups()
	if len(f.errors) != 1 || !strings.Contains(f.errors[0], work) {
		t.Fatalf("reported errors %q, want one that names %s", f.errors, work)
	}
}
