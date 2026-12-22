// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/delinoio/mono/internal/atomicfile"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"google.golang.org/protobuf/proto"
)

// releaseWriteFiles closes the staging files that the server holds open, as
// the exit of the helper process does. A test must call it before it removes
// or renames a staging file itself: Windows refuses to delete a file that a
// process still holds open (the helper opens it without FILE_SHARE_DELETE).
func releaseWriteFiles(h *harness) {
	h.srv.writes.mu.Lock()
	defer h.srv.writes.mu.Unlock()
	for _, e := range h.srv.writes.entries {
		if e.file != nil {
			e.file.Close()
			e.file = nil
		}
	}
}

// releaseOnCleanup closes the staging files that h holds when the test ends.
// Windows cannot delete a directory that holds an open file, and t.Cleanup
// functions run last-in first-out: call it after the t.TempDir() of the
// target directory (the harness registers its own cleanup before the test
// creates that directory), so the files close before the directory is removed.
func releaseOnCleanup(t *testing.T, h *harness) {
	t.Helper()
	t.Cleanup(func() { releaseWriteFiles(h) })
}

// restart simulates a helper restart on the same state directory and clock:
// it closes the files that the old server holds open and releases its state
// directory lock (the process exit does both) and starts a new server.
func restart(t *testing.T, h *harness, mutate func(*Config)) *harness {
	t.Helper()
	releaseWriteFiles(h)
	h.srv.Close()
	stateDir, now := h.srv.cfg.StateDir, h.clock.Now
	h2 := newHarness(t, func(c *Config) {
		c.StateDir = stateDir
		c.Now = now
		if mutate != nil {
			mutate(c)
		}
	})
	h2.clock = h.clock
	releaseOnCleanup(t, h2)
	return h2
}

func recordFiles(t *testing.T, h *harness) []string {
	t.Helper()
	items, err := os.ReadDir(filepath.Join(h.srv.cfg.StateDir, "writes"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, item := range items {
		names = append(names, item.Name())
	}
	return names
}

// exists reports whether path is present. Only a not-exist lookup error means
// "absent"; any other error (permission, ENOTDIR, I/O) fails the test so a
// broken lookup cannot be read as a successful cleanup.
func exists(t testing.TB, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return true
	case errors.Is(err, fs.ErrNotExist):
		return false
	default:
		t.Fatalf("lstat %s: %v", path, err)
		return false
	}
}

// startPartialWrite writes one non-final chunk to a new target that holds
// "old".
func startPartialWrite(t *testing.T, h *harness) (target string, req *ownsandv1.WriteFileRequest) {
	t.Helper()
	target = filepath.Join(t.TempDir(), "f")
	releaseOnCleanup(t, h)
	return target, writePartialTo(t, h, target)
}

func writePartialTo(t *testing.T, h *harness, target string) *ownsandv1.WriteFileRequest {
	t.Helper()
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	req := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: newID(t), Path: target, BindingSalt: make([]byte, 32), Data: []byte("partial")}
	if _, errd := h.write(req); errd != nil {
		t.Fatal(errd)
	}
	return req
}

// A power loss can persist the rename of a record refresh before the content of
// the new file. The fixture applies that outcome to every unsynced replacement;
// the record must still let the restarted helper remove the staging file.
func TestWriteRecordRefreshSurvivesPowerLoss(t *testing.T) { //nolint:paralleltest // Replaces writeStateFile.
	// Not parallel: every write of this package saves its records through
	// writeStateFile.
	original := writeStateFile
	t.Cleanup(func() { writeStateFile = original })
	writeStateFile = func(path string, data []byte, opts atomicfile.Options) error {
		if err := original(path, data, opts); err != nil {
			return err
		}
		if !opts.Sync {
			return os.Truncate(path, 0)
		}
		return nil
	}
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	h.clock.Advance(time.Minute)
	chunk := proto.Clone(req).(*ownsandv1.WriteFileRequest)
	chunk.Offset = int64(len(req.GetData()))
	if _, errd := h.write(chunk); errd != nil {
		t.Fatal(errd)
	}

	h2 := restart(t, h, nil)
	if got := recordFiles(t, h2); len(got) != 1 {
		t.Fatalf("records after restart: %v", got)
	}
	h2.clock.Advance(16 * time.Minute)
	h2.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging file kept after expiry")
	}
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
}

func TestWriteRecoveryExpiresStagingFileAfterRestart(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	if got := recordFiles(t, h); len(got) != 1 {
		t.Fatalf("records after the first chunk: %v", got)
	}

	h2 := restart(t, h, nil)
	if got := recordFiles(t, h2); len(got) != 1 {
		t.Fatalf("records after restart: %v", got)
	}
	// A chunk of the recovered write cannot continue: the write was lost.
	if _, errd := h2.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || !strings.Contains(errd.GetMessage(), "helper restart") {
		t.Fatalf("chunk of a recovered write: %v", errd)
	}
	fin := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 7}}
	if _, errd := h2.write(fin); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("finish of a recovered write: %v", errd)
	}
	if !exists(t, tmp) {
		t.Fatal("a rejected chunk removed the staging file")
	}

	h2.clock.Advance(14 * time.Minute)
	h2.srv.Sweep()
	if !exists(t, tmp) {
		t.Fatal("staging file removed too early after restart")
	}
	h2.clock.Advance(2 * time.Minute)
	h2.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging file kept after 15 minutes without a chunk")
	}
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Fatalf("target %q %v", got, err)
	}
	if _, errd := h2.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || !strings.Contains(errd.GetMessage(), "expired") {
		t.Fatalf("write after expiry: %v", errd)
	}
	// The expired ID is remembered for 30 minutes, then forgotten.
	h2.clock.Advance(ExpiredMemory)
	h2.srv.Sweep()
	h2.srv.writes.mu.Lock()
	left := len(h2.srv.writes.expired) + len(h2.srv.writes.entries)
	h2.srv.writes.mu.Unlock()
	if left != 0 {
		t.Fatalf("write state left after the expired memory: %d", left)
	}
}

func TestWriteExpiryOfLongStagingPath(t *testing.T) {
	t.Parallel()
	testWriteExpiryOfLongStagingPath(t, func(path string) string { return path })
}

func testWriteExpiryOfLongStagingPath(t *testing.T, requestPath func(string) string) {
	t.Helper()
	for _, tc := range []struct {
		name    string
		restart bool
		replace bool
	}{
		{name: "live"},
		{name: "recovered", restart: true},
		{name: "recovered replacement", restart: true, replace: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			part := strings.Repeat("d", 90)
			dir := requestPath(filepath.Join(t.TempDir(), part, part, part))
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			releaseOnCleanup(t, h)
			target := filepath.Join(dir, "out.txt")
			if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
				t.Fatal(err)
			}
			id := newID(t)
			staging := tempPath(target, id)
			if units := len(utf16.Encode([]rune(staging))); units <= 260 {
				t.Fatalf("staging path is only %d UTF-16 code units", units)
			}
			req := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Path: target, BindingSalt: make([]byte, 32), Data: []byte("partial")}
			if _, errd := h.write(req); errd != nil {
				t.Fatal(errd)
			}
			if _, err := os.Stat(staging); err != nil {
				t.Fatalf("staging after the first chunk: %v", err)
			}
			recordPath := filepath.Join(h.srv.cfg.StateDir, "writes", writeRecordName(id))
			if rec, err := readWriteRecord(recordPath); err != nil || rec.TmpPath != staging {
				t.Fatalf("record staging path %q, error %v", rec.TmpPath, err)
			}

			if tc.restart {
				h = restart(t, h, nil)
				assertWriteLostAfterRestart(t, h, req)
			}
			if tc.replace {
				// Keep the original file so the replacement gets a different identity.
				if err := os.Rename(staging, staging+".held"); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(staging, []byte("replacement"), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			h.clock.Advance(16 * time.Minute)
			h.srv.Sweep()
			if tc.replace {
				if got, err := os.ReadFile(staging); err != nil || string(got) != "replacement" {
					t.Fatalf("replacement after expiry: %q, error %v", got, err)
				}
			} else if _, err := os.Lstat(staging); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("staging path should be absent after expiry, stat error: %v", err)
			}
			if got := recordFiles(t, h); len(got) != 0 {
				t.Fatalf("records after expiry: %v", got)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
				t.Fatalf("target after expiry: %q, error %v", got, err)
			}
		})
	}
}

