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

// failPublishLookup makes every later lookup of the publication name fail with
// cause, until the test ends.
func failPublishLookup(t *testing.T, cause error) {
	t.Helper()
	orig := lstatPublishName
	t.Cleanup(func() { lstatPublishName = orig })
	lstatPublishName = func(path string) (os.FileInfo, error) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: cause}
	}
}

// Only a lookup that succeeds keeps the staging name for good. ENOTDIR and
// ENOENT prove absence, and any other error leaves the outcome unknown.
func TestSettlePublishNameClassifiesLookupResult(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	for _, tc := range []struct {
		name                string
		err                 error
		recordOnly, unknown bool
	}{
		{name: "present", recordOnly: true},
		{name: "ENOENT", err: syscall.ENOENT},
		{name: "ENOTDIR", err: syscall.ENOTDIR},
		{name: "EIO", err: syscall.EIO, unknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			orig := lstatPublishName
			t.Cleanup(func() { lstatPublishName = orig })
			lstatPublishName = func(path string) (os.FileInfo, error) {
				if tc.err == nil {
					return nil, nil
				}
				return nil, &fs.PathError{Op: "lstat", Path: path, Err: tc.err}
			}
			e := &writeEntry{reservation: &writeReservation{Dir: t.TempDir()}, publishUnknown: true}
			e.settlePublishName()
			if e.recordOnly != tc.recordOnly || e.publishUnknown != tc.unknown {
				t.Fatalf("recordOnly=%v publishUnknown=%v", e.recordOnly, e.publishUnknown)
			}
		})
	}
}

// An ENOTDIR lookup proves that the publication name is absent, so a later
// sweep that sees it after an I/O error retires the write.
func TestWriteRetiresWhenPublishLookupChangesFromEIOToENOTDIR(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	finishWithFailedPublishLookup(t, h, req)

	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	if !exists(t, tmp) || len(recordFiles(t, h)) != 1 {
		t.Fatal("sweep cleaned up while the lookup failed with an I/O error")
	}

	failPublishLookup(t, syscall.ENOTDIR)
	h.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging link kept after an ENOTDIR lookup")
	}
	assertRetired(t, h, req.GetWriteId())
	assertRegularFile(t, target, "partial")
}

// A private write workspace that became a regular file makes the real lookup
// of the publication name fail with ENOTDIR.
func TestWriteRetiresWhenWriteWorkspaceBecomesRegularFile(t *testing.T) { //nolint:paralleltest // Not parallel: replaces lstatPublishName, which other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	restore := finishWithFailedPublishLookup(t, h, req)
	restore()

	h.srv.writes.mu.Lock()
	workspace := filepath.Dir(h.srv.writes.entries[req.GetWriteId()].reservation.Dir)
	h.srv.writes.mu.Unlock()
	replaceDirWithFile(t, workspace, "regular")

	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	assertRetired(t, h, req.GetWriteId())
	assertRegularFile(t, target, "partial")
	assertRegularFile(t, workspace, "regular")
}

// assertRetired checks that the record is gone and that the entry goes away
// when its publication fence expires.
func assertRetired(t *testing.T, h *harness, id string) {
	t.Helper()
	if got := recordFiles(t, h); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
	h.clock.Advance(ExpiredMemory)
	h.srv.Sweep()
	h.srv.writes.mu.Lock()
	defer h.srv.writes.mu.Unlock()
	if _, ok := h.srv.writes.entries[id]; ok {
		t.Fatal("entry kept after the publication fence expired")
	}
}
