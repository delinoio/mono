// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build linux

package vmruntime

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/store"
)

// recordStateFlushes replaces the directory flush for one test and returns the
// paths that it was called with. Each call returns result.
func recordStateFlushes(t *testing.T, result error) *[]string {
	t.Helper()
	var calls []string
	t.Cleanup(store.SetSyncDirForTest(func(path string) error {
		calls = append(calls, path)
		// A flush before the removal does not make the removal durable.
		for _, name := range []string{savedStateRecordFile, savedStatePendingFile} {
			if _, err := os.Lstat(filepath.Join(path, name)); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s at the directory flush: %v, want it removed", name, err)
			}
		}
		return result
	}))
	return &calls
}

func TestInvalidateSavedStateFlushesTheRemoval(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.syncDir.
	dir := stagedState(t)
	if err := CompleteSavedState(dir); err != nil {
		t.Fatal(err)
	}
	calls := recordStateFlushes(t, nil)
	if err := InvalidateSavedState(dir); err != nil {
		t.Fatal(err)
	}
	// A repeated call flushes again, because an earlier flush can have failed.
	if err := InvalidateSavedState(dir); err != nil {
		t.Fatal(err)
	}
	if want := []string{dir, dir}; !slices.Equal(*calls, want) {
		t.Fatalf("flushed directories = %v, want %v", *calls, want)
	}
}

func TestInvalidateSavedStateReportsAFailedFlush(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.syncDir.
	dir := stagedState(t)
	if err := CompleteSavedState(dir); err != nil {
		t.Fatal(err)
	}
	errFlush := errors.New("flush failed")
	recordStateFlushes(t, errFlush)
	if err := InvalidateSavedState(dir); !errors.Is(err, errFlush) {
		t.Fatalf("invalidate = %v, want a wrapped %v", err, errFlush)
	}
	if err := ResetSavedStateDir(dir); !errors.Is(err, errFlush) {
		t.Fatalf("reset = %v, want a wrapped %v", err, errFlush)
	}
}

func TestInvalidateSavedStateDoesNotFlushAfterAFailedRemoval(t *testing.T) { //nolint:paralleltest // Not parallel: replaces store.syncDir.
	dir := stagedState(t)
	blockRecord(t, dir)
	calls := recordStateFlushes(t, nil)
	if err := InvalidateSavedState(dir); err == nil {
		t.Fatal("the invalidation succeeded with a record that cannot be removed")
	}
	if len(*calls) != 0 {
		t.Fatalf("flushed directories after a failed removal = %v", *calls)
	}
}

// The real flush accepts a directory that was never created.
func TestInvalidateSavedStateWithoutADirectory(t *testing.T) {
	t.Parallel()
	if err := InvalidateSavedState(filepath.Join(t.TempDir(), "memory-state")); err != nil {
		t.Fatal(err)
	}
}