func TestWriteRecoveryTimestampRange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		last time.Time
	}{
		{"before legacy range", time.Date(1600, 1, 1, 0, 0, 0, 123456789, time.UTC)},
		{"below minimum", time.Unix(0, math.MinInt64).Add(-time.Nanosecond)},
		{"minimum", time.Unix(0, math.MinInt64)},
		{"epoch", time.Unix(0, 0)},
		{"legacy range", time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.UTC)},
		{"maximum", time.Unix(0, math.MaxInt64)},
		{"above maximum", time.Unix(0, math.MaxInt64).Add(time.Nanosecond)},
		{"after legacy range", time.Date(2300, 1, 1, 0, 0, 0, 123456789, time.UTC)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clock := &fakeClock{now: tc.last.Add(-3 * time.Second)}
			h := newHarness(t, func(c *Config) { c.Now = clock.Now })
			h.clock = clock
			target, req := startPartialWrite(t, h)
			id := req.GetWriteId()
			staging := tempPath(target, id)
			record := h.srv.writes.recordPath(id)
			clock.Advance(3 * time.Second)
			more := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Offset: 7, Data: []byte("more")}
			if _, errd := h.write(more); errd != nil {
				t.Fatal(errd)
			}

			data, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			if len(fields) != 7 || string(fields["version"]) != "4" ||
				fields["last_chunk_unix_seconds"] == nil || fields["last_chunk_nanosecond"] == nil ||
				fields["reservation"] == nil {
				t.Fatalf("expected the version-4 record shape, got %s", data)
			}

			clock.Advance(30 * time.Second)
			recovered := restart(t, h, nil)
			if _, errd := recovered.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || !strings.Contains(errd.GetMessage(), "helper restart") {
				t.Fatalf("chunk of a recovered write: %v", errd)
			}
			finish := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: id, Finish: &ownsandv1.WriteFileFinish{SizeBytes: 11}}
			if _, errd := recovered.write(finish); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
				t.Fatalf("finish of a recovered write: %v", errd)
			}
			last := recovered.srv.writes.entries[id].lastChunk
			if !last.Equal(tc.last) {
				t.Errorf("recovered last chunk: got %s, want %s", last, tc.last)
			}
			recovered.srv.Sweep()
			if !exists(t, staging) || !exists(t, record) {
				t.Fatal("staging file or record missing 30 seconds after the last chunk")
			}
			clock.Advance(OperationRetention - 30*time.Second - time.Nanosecond)
			recovered.srv.Sweep()
			if !exists(t, staging) || !exists(t, record) {
				t.Fatal("staging file or record missing 1 nanosecond before expiry")
			}
			clock.Advance(time.Nanosecond)
			recovered.srv.Sweep()
			if exists(t, staging) || exists(t, record) {
				t.Error("staging file or record still present at expiry")
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
				t.Fatalf("target %q %v", got, err)
			}
		})
	}
}

func TestWriteRecoveryUsesTimeOfLastChunk(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	h.clock.Advance(10 * time.Minute)
	more := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Offset: 7, Data: []byte("more")}
	if _, errd := h.write(more); errd != nil {
		t.Fatal(errd)
	}
	h2 := restart(t, h, nil)
	// 6 minutes after the second chunk, 16 after the first.
	h2.clock.Advance(6 * time.Minute)
	h2.srv.Sweep()
	if !exists(t, tmp) {
		t.Fatal("record was not refreshed by the second chunk")
	}
	h2.clock.Advance(10 * time.Minute)
	h2.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging file kept after 15 minutes without a chunk")
	}
}

// A chunk that fails does not extend the lifetime of the write: the live
// time and the recovery record both keep the last accepted chunk time.
func TestWriteRejectedChunkDoesNotRefreshExpiry(t *testing.T) {
	t.Parallel()
	for _, restarted := range []bool{false, true} {
		name := "live"
		if restarted {
			name = "recovered"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			target, req := startPartialWrite(t, h)
			tmp := tempPath(target, req.GetWriteId())
			h.clock.Advance(10 * time.Minute)
			// The bytes overlap the written range with other content.
			bad := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Data: []byte("PARTIAL")}
			if _, errd := h.write(bad); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
				t.Fatalf("overlapping chunk with other content: %v", errd)
			}
			cur := h
			if restarted {
				cur = restart(t, h, nil)
			}
			// 5 minutes after the rejected chunk is 15 after the accepted one.
			cur.clock.Advance(4 * time.Minute)
			cur.srv.Sweep()
			if !exists(t, tmp) {
				t.Fatal("staging file removed too early")
			}
			cur.clock.Advance(time.Minute)
			cur.srv.Sweep()
			if exists(t, tmp) {
				t.Fatal("a rejected chunk extended the lifetime of the staging file")
			}
		})
	}
}

// An accepted chunk refreshes the live time, and a finish that fails after an
// accepted chunk keeps the refreshed time in the live state and the record.
func TestWriteAcceptedChunkRefreshesExpiryBeforeFinish(t *testing.T) {
	t.Parallel()
	for _, restarted := range []bool{false, true} {
		name := "live"
		if restarted {
			name = "recovered"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			target, req := startPartialWrite(t, h)
			tmp := tempPath(target, req.GetWriteId())
			h.clock.Advance(10 * time.Minute)
			// The finish fails: the written ranges do not cover size_bytes.
			more := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Offset: 7, Data: []byte("more"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 100}}
			if _, errd := h.write(more); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
				t.Fatalf("finish with a wrong size: %v", errd)
			}
			cur := h
			if restarted {
				cur = restart(t, h, nil)
			}
			// 6 minutes after the accepted chunk, 16 after the first one.
			cur.clock.Advance(6 * time.Minute)
			cur.srv.Sweep()
			if !exists(t, tmp) {
				t.Fatal("an accepted chunk did not refresh the expiry before its failed finish")
			}
			cur.clock.Advance(9 * time.Minute)
			cur.srv.Sweep()
			if exists(t, tmp) {
				t.Fatal("staging file kept after 15 minutes without an accepted chunk")
			}
		})
	}
}

func TestWriteRecoveryClampsFutureLastChunk(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Date(2300, 1, 1, 0, 0, 0, 123456789, time.UTC)}
	h := newHarness(t, func(c *Config) { c.Now = clock.Now })
	h.clock = clock
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	// The guest clock went back by an hour (a clock set) before the restart.
	clock.Advance(-time.Hour)
	h2 := restart(t, h, nil)
	if got := h2.srv.writes.entries[req.GetWriteId()].lastChunk; !got.Equal(clock.Now()) {
		t.Fatalf("recovered last chunk: got %s, want restart time %s", got, clock.Now())
	}
	h2.clock.Advance(14 * time.Minute)
	h2.srv.Sweep()
	if !exists(t, tmp) {
		t.Fatal("staging file removed too early")
	}
	h2.clock.Advance(2 * time.Minute)
	h2.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging file of a future record never expired")
	}
}

func TestWriteRecoveryKeepsReplacedFile(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (promoteWriteRecord)
	// that other tests read.
	t.Run("canonical", func(t *testing.T) {
		testWriteRecoveryKeepsReplacedFile(t, false)
	})
	t.Run("failed promotion", func(t *testing.T) {
		testWriteRecoveryKeepsReplacedFile(t, true)
	})
}

