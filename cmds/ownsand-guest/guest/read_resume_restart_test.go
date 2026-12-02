// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"os"
	"path/filepath"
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

// Markers that no call touched for the retention time are pruned at start.
func TestReadMarkersArePrunedAtStartAfterRetention(t *testing.T) {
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
	if err := first.srv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("version-b"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := newHarness(t, func(cfg *Config) {
		cfg.StateDir = dir
		cfg.Now = func() time.Time { return time.Now().Add(OperationRetention + time.Minute) }
	})
	requireReadPayload(t, second, req, "version-b")
}
