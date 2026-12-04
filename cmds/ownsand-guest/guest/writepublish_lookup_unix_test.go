// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"io/fs"
	"os"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// finishWithFailedPublishLookup finishes a partial write while the lookup of
// the private publication name after the rename fails with an I/O error. The
// lookup keeps failing until the returned function is called.
func finishWithFailedPublishLookup(t *testing.T, h *harness, req *ownsandv1.WriteFileRequest) (restore func()) {
	t.Helper()
	orig := lstatPublishName
	t.Cleanup(func() { lstatPublishName = orig })
	lstatPublishName = func(path string) (os.FileInfo, error) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: errors.New("input/output error")}
	}
	finish := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: req.GetWriteId(), Path: req.GetPath(), BindingSalt: make([]byte, 32),
		Offset: int64(len(req.GetData())), Finish: &ownsandv1.WriteFileFinish{SizeBytes: int64(len(req.GetData()))},
	}
	resp, errd := h.write(finish)
	if errd != nil || !resp.GetFinished() {
		t.Fatalf("finish %v %v", resp, errd)
	}
	return func() { lstatPublishName = orig }
}

// A transient error at the lookup after the rename does not show whether the
// publication name remains. The finish keeps its success and the destination
// bytes, and the record stays until a later sweep or a restart cleans the
// staging link.
func TestWriteFinishKeepsRecordWhenPostRenameLookupFails(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	restore := finishWithFailedPublishLookup(t, h, req)

	assertRegularFile(t, target, "partial")
	if !exists(t, tmp) {
		t.Fatal("staging link removed although the lookup was indeterminate")
	}
	if got := recordFiles(t, h); len(got) != 1 {
		t.Fatalf("records after the indeterminate finish: %v", got)
	}

	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	if !exists(t, tmp) || len(recordFiles(t, h)) != 1 {
		t.Fatal("sweep cleaned up while the lookup still failed")
	}
	assertRegularFile(t, target, "partial")

	restore()
	h.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging link kept after the lookup recovered")
	}
	if got := recordFiles(t, h); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
	assertRegularFile(t, target, "partial")
}

// The retained record and publication fence let the next helper process
// clean the staging link without touching the destination.
func TestWriteRestartCleansStagingAfterFailedPostRenameLookup(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	restore := finishWithFailedPublishLookup(t, h, req)
	restore()
	if !exists(t, tmp) || len(recordFiles(t, h)) != 1 {
		t.Fatal("staging link or record missing before the restart")
	}

	// A publication fence marks the write as expired at startup, so the
	// restart removes the staging link and the record.
	h2 := restart(t, h, nil)
	releaseOnCleanup(t, h2)
	if exists(t, tmp) {
		t.Fatal("staging link kept after the restart")
	}
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("record kept after the restart: %v", got)
	}
	assertRegularFile(t, target, "partial")
}