func testWriteRecoveryKeepsReplacedFile(t *testing.T, failPromotion bool) {
	t.Helper()
	clock := &fakeClock{now: time.Date(1600, 1, 1, 0, 0, 0, 123456789, time.UTC)}
	h := newHarness(t, func(c *Config) { c.Now = clock.Now })
	h.clock = clock
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	releaseWriteFiles(h)
	// Replace the staging file by another file. The old file stays until the
	// new one exists, so that the file system cannot give its inode number to
	// the replacement.
	held := tmp + ".held"
	if err := os.Rename(tmp, held); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmp, []byte("somebody else"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(held); err != nil {
		t.Fatal(err)
	}
	var h2 *harness
	if failPromotion {
		canonical, temp := demoteRecordToTemp(t, h, req)
		h2 = restartWithFailedRecordPromotion(t, h, canonical, temp)
	} else {
		h2 = restart(t, h, nil)
	}
	assertWriteLostAfterRestart(t, h2, req)
	h2.clock.Advance(16 * time.Minute)
	h2.srv.Sweep()
	if got, err := os.ReadFile(tmp); err != nil || string(got) != "somebody else" {
		t.Fatalf("replaced file %q %v", got, err)
	}
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
	if got, _ := os.ReadFile(target); string(got) != "old" {
		t.Fatalf("target %q", got)
	}
}

// demoteRecordToTemp turns the canonical record of the write into its
// temporary file, the state that a crash between the fsync and the rename of
// the first record save leaves. It returns the paths of both names.
func demoteRecordToTemp(t *testing.T, h *harness, req *ownsandv1.WriteFileRequest) (canonical, temp string) {
	t.Helper()
	canonical = filepath.Join(h.srv.cfg.StateDir, "writes", writeRecordName(req.GetWriteId()))
	temp = canonical + ".tmp"
	if err := os.Rename(canonical, temp); err != nil {
		t.Fatal(err)
	}
	return canonical, temp
}

func TestWriteRecoveryPromotesFirstTempRecord(t *testing.T) {
	t.Parallel()
	clock := &fakeClock{now: time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC)}
	h := newHarness(t, func(c *Config) { c.Now = clock.Now })
	h.clock = clock
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	canonical, temp := demoteRecordToTemp(t, h, req)

	h2 := restart(t, h, nil)
	if exists(t, temp) || !exists(t, canonical) {
		t.Fatalf("records after restart: %v", recordFiles(t, h2))
	}
	// The write is registered as recovered, like a write with a canonical record.
	if _, errd := h2.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || !strings.Contains(errd.GetMessage(), "helper restart") {
		t.Fatalf("chunk of a recovered write: %v", errd)
	}
	h2.clock.Advance(14 * time.Minute)
	h2.srv.Sweep()
	if !exists(t, tmp) {
		t.Fatal("staging file removed too early after restart")
	}
	h2.clock.Advance(2 * time.Minute)
	h2.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging file of a promoted temporary record kept after 15 minutes")
	}
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Fatalf("target %q %v", got, err)
	}
}

// restartWithFailedRecordPromotion fails only the expected startup rename.
func restartWithFailedRecordPromotion(t *testing.T, h *harness, canonical, temp string) *harness {
	t.Helper()
	original := promoteWriteRecord
	defer func() { promoteWriteRecord = original }()
	attempts := 0
	promoteWriteRecord = func(from, to string) error {
		if from != temp || to != canonical {
			t.Fatalf("unexpected promotion from %q to %q", from, to)
		}
		attempts++
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: fs.ErrPermission}
	}
	var logs syncBuffer
	h2 := restart(t, h, func(c *Config) {
		c.Logger = slog.New(slog.NewJSONHandler(&logs, nil))
	})
	if attempts != 1 {
		t.Fatalf("promotion attempts = %d, want 1", attempts)
	}
	var warning struct {
		Message string `json:"msg"`
		Error   string `json:"error"`
	}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		if err := json.Unmarshal([]byte(line), &warning); err != nil {
			t.Fatal(err)
		}
		if warning.Message == "promote write record temporary file failed" {
			if warning.Error != fs.ErrPermission.Error() {
				t.Fatalf("promotion error = %q, want %q", warning.Error, fs.ErrPermission)
			}
			return h2
		}
	}
	t.Fatal("missing warning for failed record promotion")
	return nil
}

func assertWriteLostAfterRestart(t *testing.T, h *harness, chunk *ownsandv1.WriteFileRequest) {
	t.Helper()
	assertWriteNotFound(t, h, chunk, "write was lost in a helper restart")
}

func assertWriteNotFound(t *testing.T, h *harness, chunk *ownsandv1.WriteFileRequest, message string) {
	t.Helper()
	finish := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox,
		WriteId:   chunk.GetWriteId(),
		Finish:    &ownsandv1.WriteFileFinish{SizeBytes: int64(len(chunk.GetData()))},
	}
	for _, req := range []*ownsandv1.WriteFileRequest{chunk, finish} {
		_, errd := h.write(req)
		if errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND ||
			errd.GetMessage() != message {
			t.Fatalf("write response with finish=%t: %v, want not_found (%q)", req.GetFinish() != nil, errd, message)
		}
	}
}

func TestWriteRecoveryFailedPromotionExpiresStagingFile(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (promoteWriteRecord)
	// that other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	staging := tempPath(target, req.GetWriteId())
	canonical, temp := demoteRecordToTemp(t, h, req)
	record, err := os.ReadFile(temp)
	if err != nil {
		t.Fatal(err)
	}

	h2 := restartWithFailedRecordPromotion(t, h, canonical, temp)
	checkRecord := func() {
		t.Helper()
		if got := recordFiles(t, h2); len(got) != 1 || got[0] != filepath.Base(temp) {
			t.Fatalf("records after failed promotion: %v", got)
		}
		if got, err := os.ReadFile(temp); err != nil || !bytes.Equal(got, record) {
			t.Fatalf("temporary record changed after failed promotion: %v", err)
		}
	}
	checkRecord()
	assertWriteLostAfterRestart(t, h2, req)

	h2.clock.Advance(15*time.Minute - time.Second)
	h2.srv.Sweep()
	if got, err := os.ReadFile(staging); err != nil || string(got) != "partial" {
		t.Fatalf("staging file before expiry: %q, %v", got, err)
	}
	checkRecord()
	assertWriteLostAfterRestart(t, h2, req)

	h2.srv.writes.removeFile = func(path string) error {
		if path != staging {
			t.Fatalf("unexpected removal of %q", path)
		}
		return &fs.PathError{Op: "remove", Path: path, Err: fs.ErrPermission}
	}
	h2.clock.Advance(time.Second)
	h2.srv.Sweep()
	if !exists(t, staging) {
		t.Fatal("staging file disappeared after failed cleanup")
	}
	checkRecord()
	assertWriteNotFound(t, h2, req, "write expired")

	h2.srv.writes.removeFile = func(path string) error {
		checkRecord()
		return os.Remove(path)
	}
	h2.srv.Sweep()
	if exists(t, staging) || len(recordFiles(t, h2)) != 0 {
		t.Fatal("staging file or record survived successful cleanup retry")
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
		t.Fatalf("target after expiry: %q, %v", got, err)
	}
	assertWriteNotFound(t, h2, req, "write expired")
}

func TestWriteRecoveryFailedPromotionRetriesOnRestart(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (promoteWriteRecord)
	// that other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	canonical, temp := demoteRecordToTemp(t, h, req)

	h2 := restartWithFailedRecordPromotion(t, h, canonical, temp)
	h2.clock.Advance(5 * time.Minute)
	h3 := restart(t, h2, nil)
	if got := recordFiles(t, h3); len(got) != 1 || got[0] != filepath.Base(canonical) {
		t.Fatalf("records after restart with working promotion: %v", got)
	}
	assertWriteLostAfterRestart(t, h3, req)
	h3.clock.Advance(10 * time.Minute)
	h3.srv.Sweep()
	if exists(t, tempPath(target, req.GetWriteId())) || len(recordFiles(t, h3)) != 0 {
		t.Fatal("staging file or promoted record survived expiry")
	}
}

func TestWriteRecoveryCanonicalRecordWinsOverTempRecord(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	canonical, temp := demoteRecordToTemp(t, h, req)
	// Both records are valid for the same write. The canonical record is the
	// newer one; the temporary record is stale and carries an earlier timestamp.
	// Only the timestamp tells them apart, so a recovery that prefers the
	// temporary record expires the staging file earlier.
	rec, err := readWriteRecord(temp)
	if err != nil {
		t.Fatal(err)
	}
	stale := rec
	staleSeconds := *rec.LastSeconds - int64(time.Hour/time.Second)
	stale.LastSeconds = &staleSeconds
	data, err := json.Marshal(stale)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(temp, data, 0o600); err != nil {
		t.Fatal(err)
	}
	canonicalData, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(canonical, canonicalData, 0o600); err != nil {
		t.Fatal(err)
	}
	// Both inputs pass record validation before recovery.
	gotStale, err := readWriteRecord(temp)
	if err != nil {
		t.Fatalf("stale temporary record is invalid: %v", err)
	}
	gotCanonical, err := readWriteRecord(canonical)
	if err != nil {
		t.Fatalf("canonical record is invalid: %v", err)
	}
	if !gotStale.lastChunk.Before(gotCanonical.lastChunk) {
		t.Fatalf("timestamps are not distinguishable: stale %v, canonical %v", gotStale.lastChunk, gotCanonical.lastChunk)
	}

	h2 := restart(t, h, nil)
	if exists(t, temp) {
		t.Fatal("stale temporary record kept next to the canonical record")
	}
	if got, err := os.ReadFile(canonical); err != nil || !bytes.Equal(got, canonicalData) {
		t.Fatalf("canonical record replaced: %q %v", got, err)
	}
	// The stale timestamp is more than 15 minutes old: it would already have
	// expired the staging file at the first sweep.
	h2.srv.Sweep()
	if !exists(t, tmp) {
		t.Fatal("staging file expired by the stale temporary record")
	}
	h2.clock.Advance(16 * time.Minute)
	h2.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging file of the canonical record kept")
	}
}

