// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// unreadableParent returns a directory with the given mode, which denies read
// access, together with the state directory "state" inside it. It creates the
// state directory first when existing is set.
func unreadableParent(t *testing.T, mode os.FileMode, existing bool) (parent, state string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root may open a directory without read access")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent = filepath.Join(base, "parent")
	state = filepath.Join(parent, "state")
	create := parent
	if existing {
		create = state
	}
	if err := os.MkdirAll(create, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, mode); err != nil {
		t.Fatal(err)
	}
	// TempDir removal has to list the directory.
	t.Cleanup(func() {
		if err := os.Chmod(parent, 0o700); err != nil {
			t.Error(err)
		}
	})
	return parent, state
}

// recordFileSystemSyncs replaces syncStateFileSystem for one test. It records
// each path and returns result.
func recordFileSystemSyncs(t *testing.T, result error) *[]string {
	t.Helper()
	original := syncStateFileSystem
	t.Cleanup(func() { syncStateFileSystem = original })
	var synced []string
	syncStateFileSystem = func(path string) error {
		if _, err := os.Stat(filepath.Join(path, "writes")); err == nil {
			return errors.New("writes/ exists before the state path is durable")
		}
		synced = append(synced, path)
		return result
	}
	return &synced
}

// A state path component created in a write and search only directory is made
// durable by a flush of the file system, before the record directories exist.
func TestNewFlushesFileSystemForUnreadableParent(t *testing.T) { //nolint:paralleltest // Replaces syncStateFileSystem.
	_, state := unreadableParent(t, 0o300, false)
	synced := recordFileSystemSyncs(t, nil)
	srv, err := New(Config{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if !slices.Equal(*synced, []string{state}) {
		t.Fatalf("file system flushes = %q, want %q", *synced, state)
	}
}

// A failed or unavailable file system flush fails New with an error that omits
// the path, before any record directory exists.
func TestNewUnreadableParentFlushFailureFailsStart(t *testing.T) { //nolint:paralleltest // Replaces syncStateFileSystem.
	injected := errors.New("injected sync failure")
	for name, tc := range map[string]struct{ result, want error }{
		"failed":      {result: injected, want: injected},
		"unavailable": {result: errors.ErrUnsupported, want: fs.ErrPermission},
	} {
		t.Run(name, func(t *testing.T) {
			_, state := unreadableParent(t, 0o300, false)
			recordFileSystemSyncs(t, tc.result)
			srv, err := New(Config{StateDir: state})
			if err == nil {
				srv.Close()
				t.Fatal("New ignored a state path directory that it did not flush")
			}
			if !errors.Is(err, tc.want) || strings.Contains(err.Error(), filepath.Dir(state)) {
				t.Fatalf("error %q does not wrap %v or contains the path", err, tc.want)
			}
			if _, serr := os.Stat(filepath.Join(state, "writes")); !errors.Is(serr, fs.ErrNotExist) {
				t.Fatalf("writes/ stat = %v, want not exist", serr)
			}
		})
	}
}

// A search only directory holds nothing that the helper created, so it needs no
// flush.
func TestNewSkipsSearchOnlyStateParent(t *testing.T) { //nolint:paralleltest // Replaces syncStateFileSystem.
	_, state := unreadableParent(t, 0o100, true)
	synced := recordFileSystemSyncs(t, nil)
	srv, err := New(Config{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if len(*synced) != 0 {
		t.Fatalf("unexpected file system flushes %q", *synced)
	}
}

// The system flush lets Linux start below a write and search only directory.
// Other Unix systems have no such flush and refuse to start.
func TestNewUnreadableParentSystemFlush(t *testing.T) {
	t.Parallel()
	_, state := unreadableParent(t, 0o300, false)
	srv, err := New(Config{StateDir: state})
	if err == nil {
		srv.Close()
	}
	if runtime.GOOS == "linux" && err != nil {
		t.Fatalf("New: %v", err)
	}
	if runtime.GOOS != "linux" && !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("New error = %v, want a permission error", err)
	}
}
