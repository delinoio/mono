// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// These tests cover a write whose staging directory becomes a regular file
// after the first finish attempt failed. Every lookup below that file fails
// with ENOTDIR, which errors.Is does not map to fs.ErrNotExist. The staging
// file can never be reached again, so the write is retired like a write whose
// staging file was removed.

// wantRetiredWithReplacementKept checks the retirement sequence of a write
// whose staging path can no longer be reached: the first call reports the
// missing staging file, later calls report an expired write, and the next
// sweep removes the record. The replacement at path keeps its bytes and mode.
func (f *reopenFixture) wantRetiredWithReplacementKept(t *testing.T, replacement string) {
	t.Helper()
	_, err := f.m.apply(f.finish)
	wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write staging file is gone")
	if !f.entry(t).gone {
		t.Fatal("write is not marked gone")
	}
	_, err = f.m.apply(f.finish)
	wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write expired")
	record := f.m.recordPath(f.id)
	if !exists(t, record) {
		t.Fatal("write record is gone before the sweep")
	}
	f.m.sweep(f.clock.Now())
	if exists(t, record) {
		t.Fatal("write record left after the sweep")
	}
	_, err = f.m.apply(f.finish)
	wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write expired")
	st, err := os.Stat(replacement)
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0o640 {
		t.Fatalf("replacement after retirement: %v %v", st, err)
	}
	if got, err := os.ReadFile(replacement); err != nil || string(got) != "regular" {
		t.Fatalf("replacement bytes after retirement: %q %v", got, err)
	}
	if _, err := os.Lstat(f.target); !errors.Is(err, syscall.ENOTDIR) {
		t.Fatalf("target after retirement: %v, want ENOTDIR", err)
	}
}

// replaceStagingDirWithFile replaces the directory that holds the staging file
// and the target with a regular file.
func (f *reopenFixture) replaceStagingDirWithFile(t *testing.T) string {
	t.Helper()
	dir := filepath.Dir(f.target)
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("regular"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o640); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestWriteRetiresWriteWhenStagingParentBecomesFile(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (openStagingFile, publishStaging)
	// that other tests read.
	for _, mode := range []uint32{0, 0o444} {
		f := newReopenFixture(t, mode)
		f.stageAndFailFinish(t)
		replacement := f.replaceStagingDirWithFile(t)
		f.wantRetiredWithReplacementKept(t, replacement)
	}
}

func TestWriteRetiresWriteWhenReopenReportsNotDirectory(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (openStagingFile, publishStaging)
	// that other tests read.
	f := newReopenFixture(t, 0)
	f.stageAndFailFinish(t)
	failReopen(t, 1, syscall.ENOTDIR)

	_, err := f.m.apply(f.finish)
	wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write staging file is gone")
	if !f.entry(t).gone {
		t.Fatal("write is not marked gone")
	}
	_, err = f.m.apply(f.finish)
	wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND, "write expired")
}

// A reopen error that does not show an absent path leaves the write
// retryable, and an identical finish publishes the staged bytes.
func TestWriteTransientReopenErrorStaysRetryableAndPublishes(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (openStagingFile, publishStaging)
	// that other tests read.
	f := newReopenFixture(t, 0o600)
	f.stageAndFailFinish(t)
	failReopen(t, 1, syscall.EIO)

	_, err := f.m.apply(f.finish)
	wantOpError(t, err, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL, "write: file system error")
	if e := f.entry(t); e.gone || e.file != nil {
		t.Fatalf("write after transient reopen error: gone %v, file open %v", e.gone, e.file != nil)
	}
	if resp, err := f.m.apply(f.finish); err != nil || !resp.GetFinished() || resp.GetSizeBytes() != 5 {
		t.Fatalf("identical finish after the transient error: %v %v", resp, err)
	}
	if got, err := os.ReadFile(f.target); err != nil || string(got) != "hello" {
		t.Fatalf("target: %q %v", got, err)
	}
	if _, err := os.Stat(tempPath(f.target, f.id)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("staging file left: %v", err)
	}
}
