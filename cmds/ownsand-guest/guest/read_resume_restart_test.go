// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

// A read_id whose snapshot an earlier helper process owned must not be
// snapshotted again: the file may have changed, and the agent would stitch the
// old prefix to the new data.
func TestReadResumeAfterHelperRestartFailsInsteadOfMixingVersions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(t.TempDir(), "data")
	const versionA, versionB = "AAAAAAAAAA", "BBBBBBBBBB"
	if err := os.WriteFile(src, []byte(versionA), 0o600); err != nil {
		t.Fatal(err)
	}
	first := newHarness(t, func(cfg *Config) { cfg.StateDir = dir })
	req := readReq(t, src)
	req.Offset = 0
	requireReadPayload(t, first, req, versionA)
	first.waitReadCallsEnded(req.GetReadId())
	if err := first.srv.Close(); err != nil {
		t.Fatal(err)
	}

	// Same size as version A, so only the content tells the versions apart.
	if err := os.WriteFile(src, []byte(versionB), 0o600); err != nil {
		t.Fatal(err)
	}
	second := newHarness(t, func(cfg *Config) { cfg.StateDir = dir })
	resume := &ownsandv1.ReadFileRequest{
		SandboxId: req.GetSandboxId(), ReadId: req.GetReadId(), Path: src,
		BindingSalt: req.GetBindingSalt(), Offset: 4,
	}
	data, _, got := second.readAll(resume)
	if got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED {
		t.Fatalf("resume after restart: data %q, error %v, want aborted", data, got)
	}
	// The aborted resume must not leak any bytes of the changed file first.
	if len(data) != 0 {
		t.Fatalf("resume after restart returned %q before ABORTED, want no bytes", data)
	}

	// A new read_id and a nonzero first offset are unaffected.
	fresh := readReq(t, src)
	fresh.Offset = 4
	data, size, got := second.readAll(fresh)
	if got != nil || string(data) != versionB[4:] || size != int64(len(versionB)) {
		t.Fatalf("fresh offset read: %q, size %d, error %v", data, size, got)
	}
}

// A retry without a restart keeps its snapshot, and expiry frees the read_id.
func TestReadResumeWithoutRestartKeepsSnapshotAndExpiryClearsMarker(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	src := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(src, []byte("version-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := readReq(t, src)
	requireReadPayload(t, h, req, "version-a")
	h.waitReadCallsEnded(req.GetReadId())
	if err := os.WriteFile(src, []byte("version-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	requireReadPayload(t, h, req, "version-a")
	h.waitReadCallsEnded(req.GetReadId())

	h.clock.Advance(OperationRetention)
	h.srv.Sweep()
	h.clock.Advance(ExpiredMemory)
	h.srv.Sweep()
	requireReadPayload(t, h, req, "version-b")
}

// A replacement keeps the markers that it finds, whatever their age by its wall
// clock, and removes them after the inherited retention.
func TestReadInheritedMarkerExpiresAfterRetention(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(src, []byte("version-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	first := newHarness(t, func(cfg *Config) { cfg.StateDir = dir })
	req := readReq(t, src)
	requireReadPayload(t, first, req, "version-a")
	first.waitReadCallsEnded(req.GetReadId())
	// The end of the last call only queues the idle marker update, and a
	// shutdown that wins the race drops it. A marker that is still active at
	// the next start counts as an interrupted read and is retained, so the
	// restart must see the idle marker on disk.
	waitMarkerQuiet(t, first.srv.reads)
	requireMarkerState(t, first.srv.reads, req.GetReadId(), markerStateIdle)
	if err := first.srv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("version-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := newHarness(t, func(cfg *Config) { cfg.StateDir = dir })
	second.clock.Advance(inheritedMarkerRetention - time.Minute)
	second.srv.Sweep()
	data, _, got := second.readAll(req)
	if got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || len(data) != 0 {
		t.Fatalf("resume within the retention: data %q, error %v, want aborted", data, got)
	}
	second.waitReadCallsEnded(req.GetReadId())
	second.clock.Advance(inheritedMarkerRetention)
	second.srv.Sweep()
	requireReadPayload(t, second, req, "version-b")
}

// A marker lookup that fails for a reason other than absence leaves the
// marker state unknown. The read fails with the mapped file system error and
// serves no bytes of a newer file version, and neither a snapshot nor a marker
// change comes out of it. A retry after the fault clears sees the retained
// marker and aborts.
func TestReadMarkerLookupErrorFailsInsteadOfSnapshotting(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want ownsandv1.ErrorCode
	}{
		{"io error", syscall.EIO, ownsandv1.ErrorCode_ERROR_CODE_INTERNAL},
		{"permission denied", fmt.Errorf("stat marker: %w", syscall.EACCES), ownsandv1.ErrorCode_ERROR_CODE_PERMISSION_DENIED},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			src := filepath.Join(t.TempDir(), "data")
			const versionA, versionB = "AAAAAAAAAA", "BBBBBBBBBB"
			if err := os.WriteFile(src, []byte(versionA), 0o600); err != nil {
				t.Fatal(err)
			}
			first := newHarness(t, func(cfg *Config) { cfg.StateDir = dir })
			req := readReq(t, src)
			requireReadPayload(t, first, req, versionA)
			first.waitReadCallsEnded(req.GetReadId())
			if err := first.srv.Close(); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(src, []byte(versionB), 0o600); err != nil {
				t.Fatal(err)
			}

			second := newHarness(t, func(cfg *Config) { cfg.StateDir = dir })
			marker := second.srv.reads.readIDMarker(req.GetReadId())
			before, err := os.Stat(marker)
			if err != nil {
				t.Fatalf("marker before the restart read: %v", err)
			}
			second.srv.reads.statMarker = func(string) error { return tc.err }
			resume := &ownsandv1.ReadFileRequest{
				SandboxId: req.GetSandboxId(), ReadId: req.GetReadId(), Path: src,
				BindingSalt: req.GetBindingSalt(), Offset: 4,
			}
			data, _, got := second.readAll(resume)
			if got.GetCode() != tc.want || len(data) != 0 {
				t.Fatalf("resume during a lookup fault: data %q, error %v, want %v and no bytes", data, got, tc.want)
			}
			second.waitReadCallsEnded(req.GetReadId())
			if files := filesUnder(t, second.srv.reads.dir); len(files) != 0 {
				t.Fatalf("snapshot files after a failed lookup: %v", files)
			}
			after, err := os.Stat(marker)
			if err != nil || !after.ModTime().Equal(before.ModTime()) {
				t.Fatalf("marker after a failed lookup: %v, mtime %v, want %v", err, after, before.ModTime())
			}

			// The fault clears: the retained marker aborts the retry, still with
			// no replacement bytes.
			second.srv.reads.statMarker = nil
			data, _, got = second.readAll(resume)
			if got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_ABORTED || len(data) != 0 {
				t.Fatalf("resume after the fault cleared: data %q, error %v, want aborted", data, got)
			}
		})
	}
}

// A lookup that reports absence, wrapped or not, is the control: the read
// snapshots the current file.
func TestReadMarkerLookupAbsenceSnapshots(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	src := filepath.Join(t.TempDir(), "data")
	if err := os.WriteFile(src, []byte("version-a"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.srv.reads.statMarker = func(path string) error {
		return &os.PathError{Op: "stat", Path: path, Err: syscall.ENOENT}
	}
	requireReadPayload(t, h, readReq(t, src), "version-a")
}