func TestWriteRecoveryRetainsUnreadableCanonicalRecord(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces readWriteRecordFile, which other tests read.
	var logs syncBuffer
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	staging := tempPath(target, req.GetWriteId())
	canonical := h.srv.writes.recordPath(req.GetWriteId())
	valid, err := os.ReadFile(canonical)
	if err != nil {
		t.Fatal(err)
	}
	invalid := h.srv.writes.recordPath("malformed")
	if err := os.WriteFile(invalid, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := readWriteRecordFile
	t.Cleanup(func() { readWriteRecordFile = read })
	readWriteRecordFile = func(path string) ([]byte, error) {
		if path == canonical {
			return nil, &fs.PathError{Op: "read", Path: path, Err: fs.ErrPermission}
		}
		return read(path)
	}
	h2 := restart(t, h, func(c *Config) { c.Logger = slog.New(slog.NewJSONHandler(&logs, nil)) })
	readWriteRecordFile = read

	if _, errd := h2.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("retry for unreadable record: %v", errd)
	}
	if data, err := os.ReadFile(canonical); err != nil || !bytes.Equal(data, valid) {
		t.Fatal("canonical record was not preserved")
	}
	if exists(t, invalid) {
		t.Fatal("malformed canonical record was not removed")
	}
	out := logs.String()
	if !strings.Contains(out, "read write record failed") || !strings.Contains(out, fs.ErrPermission.Error()) ||
		strings.Contains(out, filepath.Base(canonical)) {
		t.Fatalf("expected read failure and sanitized cause: %s", out)
	}

	h3 := restart(t, h2, nil)
	if _, errd := h3.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || !strings.Contains(errd.GetMessage(), "helper restart") {
		t.Fatalf("retry for recovered write: %v", errd)
	}
	h3.clock.Advance(16 * time.Minute)
	h3.srv.Sweep()
	if exists(t, staging) || exists(t, canonical) {
		t.Fatal("staging file or canonical record survived expiry")
	}
}

func TestWriteRecoveryRemovesInvalidTempRecords(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	canonical, temp := demoteRecordToTemp(t, h, req)
	valid, err := os.ReadFile(temp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(temp); err != nil {
		t.Fatal(err)
	}
	// Records that are valid in themselves (version, timestamp, staging path,
	// identity and reservation) but sit under the wrong name or have no ID.
	// The write ID is the only field that differs from the valid record, so the
	// name check is the first failing condition. Such a record must never lead
	// to the removal of its staging file.
	var rec writeRecord
	if err := json.Unmarshal(valid, &rec); err != nil {
		t.Fatal(err)
	}
	rec.WriteID = "someone-else"
	wrongName, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	rec.WriteID = ""
	emptyID, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"wrong name": wrongName, "empty ID": emptyID} {
		decoded, err := decodeWriteRecord(data)
		if err != nil {
			t.Fatalf("%s record is invalid before the name check: %v", name, err)
		}
		if !h.srv.writes.validWriteWorkspace(decoded) {
			t.Fatalf("%s record fails workspace validation before the name check", name)
		}
	}
	rec.WriteID = "future"
	rec.Version = 99
	future, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(canonical)
	files := map[string][]byte{
		"broken" + writeRecordTempSuffix:                  []byte("{"),
		writeRecordName("wrong") + ".tmp":                 wrongName,
		writeRecordName("") + ".tmp":                      emptyID,
		writeRecordName("future") + ".tmp":                future,
		"keep-unknown-file.txt":                           []byte("x"),
		strings.TrimSuffix(writeRecordName("a"), ".json"): []byte("not a record name"),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	h2 := restart(t, h, nil)
	got := recordFiles(t, h2)
	want := map[string]bool{
		"keep-unknown-file.txt":                           true,
		strings.TrimSuffix(writeRecordName("a"), ".json"): true,
	}
	if len(got) != len(want) {
		t.Fatalf("records after restart: %v", got)
	}
	for _, name := range got {
		if !want[name] {
			t.Fatalf("records after restart: %v", got)
		}
	}
	h2.srv.writes.mu.Lock()
	n := len(h2.srv.writes.entries)
	h2.srv.writes.mu.Unlock()
	if n != 0 {
		t.Fatalf("recovered entries: %d", n)
	}
	h2.clock.Advance(time.Hour)
	h2.srv.Sweep()
	// The staging file of the discarded valid record is not tracked and stays.
	if !exists(t, tmp) {
		t.Fatal("staging file removed without a record")
	}
}

func TestWriteRecoveryRejectsInvalidSplitTimestamp(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const writeID = "split-timestamp"
	stage := tempPath(filepath.Join(dir, "target"), writeID)
	if err := os.WriteFile(stage, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	identity, err := identityOfPath(stage)
	if err != nil {
		t.Fatal(err)
	}
	wantTime := time.Unix(10413792000, 123)
	valid := writeRecord{
		Version:        writeRecordVersionSplitTime,
		WriteID:        writeID,
		TmpPath:        stage,
		Identity:       &identity,
		LastSeconds:    new(wantTime.Unix()),
		LastNanosecond: new(wantTime.Nanosecond()),
	}
	const invalidSplit = "invalid split timestamp in write record"
	for _, tc := range []struct {
		name    string
		change  func(*writeRecord)
		wantErr string
	}{
		{"valid", nil, ""},
		{"missing seconds", func(r *writeRecord) { r.LastSeconds = nil }, invalidSplit},
		{"missing nanosecond", func(r *writeRecord) { r.LastNanosecond = nil }, invalidSplit},
		{"negative nanosecond", func(r *writeRecord) { r.LastNanosecond = new(-1) }, invalidSplit},
		{"nanosecond overflow", func(r *writeRecord) { r.LastNanosecond = new(int(time.Second)) }, invalidSplit},
		{"seconds overflow", func(r *writeRecord) { r.LastSeconds = new(int64(math.MaxInt64)) }, "split timestamp out of range in write record"},
		{"mixed versions", func(r *writeRecord) { r.LastNano = new(int64(0)) }, invalidSplit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := valid
			if tc.change != nil {
				tc.change(&record)
			}
			data, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), writeRecordName(writeID))
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := readWriteRecord(path)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("readWriteRecord error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !got.lastChunk.Equal(wantTime) {
				t.Fatalf("decoded timestamp = %v, want %v", got.lastChunk, wantTime)
			}
		})
	}
}

func TestWriteRecoveryDropsTempRecordWithoutStagingFile(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (promoteWriteRecord)
	// that other tests read.
	t.Run("promoted", func(t *testing.T) {
		testWriteRecoveryDropsTempRecordWithoutStagingFile(t, false)
	})
	t.Run("failed promotion", func(t *testing.T) {
		testWriteRecoveryDropsTempRecordWithoutStagingFile(t, true)
	})
}

func testWriteRecoveryDropsTempRecordWithoutStagingFile(t *testing.T, failPromotion bool) {
	t.Helper()
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	releaseWriteFiles(h)
	if err := os.Remove(tempPath(target, req.GetWriteId())); err != nil {
		t.Fatal(err)
	}
	canonical, temp := demoteRecordToTemp(t, h, req)
	var h2 *harness
	if failPromotion {
		h2 = restartWithFailedRecordPromotion(t, h, canonical, temp)
	} else {
		h2 = restart(t, h, nil)
	}
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("records after restart: %v", got)
	}
	h2.srv.writes.mu.Lock()
	n := len(h2.srv.writes.entries)
	h2.srv.writes.mu.Unlock()
	if n != 0 {
		t.Fatalf("recovered entries: %d", n)
	}
}

