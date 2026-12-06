// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// recordStateDirSyncs replaces syncRecordDirectory for one test. It records
// each synced directory with the names that existed below it at that moment,
// and fails the sync of a directory for which fail returns an error.
func recordStateDirSyncs(t *testing.T, fail func(dir string) error) *[]string {
	t.Helper()
	original := syncRecordDirectory
	t.Cleanup(func() { syncRecordDirectory = original })
	var synced []string
	syncRecordDirectory = func(dir string) error {
		synced = append(synced, dir)
		if fail != nil {
			return fail(dir)
		}
		return nil
	}
	return &synced
}

// A start on a new nested state path flushes the parent of every path
// component that it created, up to a directory that already existed, and
// flushes the state directory after it created writes/ and write-publications/,
// all before the first write is admitted.
func TestNewSyncsCreatedStateDirectoriesBeforeAdmission(t *testing.T) { //nolint:paralleltest // Replaces syncRecordDirectory.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(base, "a", "b", "state")
	var recordDirsExistedAtSync []string
	synced := recordStateDirSyncs(t, func(dir string) error {
		if dir == state {
			for _, name := range []string{"writes", "write-publications"} {
				if _, err := os.Stat(filepath.Join(state, name)); err == nil {
					recordDirsExistedAtSync = append(recordDirsExistedAtSync, name)
				}
			}
		}
		return nil
	})
	srv, err := New(Config{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	for _, dir := range []string{state, filepath.Join(base, "a", "b"), filepath.Join(base, "a"), base} {
		if !slices.Contains(*synced, dir) {
			t.Fatalf("directory %q was not synced; synced %q", dir, *synced)
		}
	}
	// The last two flushes of the state directory follow the creation of the
	// record directories, so the entries of both names reach stable storage.
	if !slices.Contains(recordDirsExistedAtSync, "writes") || !slices.Contains(recordDirsExistedAtSync, "write-publications") {
		t.Fatalf("state directory was not synced after creating the record directories: %q", recordDirsExistedAtSync)
	}
}

// A directory sync error on the state path chain fails New with an error that
// omits the path, releases the lock and leaves the created directories, and a
// restart on them repeats the sync.
func TestNewStateDirectorySyncFailureRetriesOnRestart(t *testing.T) { //nolint:paralleltest // Replaces syncRecordDirectory.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(base, "a", "state")
	parent := filepath.Join(base, "a")
	synced := recordStateDirSyncs(t, func(dir string) error {
		if dir == parent {
			return errors.New("injected sync failure")
		}
		return nil
	})
	srv, err := New(Config{StateDir: state})
	if err == nil {
		srv.Close()
		t.Fatal("New ignored a failed sync of a state path directory")
	}
	if errors.Is(err, ErrStateDirInUse) || strings.Contains(err.Error(), base) {
		t.Fatalf("error %q is an in-use error or contains the path", err)
	}
	if !strings.Contains(err.Error(), "injected sync failure") {
		t.Fatalf("error %q does not carry the cause", err)
	}
	if info, serr := os.Stat(state); serr != nil || !info.IsDir() {
		t.Fatalf("created state directory is gone: %v", serr)
	}
	if _, serr := os.Stat(filepath.Join(state, "writes")); serr == nil {
		t.Fatal("writes/ was created although the state path was not durable")
	}

	*synced = nil
	syncRecordDirectory = func(dir string) error {
		*synced = append(*synced, dir)
		return nil
	}
	restarted, err := New(Config{StateDir: state})
	if err != nil {
		t.Fatalf("restart on the existing directories: %v", err)
	}
	defer restarted.Close()
	if !slices.Contains(*synced, parent) || !slices.Contains(*synced, base) {
		t.Fatalf("restart did not repeat the pending sync; synced %q", *synced)
	}
}

// A sync error after the creation of writes/ or write-publications/ fails New
// before admission. The restart finds both directories and repeats the sync.
func TestNewRecordDirectoryParentSyncFailureRetriesOnRestart(t *testing.T) { //nolint:paralleltest // Replaces syncRecordDirectory.
	for _, name := range []string{"writes", "write-publications"} {
		t.Run(name, func(t *testing.T) {
			state, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			failing := true
			synced := recordStateDirSyncs(t, func(dir string) error {
				if !failing || dir != state {
					return nil
				}
				// The chain sync of the lock runs first and must pass; fail
				// the first state directory sync that follows the creation of
				// the directory under test.
				if _, err := os.Stat(filepath.Join(state, name)); err != nil {
					return nil
				}
				return errors.New("injected sync failure")
			})
			srv, err := New(Config{StateDir: state})
			if err == nil {
				srv.Close()
				t.Fatal("New ignored a failed sync of the state directory after creating " + name)
			}
			if strings.Contains(err.Error(), state) {
				t.Fatalf("error %q contains the path", err)
			}
			failing = false
			*synced = nil
			restarted, err := New(Config{StateDir: state})
			if err != nil {
				t.Fatalf("restart: %v", err)
			}
			defer restarted.Close()
			if !slices.Contains(*synced, state) {
				t.Fatalf("restart did not repeat the sync of the state directory; synced %q", *synced)
			}
		})
	}
}

// An existing state tree keeps working with the added syncs: a restart on it
// loads a retained publication fence, so the published ID still fails with
// not_found, and the tree is flushed again.
func TestNewExistingStateTreeKeepsPublicationFence(t *testing.T) { //nolint:paralleltest // Replaces syncRecordDirectory.
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, err := New(Config{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	id := newID(t)
	if err := first.writes.savePublication(id, first.now().Add(OperationRetention)); err != nil {
		t.Fatal(err)
	}
	first.Close()

	synced := recordStateDirSyncs(t, nil)
	second, err := New(Config{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if !slices.Contains(*synced, state) {
		t.Fatalf("restart did not sync the state directory; synced %q", *synced)
	}
	_, err = second.writes.apply(&ownsandv1.WriteFileRequest{WriteId: id, Path: filepath.Join(state, "out.bin"), Data: []byte("x")})
	wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write completion is unknown after helper restart")
}