func TestWriteRecoveryDropsRecordsWithoutStagingFile(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	releaseWriteFiles(h)
	if err := os.Remove(tempPath(target, req.GetWriteId())); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h.srv.cfg.StateDir, "writes")
	// A legacy record that is valid in itself (it has a staging path, an
	// identity and a timestamp) but sits under the name of another write.
	legacyStage := tempPath(filepath.Join(t.TempDir(), "legacy"), "unrelated")
	if err := os.WriteFile(legacyStage, []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyIdentity, err := identityOfPath(legacyStage)
	if err != nil {
		t.Fatal(err)
	}
	legacyNano := h.clock.Now().UnixNano()
	legacy, err := json.Marshal(writeRecord{
		Version: writeRecordVersionUnixNano, WriteID: "unrelated", TmpPath: legacyStage,
		Identity: &legacyIdentity, LastNano: &legacyNano,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeWriteRecord(legacy); err != nil {
		t.Fatalf("legacy record is invalid before the name check: %v", err)
	}
	// An unreadable record, a record under the wrong name and the temporary
	// file of an interrupted save.
	for name, content := range map[string]string{
		"broken.json":             "{not json",
		writeRecordName("other"):  string(legacy),
		"interrupted.json.tmp":    "{",
		"keep-unknown-file.txt":   "x",
		writeRecordName("future"): `{"version":99,"write_id":"future"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h2 := restart(t, h, nil)
	if got := recordFiles(t, h2); len(got) != 1 || got[0] != "keep-unknown-file.txt" {
		t.Fatalf("records after restart: %v", got)
	}
	h2.srv.writes.mu.Lock()
	n := len(h2.srv.writes.entries)
	h2.srv.writes.mu.Unlock()
	if n != 0 {
		t.Fatalf("recovered entries: %d", n)
	}
	// The write is unknown now, not expired: a first call with a path starts it.
	if _, errd := h2.write(req); errd != nil {
		t.Fatalf("restart of a dropped write: %v", errd)
	}
}

func TestWriteRecoveryRetriesStaleRecordRemoval(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (promoteWriteRecord, removeRecordFile)
	// that other tests read.
	for _, recordType := range []string{"canonical", "temporary"} {
		t.Run(recordType, func(t *testing.T) {
			h := newHarness(t, nil)
			target, req := startPartialWrite(t, h)
			id := req.GetWriteId()
			staging := tempPath(target, id)
			releaseWriteFiles(h)
			if err := os.Remove(staging); err != nil {
				t.Fatal(err)
			}
			path := h.srv.writes.recordPath(id)
			if recordType == "temporary" {
				_, path = demoteRecordToTemp(t, h, req)
			}
			record, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			originalRemove := removeRecordFile
			t.Cleanup(func() { removeRecordFile = originalRemove })
			blockRemoval := true
			attempts := 0
			removeRecordFile = func(name string) error {
				if name == path {
					attempts++
					if blockRemoval {
						return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrPermission}
					}
				}
				return originalRemove(name)
			}

			var h2 *harness
			if recordType == "temporary" {
				h2 = restartWithFailedRecordPromotion(t, h, h.srv.writes.recordPath(id), path)
			} else {
				h2 = restart(t, h, nil)
			}

			if err := os.WriteFile(staging, []byte("replacement"), 0o600); err != nil {
				t.Fatal(err)
			}
			// Use another directory so creating a new write would succeed
			// if the pending cleanup failed to reserve the ID.
			req.Path = filepath.Join(t.TempDir(), "other")
			checkPending := func(wantAttempts int) {
				t.Helper()
				assertWriteNotFound(t, h2, req, "write expired")
				if attempts != wantAttempts {
					t.Fatalf("record removal attempts = %d, want %d", attempts, wantAttempts)
				}
				if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, record) {
					t.Fatalf("pending record missing or changed: %v", err)
				}
				if files := recordFiles(t, h2); len(files) != 1 || files[0] != filepath.Base(path) {
					t.Fatalf("records while cleanup pending: %v", files)
				}
				if exists(t, tempPath(req.GetPath(), id)) {
					t.Fatal("same-ID request created a staging file during cleanup")
				}
			}
			checkPending(1)
			h2.srv.Sweep()
			checkPending(2)

			blockRemoval = false
			h2.srv.Sweep()
			if attempts != 3 || len(recordFiles(t, h2)) != 0 {
				t.Fatalf("record remains after successful retry: attempts=%d", attempts)
			}
			if _, ok := h2.srv.writes.entries[id]; ok {
				t.Fatal("pending entry remains after successful retry")
			}
			assertWriteNotFound(t, h2, req, "write expired")
			if got, err := os.ReadFile(staging); err != nil || string(got) != "replacement" {
				t.Fatalf("replacement after cleanup: %q, %v", got, err)
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "old" {
				t.Fatalf("target after cleanup: %q, %v", got, err)
			}
		})
	}
}

func TestWriteFinishedUploadSurvivesRestartAndExpiry(t *testing.T) {
	t.Parallel()
	for _, multi := range []bool{false, true} {
		name := "single chunk"
		if multi {
			name = "multiple chunks"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			req := newInterruptedWrite(t, h)
			target := req.GetPath()
			req.Data = []byte("final")
			req.Finish = &ownsandv1.WriteFileFinish{SizeBytes: 5}
			if multi {
				first := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Path: target, BindingSalt: make([]byte, 32), Data: []byte("fi")}
				if _, errd := h.write(first); errd != nil {
					t.Fatal(errd)
				}
				req.Offset, req.Data = 2, []byte("nal")
			}
			if resp, errd := h.write(req); errd != nil || !resp.GetFinished() {
				t.Fatalf("finish %v %v", resp, errd)
			}
			if got := recordFiles(t, h); len(got) != 0 {
				t.Fatalf("staging record kept after finish: %v", got)
			}
			h = restart(t, h, nil)
			if got, err := os.ReadFile(target); err != nil || string(got) != "final" {
				t.Fatalf("target after restart %q %v", got, err)
			}
			fresh := &ownsandv1.WriteFileRequest{
				SandboxId: testSandbox, WriteId: newID(t), Path: target, BindingSalt: make([]byte, 32),
				Data: []byte("later"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 5},
			}
			if resp, errd := h.write(fresh); errd != nil || !resp.GetFinished() {
				t.Fatalf("fresh finish %v %v", resp, errd)
			}
			assertWriteNotFound(t, h, req, "write completion is unknown after helper restart")
			h.clock.Advance(OperationRetention)
			h.srv.Sweep()
			h = restart(t, h, nil)
			assertWriteNotFound(t, h, req, "write completion is unknown after helper restart")
			h.clock.Advance(ExpiredMemory)
			h.srv.Sweep()
			if exists(t, h.srv.writes.publicationPath(req.GetWriteId())) {
				t.Fatal("publication fence kept after retention and expired memory")
			}
			if got, err := os.ReadFile(target); err != nil || string(got) != "later" {
				t.Fatalf("target %q %v", got, err)
			}
		})
	}
}

func TestWritePublicationFencePrecedesRename(t *testing.T) { //nolint:paralleltest // Replaces publishStaging to interrupt completion.
	h := newHarness(t, nil)
	req := newInterruptedWrite(t, h)
	req.Finish = &ownsandv1.WriteFileFinish{SizeBytes: int64(len(req.GetData()))}
	stop := errors.New("simulated helper exit after rename")
	original := publishStaging
	defer func() { publishStaging = original }()
	publishStaging = func(e *writeEntry, identity fileIdentity) error {
		if !exists(t, h.srv.writes.publicationPath(e.id)) {
			t.Fatal("publication fence missing before rename")
		}
		if err := original(e, identity); err != nil {
			t.Fatal(err)
		}
		panic(stop)
	}
	func() {
		defer func() {
			if got := recover(); got != stop {
				t.Fatalf("expected to interrupt publication, got %v", got)
			}
		}()
		_, _ = h.srv.writes.apply(req)
	}()

	h = restart(t, h, nil)
	assertWriteNotFound(t, h, req, "write completion is unknown after helper restart")
	if got, err := os.ReadFile(req.GetPath()); err != nil || string(got) != "new" {
		t.Fatalf("published target %q %v", got, err)
	}
	if got := recordFiles(t, h); len(got) != 0 {
		t.Fatalf("staging cleanup after interrupted publication: %v", got)
	}
}

func TestWriteFinishRequiresPublicationFence(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	req := newInterruptedWrite(t, h)
	req.Finish = &ownsandv1.WriteFileFinish{SizeBytes: int64(len(req.GetData()))}
	blocker := h.srv.writes.publicationPath(req.GetWriteId()) + ".tmp"
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, errd := h.write(req); errd == nil {
		t.Fatal("finish succeeded without a publication fence")
	}
	if got, err := os.ReadFile(req.GetPath()); err != nil || string(got) != "old" {
		t.Fatalf("target %q %v", got, err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if resp, errd := h.write(req); errd != nil || !resp.GetFinished() {
		t.Fatalf("finish retry %v %v", resp, errd)
	}
}

func TestWriteFinishedRecordFailureIsRetriedBySweep(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target := filepath.Join(t.TempDir(), "f")
	releaseOnCleanup(t, h)
	// A record that cannot be removed (a directory with a file) does not fail
	// the finish; the sweep keeps trying.
	req := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: newID(t), Path: target, BindingSalt: make([]byte, 32), Data: []byte("x"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 1}}
	// Establish the durable intent before blocking timestamp refreshes.
	first := &ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: req.GetWriteId(), Path: target, BindingSalt: make([]byte, 32),
	}
	if _, errd := h.write(first); errd != nil {
		t.Fatal(errd)
	}
	rec := h.srv.writes.recordPath(req.GetWriteId())
	if err := os.Remove(rec); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(rec, "blocker"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Saving the record fails as well (rename onto a directory), which only logs.
	if resp, errd := h.write(req); errd != nil || !resp.GetFinished() {
		t.Fatalf("finish %v %v", resp, errd)
	}
	if got, _ := os.ReadFile(target); string(got) != "x" {
		t.Fatalf("target %q", got)
	}
	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	h.srv.writes.mu.Lock()
	_, pending := h.srv.writes.entries[req.GetWriteId()]
	h.srv.writes.mu.Unlock()
	if !pending {
		t.Fatal("the entry was forgotten while its record still exists")
	}
	if err := os.RemoveAll(rec); err != nil {
		t.Fatal(err)
	}
	h.srv.Sweep()
	h.srv.writes.mu.Lock()
	_, pending = h.srv.writes.entries[req.GetWriteId()]
	h.srv.writes.mu.Unlock()
	if !pending || exists(t, rec) {
		t.Fatal("expected only the publication fence to remain after staging cleanup")
	}
}

// A finish that succeeded but failed its staging cleanup retries the cleanup
// on a sweep while the receipt is still retained, not only after the retention
// time.
func TestWriteFinishedStagingCleanupIsRetriedWhileReceiptIsRetained(t *testing.T) { //nolint:paralleltest // Replaces the staging file remover.
	h := newHarness(t, nil)
	releaseOnCleanup(t, h)
	target := filepath.Join(t.TempDir(), "f")
	req := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: newID(t), Path: target, BindingSalt: make([]byte, 32), Data: []byte("x"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 1}}
	stage := tempPath(target, req.GetWriteId())
	rec := h.srv.writes.recordPath(req.GetWriteId())
	cleaned := func() bool {
		h.srv.writes.mu.Lock()
		defer h.srv.writes.mu.Unlock()
		entry := h.srv.writes.entries[req.GetWriteId()]
		return entry != nil && entry.stagingCleaned
	}
	var failing atomic.Bool
	failing.Store(true)
	var heal func()
	if runtime.GOOS == "windows" {
		// A Windows finish renames the staging file onto the target, so no
		// staging file is left and the remover is never called. Fail the
		// cleanup through its record instead: a record that cannot be removed
		// (a directory with a file) keeps the cleanup pending.
		first := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Path: target, BindingSalt: make([]byte, 32)}
		if _, errd := h.write(first); errd != nil {
			t.Fatal(errd)
		}
		if err := os.Remove(rec); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(rec, "blocker"), 0o700); err != nil {
			t.Fatal(err)
		}
		heal = func() {
			if err := os.RemoveAll(rec); err != nil {
				t.Fatal(err)
			}
		}
	} else {
		h.srv.writes.removeFile = func(path string) error {
			if path == stage && failing.Load() {
				return &fs.PathError{Op: "remove", Path: path, Err: fs.ErrPermission}
			}
			return os.Remove(path)
		}
		heal = func() { failing.Store(false) }
	}
	want, errd := h.write(req)
	if errd != nil || !want.GetFinished() {
		t.Fatalf("finish %v %v", want, errd)
	}
	if cleaned() {
		t.Fatal("the injected failure did not leave the cleanup pending")
	}
	if runtime.GOOS != "windows" && !exists(t, stage) {
		t.Fatal("the injected failure did not leave the staging file")
	}
	// A sweep inside the receipt window while the failure persists keeps the
	// entry and the receipt.
	h.clock.Advance(time.Minute)
	h.srv.Sweep()
	if cleaned() {
		t.Fatal("the cleanup completed while its failure persists")
	}
	if runtime.GOOS != "windows" && !exists(t, stage) {
		t.Fatal("staging file vanished while its removal still fails")
	}
	heal()
	h.clock.Advance(time.Minute)
	h.srv.Sweep()
	if !cleaned() {
		t.Fatal("the sweep did not retry the staging cleanup inside the receipt window")
	}
	if exists(t, stage) {
		t.Fatal("the staging file stayed after the retried cleanup")
	}
	if got, _ := os.ReadFile(target); string(got) != "x" {
		t.Fatalf("target %q", got)
	}
	got, errd := h.write(req)
	if errd != nil || !proto.Equal(got, want) {
		t.Fatalf("replay %v %v, want %v", got, errd, want)
	}
	// After the retention time the receipt is forgotten as before.
	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	h.srv.writes.mu.Lock()
	entry := h.srv.writes.entries[req.GetWriteId()]
	h.srv.writes.mu.Unlock()
	if entry != nil && !entry.publication {
		t.Fatal("the finished entry outlived the retention time")
	}
}

// A staging file lookup that fails for a reason other than a missing file
// (a transient I/O error, a permission denial) does not show that the file is
// gone. The record is kept and the write is registered, so the sweep retries
// the cleanup after the lookup works again.
func TestWriteRecoveryKeepsRecordWhenStagingLookupFails(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (lstatStaging)
	// that other tests read.
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	releaseWriteFiles(h)

	orig := lstatStaging
	t.Cleanup(func() { lstatStaging = orig })
	lstatStaging = func(path string) (os.FileInfo, error) {
		return nil, &fs.PathError{Op: "lstat", Path: path, Err: errors.New("input/output error")}
	}
	h2 := restart(t, h, nil)
	lstatStaging = orig

	if got := recordFiles(t, h2); len(got) != 1 {
		t.Fatalf("records after a failed lookup: %v", got)
	}
	h2.srv.writes.mu.Lock()
	_, registered := h2.srv.writes.entries[req.GetWriteId()]
	h2.srv.writes.mu.Unlock()
	if !registered {
		t.Fatal("the write was not registered as recovered")
	}
	h2.clock.Advance(16 * time.Minute)
	h2.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("staging file kept after the sweep that follows a failed lookup")
	}
	if got := recordFiles(t, h2); len(got) != 0 {
		t.Fatalf("record kept after cleanup: %v", got)
	}
}

func TestWriteCleanupRetriesAfterFailure(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	fail := true
	h.srv.writes.removeFile = func(path string) error {
		if fail {
			return &fs.PathError{Op: "remove", Path: path, Err: errors.New("device busy")}
		}
		return os.Remove(path)
	}
	h.clock.Advance(16 * time.Minute)
	h.srv.Sweep()
	if !exists(t, tmp) {
		t.Fatal("staging file vanished although its removal failed")
	}
	if got := recordFiles(t, h); len(got) != 1 {
		t.Fatalf("record must stay while the staging file stays: %v", got)
	}
	// The write is expired for callers even while its cleanup is pending.
	if _, errd := h.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("write while cleanup is pending: %v", errd)
	}
	// A restart in between recovers the record and retries.
	h2 := restart(t, h, nil)
	fail2 := true
	h2.srv.writes.removeFile = func(path string) error {
		if fail2 {
			return errors.New("device busy")
		}
		return os.Remove(path)
	}
	h2.srv.Sweep()
	if !exists(t, tmp) || len(recordFiles(t, h2)) != 1 {
		t.Fatal("cleanup must wait for a working removal")
	}
	fail2 = false
	h2.srv.Sweep()
	if exists(t, tmp) || len(recordFiles(t, h2)) != 0 {
		t.Fatal("cleanup did not finish after the removal worked")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestWriteRecoveryIntentFailureLeavesNoStageAndLogsWithoutPath(t *testing.T) {
	t.Parallel()
	var logs syncBuffer
	h := newHarness(t, func(c *Config) { c.Logger = slog.New(slog.NewJSONHandler(&logs, nil)) })
	// Without the record directory the helper cannot save the creation intent.
	if err := os.RemoveAll(filepath.Join(h.srv.cfg.StateDir, "writes")); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	releaseOnCleanup(t, h)
	target := filepath.Join(dir, "secret-name")
	req := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: newID(t), Path: target, BindingSalt: make([]byte, 32), Data: []byte("x"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 1}}
	if resp, errd := h.write(req); errd == nil || resp != nil {
		t.Fatalf("write without records: %v %v", resp, errd)
	}
	items, err := os.ReadDir(dir)
	if err != nil || len(items) != 0 {
		t.Fatalf("initialization failure left files: %v, %v", items, err)
	}
	out := logs.String()
	// The JSON handler escapes backslashes, so a Windows path in a record never
	// matches the raw output. Compare against the decoded field values.
	if found, err := logRecordsContain(out, "save write intent failed"); err != nil || !found {
		t.Fatalf("missing log for the failed intent save: %v: %s", err, out)
	}
	if found, err := logRecordsContain(out, req.GetWriteId()); err != nil || !found {
		t.Fatalf("missing log with the write id: %v: %s", err, out)
	}
	for _, secret := range []string{dir, "secret-name", h.srv.cfg.StateDir} {
		if found, err := logRecordsContain(out, secret); err != nil || found {
			t.Fatalf("log contains %q: %v: %s", secret, err, out)
		}
	}
}

// logRecordsContain reports whether any string, at any depth of any JSON log
// record in out, contains needle once its escapes are decoded. out holds one
// JSON record per line, as the slog JSON handler writes it.
func logRecordsContain(out, needle string) (bool, error) {
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var record any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			return false, err
		}
		if jsonStringsContain(record, needle) {
			return true, nil
		}
	}
	return false, nil
}

func jsonStringsContain(value any, needle string) bool {
	switch v := value.(type) {
	case string:
		return strings.Contains(v, needle)
	case []any:
		for _, item := range v {
			if jsonStringsContain(item, needle) {
				return true
			}
		}
	case map[string]any:
		for key, item := range v {
			if strings.Contains(key, needle) || jsonStringsContain(item, needle) {
				return true
			}
		}
	}
	return false
}

func TestLogRecordsContain(t *testing.T) {
	t.Parallel()
	// A Windows directory without its basename: the raw JSON holds the doubled
	// backslashes, so a plain substring check on the raw output misses it.
	const winDir = `C:\Users\sandbox\work`
	var logs syncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	logger.Info("clean record", "write_id", "w1")
	logger.Error("leaky record", "write_id", "w2", "nested", slog.GroupValue(slog.String("dir", winDir)))
	raw := logs.String()
	if strings.Contains(raw, winDir) {
		t.Fatalf("raw output unexpectedly holds the unescaped path: %s", raw)
	}
	for _, tc := range []struct {
		name   string
		out    string
		needle string
		want   bool
	}{
		{"decoded windows directory in a nested field", raw, winDir, true},
		{"escaped form is not a decoded value", raw, `C:\\Users`, false},
		{"top-level message", raw, "clean record", true},
		{"absent value", raw, "secret-name", false},
		{"empty output", "", "x", false},
		{"clean record only", strings.SplitAfter(raw, "\n")[0], winDir, false},
	} {
		got, err := logRecordsContain(tc.out, tc.needle)
		if err != nil || got != tc.want {
			t.Errorf("%s: logRecordsContain(%q) = %v, %v; want %v", tc.name, tc.needle, got, err, tc.want)
		}
	}
	if _, err := logRecordsContain("not json\n", "x"); err == nil {
		t.Error("a malformed record must be reported")
	}
}

func TestSanitizedErrorOmitsPaths(t *testing.T) {
	t.Parallel()
	_, err := os.ReadFile(filepath.Join(t.TempDir(), "secret-name"))
	got := sanitizedError(err)
	if strings.Contains(got, "secret-name") || got == "" {
		t.Fatalf("sanitized error %q", got)
	}
	if got := sanitizedError(&os.LinkError{Op: "rename", Old: "/a/secret", New: "/b/secret", Err: errors.New("denied")}); got != "denied" {
		t.Fatalf("sanitized link error %q", got)
	}
}

func TestFileIdentity(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "f")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	fromFile, err := identityOfFile(f)
	if errors.Is(err, errors.ErrUnsupported) {
		t.Skip("no file identity on this platform")
	}
	if err != nil {
		t.Fatal(err)
	}
	fromPath, err := identityOfPath(path)
	if err != nil || fromPath != fromFile {
		t.Fatalf("identity by path %v differs from identity by handle %v (%v)", fromPath, fromFile, err)
	}
	other := filepath.Join(filepath.Dir(path), "g")
	if err := os.WriteFile(other, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if otherID, err := identityOfPath(other); err != nil || otherID == fromFile {
		t.Fatalf("two files share an identity: %v %v", otherID, err)
	}
	if _, err := identityOfPath(filepath.Join(filepath.Dir(path), "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
}

func TestWriteRecoveryRetainsUnreadableTempRecord(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces readWriteRecordFile, which other tests read.
	var logs syncBuffer
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	staging := tempPath(target, req.GetWriteId())
	canonical, temp := demoteRecordToTemp(t, h, req)
	valid, err := os.ReadFile(temp)
	if err != nil {
		t.Fatal(err)
	}
	reservation, err := readWriteRecord(temp)
	if err != nil || reservation.Reservation == nil {
		t.Fatalf("reservation in the temporary record: %v", err)
	}
	read := readWriteRecordFile
	t.Cleanup(func() { readWriteRecordFile = read })
	readWriteRecordFile = func(path string) ([]byte, error) {
		if path == temp {
			return nil, &fs.PathError{Op: "read", Path: path, Err: fs.ErrPermission}
		}
		return read(path)
	}
	h2 := restart(t, h, func(c *Config) { c.Logger = slog.New(slog.NewJSONHandler(&logs, nil)) })
	readWriteRecordFile = read

	if data, err := os.ReadFile(temp); err != nil || !bytes.Equal(data, valid) || exists(t, canonical) {
		t.Fatalf("temporary record not retained untouched: %v", recordFiles(t, h2))
	}
	if !exists(t, staging) {
		t.Fatal("staging file removed")
	}
	if _, errd := h2.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("retry for unreadable temporary record: %v", errd)
	}
	out := logs.String()
	if !strings.Contains(out, "read write record temporary file failed") || !strings.Contains(out, fs.ErrPermission.Error()) ||
		strings.Contains(out, filepath.Base(temp)) {
		t.Fatalf("expected read failure and sanitized cause: %s", out)
	}
	// Expiry sweeps only records that entries own, so the retained temporary
	// record keeps its reservation.
	h2.clock.Advance(16 * time.Minute)
	h2.srv.Sweep()
	if !exists(t, temp) || !exists(t, staging) {
		t.Fatal("sweep removed the retained temporary record or its staging file")
	}

	h3 := restart(t, h2, nil)
	if exists(t, temp) || !exists(t, canonical) {
		t.Fatalf("record not promoted after the fault ended: %v", recordFiles(t, h3))
	}
	if _, errd := h3.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || !strings.Contains(errd.GetMessage(), "helper restart") {
		t.Fatalf("retry for recovered write: %v", errd)
	}
	h3.clock.Advance(16 * time.Minute)
	h3.srv.Sweep()
	if exists(t, staging) || exists(t, canonical) {
		t.Fatal("staging file or record survived expiry after promotion")
	}
}

// TestWriteRecoveryKeepsTempRecordWhenSettleLookupFails covers the two lookups
// of the temporary-record pass that are not reads of the file itself: the
// directory listing and the canonical record lookup. A failure of either must
// keep the temporary-only intent and reserve its ID, because loadRecords does
// not load a temporary file that the pass did not return.
func TestWriteRecoveryKeepsTempRecordWhenSettleLookupFails(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces readRecordDir and lstatCanonicalRecord,
	// which other tests read.
	cases := []struct {
		name string
		fail func(temp string)
	}{
		{
			name: "directory listing",
			fail: func(string) {
				readRecordDir = func(dir string) ([]os.DirEntry, error) {
					return nil, &fs.PathError{Op: "readdirent", Path: dir, Err: fs.ErrPermission}
				}
			},
		},
		{
			name: "canonical lookup",
			fail: func(temp string) {
				canonical := strings.TrimSuffix(temp, ".tmp")
				lstatCanonicalRecord = func(path string) (fs.FileInfo, error) {
					if path == canonical {
						return nil, &fs.PathError{Op: "lstat", Path: path, Err: fs.ErrPermission}
					}
					return os.Lstat(path)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { //nolint:paralleltest // Not parallel: see above.
			readDir, lstat := readRecordDir, lstatCanonicalRecord
			t.Cleanup(func() { readRecordDir, lstatCanonicalRecord = readDir, lstat })
			var logs syncBuffer
			h := newHarness(t, nil)
			target, req := startPartialWrite(t, h)
			staging := tempPath(target, req.GetWriteId())
			canonical, temp := demoteRecordToTemp(t, h, req)
			valid, err := os.ReadFile(temp)
			if err != nil {
				t.Fatal(err)
			}
			tc.fail(temp)
			h2 := restart(t, h, func(c *Config) { c.Logger = slog.New(slog.NewJSONHandler(&logs, nil)) })
			readRecordDir, lstatCanonicalRecord = readDir, lstat

			if data, err := os.ReadFile(temp); err != nil || !bytes.Equal(data, valid) || exists(t, canonical) {
				t.Fatalf("temporary record not retained untouched: %v", recordFiles(t, h2))
			}
			if !exists(t, staging) {
				t.Fatal("staging file removed")
			}
			// The retry must not create an entry whose save truncates the intent.
			if _, errd := h2.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE ||
				!strings.Contains(errd.GetMessage(), "write recovery record is unreadable") {
				t.Fatalf("retry while the record status is unresolved: %v", errd)
			}
			if data, err := os.ReadFile(temp); err != nil || !bytes.Equal(data, valid) {
				t.Fatalf("retry changed the temporary record: %v", err)
			}
			if out := logs.String(); strings.Contains(out, filepath.Base(temp)) || !strings.Contains(out, fs.ErrPermission.Error()) {
				t.Fatalf("expected a sanitized cause without the record name: %s", out)
			}
			// Expiry sweeps only records that entries own, so the intent and its
			// reservation stay.
			h2.clock.Advance(16 * time.Minute)
			h2.srv.Sweep()
			if !exists(t, temp) || !exists(t, staging) {
				t.Fatal("sweep removed the retained temporary record or its staging file")
			}

			// Recovery control: after the fault ends, the next startup promotes
			// the intent and expiry cleans up the reservation.
			h3 := restart(t, h2, nil)
			if exists(t, temp) || !exists(t, canonical) {
				t.Fatalf("record not promoted after the fault ended: %v", recordFiles(t, h3))
			}
			if _, errd := h3.write(req); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || !strings.Contains(errd.GetMessage(), "helper restart") {
				t.Fatalf("retry for recovered write: %v", errd)
			}
			h3.clock.Advance(16 * time.Minute)
			h3.srv.Sweep()
			if exists(t, staging) || exists(t, canonical) {
				t.Fatal("staging file or record survived expiry after promotion")
			}
		})
	}
}

func TestWriteRecoveryRemovesReadableInvalidTempRecord(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces readWriteRecordFile, which other tests read.
	h := newHarness(t, nil)
	_, req := startPartialWrite(t, h)
	_, temp := demoteRecordToTemp(t, h, req)
	misnamed := h.srv.writes.recordPath("other") + ".tmp"
	valid, err := os.ReadFile(temp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(misnamed, valid, 0o600); err != nil {
		t.Fatal(err)
	}
	malformed := h.srv.writes.recordPath("malformed") + ".tmp"
	if err := os.WriteFile(malformed, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	read := readWriteRecordFile
	t.Cleanup(func() { readWriteRecordFile = read })
	// Only the valid record fails to read; the others stay readable.
	readWriteRecordFile = func(path string) ([]byte, error) {
		if path == temp {
			return nil, &fs.PathError{Op: "read", Path: path, Err: fs.ErrPermission}
		}
		return read(path)
	}
	restart(t, h, nil)
	readWriteRecordFile = read
	if exists(t, misnamed) || exists(t, malformed) {
		t.Fatal("readable invalid temporary record was not removed")
	}
	if !exists(t, temp) {
		t.Fatal("unreadable temporary record was removed")
	}
}

// saveWriteState publishes a private record through atomicfile and leaves no
// fixed temporary file behind, with and without the durable sync.
func TestSaveWriteStatePublishesPrivateRecord(t *testing.T) {
	t.Parallel()
	for _, durable := range []bool{false, true} {
		dir := t.TempDir()
		path := filepath.Join(dir, writeRecordName("w1"))
		for _, content := range []string{`{"a":1}`, `{"a":2,"longer":true}`} {
			if err := saveWriteState(path, []byte(content), durable); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil || string(got) != content {
				t.Fatalf("durable=%v: record %q, %v; want %q", durable, got, err, content)
			}
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatalf("durable=%v: stat %s: %v", durable, path, err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("durable=%v: record mode %v; want 0600", durable, info.Mode().Perm())
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("durable=%v: directory holds %v, %v; want only the record", durable, entries, err)
		}
	}
}

// The retention deadline is enforced when a call is admitted, not only by the
// periodic sweep: a continuation at or after the deadline returns not_found
// before it writes, publishes or refreshes the expiry, even when no sweep ran.
func TestWriteContinuationAfterDeadlineIsNotFoundWithoutSweep(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	tmp := tempPath(target, req.GetWriteId())
	h.clock.Advance(10 * time.Minute)
	// A rejected chunk does not move the deadline.
	bad := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Data: []byte("PARTIAL")}
	if _, errd := h.write(bad); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION {
		t.Fatalf("overlapping chunk with other content: %v", errd)
	}
	h.clock.Advance(5*time.Minute - time.Nanosecond)
	// Just before the deadline the retry is admitted and refreshes the expiry.
	ok := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Offset: 7, Data: []byte("more")}
	if _, errd := h.write(ok); errd != nil {
		t.Fatalf("retry before the deadline: %v", errd)
	}
	h.clock.Advance(15*time.Minute - time.Nanosecond)
	if _, errd := h.write(ok); errd != nil {
		t.Fatalf("retry before the refreshed deadline: %v", errd)
	}
	h.clock.Advance(15 * time.Minute)
	fin := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Offset: 11, Data: []byte("!"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 12}}
	if _, errd := h.write(fin); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("continuation at the deadline: %v", errd)
	}
	// The expired write published nothing and a later call stays not_found.
	assertTargetContent(t, target, "old")
	if _, errd := h.write(fin); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("second continuation after the deadline: %v", errd)
	}
	// The next sweep still cleans up the staging file.
	h.srv.Sweep()
	if exists(t, tmp) {
		t.Fatal("sweep kept the staging file of an expired write")
	}
	assertTargetContent(t, target, "old")
}

// A finish replay at or after the retention time since the successful finish
// returns not_found and leaves the destination intact. A replay inside the
// window returns the receipt without extending the retention.
func TestWriteFinishReplayAfterDeadlineIsNotFoundWithoutSweep(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	target, req := startPartialWrite(t, h)
	fin := &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: req.GetWriteId(), Offset: 7, Data: []byte("more"), Finish: &ownsandv1.WriteFileFinish{SizeBytes: 11}}
	if _, errd := h.write(fin); errd != nil {
		t.Fatal(errd)
	}
	assertTargetContent(t, target, "partialmore")
	h.clock.Advance(15*time.Minute - time.Nanosecond)
	resp, errd := h.write(fin)
	if errd != nil || !resp.GetFinished() {
		t.Fatalf("replay before the deadline: %v %v", resp, errd)
	}
	// The replay did not extend the retention: one nanosecond later the
	// deadline since the finish is reached.
	h.clock.Advance(time.Nanosecond)
	if _, errd := h.write(fin); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("replay at the deadline: %v", errd)
	}
	assertTargetContent(t, target, "partialmore")
	h.srv.Sweep()
	assertTargetContent(t, target, "partialmore")
	if _, errd := h.write(fin); errd.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("replay after the sweep: %v", errd)
	}
}

func assertTargetContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}
