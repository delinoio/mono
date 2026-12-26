// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/delinoio/mono/internal/atomicfile"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

func setReadCloseGrace(t *testing.T, d time.Duration) {
	t.Helper()
	orig := readCloseGrace
	readCloseGrace = d
	t.Cleanup(func() { readCloseGrace = orig })
}

// filesUnder lists every regular file below root.
func filesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func newCloseTestServer(t *testing.T, dir string) *Server {
	t.Helper()
	srv, err := New(Config{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	srv.reads.forceCopy = true
	t.Cleanup(func() { srv.Close() })
	return srv
}

// A worker that is paused before it creates its snapshot file must not create
// one in the state directory of a replacement helper, after the first server
// was closed and its lock released.
func TestReadWorkerCannotCreateAfterClose(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (readCloseGrace)
	// that other tests read.
	setReadCloseGrace(t, 50*time.Millisecond)
	dir := t.TempDir()
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := newCloseTestServer(t, dir)
	hook, started, release := newReadPreparationGate(t)
	first.reads.openHook = hook
	// Count every snapshot create attempt without creating a file, so the
	// test fails when the closed guard is skipped even if the create would
	// have failed in the removed state directory.
	var createAttempts atomic.Int32
	first.reads.createFile = func(string, int, os.FileMode) (*os.File, error) {
		createAttempts.Add(1)
		return nil, errors.New("snapshot create attempted after close")
	}
	const readID = "read-close-create"
	e, err := first.reads.begin(readID, src)
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, started)
	// The handler is cancelled while preparation is pending.
	first.reads.end(readID, e)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := first.reads.begin("late", src); err == nil {
		t.Fatal("a closed read manager accepted a new read")
	}

	second := newCloseTestServer(t, dir)
	release()
	waitClosed(t, e.ready)
	first.reads.wg.Wait()
	if n := createAttempts.Load(); n != 0 {
		t.Fatalf("old worker attempted %d snapshot creates after close, want 0", n)
	}
	var op *opError
	if !errors.As(e.err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("snapshot error after close: %v, want unavailable", e.err)
	}
	if files := filesUnder(t, filepath.Join(dir, "reads")); len(files) != 0 {
		t.Fatalf("old worker wrote into the replacement state directory: %v", files)
	}
	// The replacement works.
	if _, err := second.reads.begin("fresh", src); err != nil {
		t.Fatalf("replacement read: %v", err)
	}
}

// Close waits for a worker that ends within the grace, and a handler that
// waits for the snapshot is released by the snapshot result.
func TestReadCloseWaitsForWorkerWithinGrace(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const grace = 10 * time.Second
		dir := t.TempDir()
		src := filepath.Join(t.TempDir(), "src")
		if err := os.WriteFile(src, []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}
		srv := newCloseTestServer(t, dir)
		hook, started, release := newReadPreparationGate(t)
		srv.reads.openHook = hook
		e, err := srv.reads.begin("read-close-wait", src)
		if err != nil {
			t.Fatal(err)
		}
		waitStarted(t, started)

		type closeResult struct {
			finished bool
			ready    bool
		}
		result := make(chan closeResult, 1)
		go func() {
			got := closeResult{finished: srv.reads.close(grace)}
			select {
			case <-e.ready:
				got.ready = true
			default:
			}
			result <- got
		}()
		select {
		case <-srv.reads.stop:
		case <-time.After(grace):
			t.Fatal("timed out waiting for close to signal shutdown")
		}

		// Let close reach its wait while the worker is still gated.
		synctest.Wait()
		select {
		case got := <-result:
			t.Fatalf("close returned %t while the snapshot worker was still gated", got.finished)
		default:
		}
		release()

		select {
		case got := <-result:
			if !got.finished {
				t.Fatal("close gave up although the worker ended within the grace")
			}
			if !got.ready {
				t.Fatal("close reported success before the snapshot result was ready")
			}
		case <-time.After(2 * grace):
			t.Fatal("timed out waiting for close to return after releasing the worker")
		}
		var op *opError
		if !errors.As(e.err, &op) || op.code != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
			t.Fatalf("snapshot error after close: %v, want unavailable", e.err)
		}
		if files := filesUnder(t, filepath.Join(dir, "reads")); len(files) != 0 {
			t.Fatalf("files left after close: %v", files)
		}
	})
}

// A late cleanup of an old worker must keep the snapshot of the same read_id
// in the replacement helper.
func TestReadLateCleanupKeepsReplacementSnapshot(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (readCloseGrace)
	// that other tests read.
	setReadCloseGrace(t, 50*time.Millisecond)
	dir := t.TempDir()
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	first := newCloseTestServer(t, dir)
	hook, started, release := newReadPreparationGate(t)
	// The worker pauses after its copy, so it already created its file.
	first.reads.copyHook = hook
	const readID = "read-retry"
	e1, err := first.reads.begin(readID, src)
	if err != nil {
		t.Fatal(err)
	}
	waitStarted(t, started)
	first.reads.end(readID, e1)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second := newCloseTestServer(t, dir)
	e2, err := second.reads.begin(readID, src)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, e2.ready)
	if e2.err != nil {
		t.Fatalf("replacement snapshot: %v", e2.err)
	}
	// The source changes, so the old worker fails its check and removes its
	// own snapshot path.
	if err := os.WriteFile(src, []byte("changed after the copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	release()
	waitClosed(t, e1.ready)
	first.reads.wg.Wait()
	if e1.err == nil {
		t.Fatal("old worker published a snapshot after the source changed")
	}
	got, err := os.ReadFile(e2.snapshot)
	if err != nil || string(got) != "0123456789" {
		t.Fatalf("replacement snapshot after the late cleanup: %q, %v", got, err)
	}
	if files := filesUnder(t, filepath.Join(dir, "reads")); len(files) != 1 {
		t.Fatalf("files after the late cleanup: %v, want only the replacement snapshot", files)
	}
}

func TestReadShutdownHandsOffWhileSnapshotIOBlocked(t *testing.T) { //nolint:paralleltest // See the "Not parallel" comment below.
	// Not parallel: the test replaces package-level variables (readCloseGrace)
	// that other tests read.
	for _, phase := range []string{"create", "created", "failed preparation", "expiry", "admission retry"} {
		t.Run(phase, func(t *testing.T) {
			const grace = 40 * time.Millisecond
			setReadCloseGrace(t, grace)
			dir := t.TempDir()
			first := newHarness(t, func(cfg *Config) { cfg.StateDir = dir })
			m := first.srv.reads
			m.forceCopy = true
			src := filepath.Join(t.TempDir(), "src")
			payload := "original"
			if err := os.WriteFile(src, []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}
			req := readReq(t, src)
			oldSnapshot := filepath.Join(m.dir, req.GetReadId())

			gate, entered, release := newReadPreparationGate(t)
			defer release()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var call *stream
			var swept chan struct{}
			remove := func(path string) error {
				if path != oldSnapshot {
					t.Errorf("old helper removed %q, want %q", path, oldSnapshot)
				}
				gate()
				return os.Remove(path)
			}

			switch phase {
			case "create", "created":
				m.createFile = func(path string, flag int, perm os.FileMode) (*os.File, error) {
					if phase == "create" {
						gate()
						return os.OpenFile(path, flag, perm)
					}
					f, err := os.OpenFile(path, flag, perm)
					if err != nil {
						t.Errorf("snapshot create: %v", err)
					}
					gate()
					return f, err
				}
			case "failed preparation":
				payload = "changed to invalidate the first copy"
				m.copyHook = func() {
					if err := os.WriteFile(src, []byte(payload), 0o600); err != nil {
						t.Error(err)
					}
				}
				m.removeFile = remove
			case "expiry", "admission retry":
				requireReadPayload(t, first, req, payload)
				first.waitReadCallsEnded(req.GetReadId())
				first.clock.Advance(OperationRetention)
				if phase == "expiry" {
					m.removeFile = remove
					swept = make(chan struct{})
					t.Cleanup(func() { waitReadShutdownStep(t, swept, "old sweep cleanup") })
					go func() {
						defer close(swept)
						first.srv.Sweep()
					}()
				} else {
					m.removeFile = func(string) error { return fs.ErrPermission }
					first.srv.Sweep()
					first.clock.Advance(ExpiredMemory)
					first.srv.Sweep()
					m.removeFile = remove
				}
			}
			if swept == nil {
				call = first.open(ctx)
				defer call.s.CloseRequest()
				call.send(1, req)
			}
			waitReadShutdownStep(t, entered, "filesystem call entry")

			closed := make(chan struct{})
			start := time.Now()
			var elapsed time.Duration
			go func() {
				first.srv.Close()
				elapsed = time.Since(start)
				close(closed)
			}()
			waitReadShutdownStep(t, m.stop, "read admission fence")
			if _, _, got := first.readAll(readReq(t, src)); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
				t.Fatalf("new read after close began: %v, want unavailable", got)
			}
			waitReadShutdownStep(t, closed, "close with snapshot I/O still blocked")
			if elapsed < grace {
				t.Fatalf("close returned in %v with unfinished work, want at least %v", elapsed, grace)
			}

			replacement := newHarness(t, func(cfg *Config) { cfg.StateDir = dir })
			requireReadPayload(t, replacement, req, payload)
			release()
			if swept != nil {
				waitReadShutdownStep(t, swept, "old sweep completion")
			} else {
				if got := call.recv().GetError(); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
					t.Fatalf("old read after I/O returned: %v, want unavailable", got)
				}
			}
			requireReadPayload(t, replacement, req, payload)
			if files := filesUnder(t, filepath.Join(dir, "reads")); len(files) != 1 {
				t.Fatalf("snapshot files after old I/O completed: %v, want only the replacement snapshot", files)
			}
			t.Logf("close returned after %v with snapshot I/O blocked; replacement read the same ID before and after release", elapsed)
		})
	}
}

func TestReadPendingRemovalReservesIDAfterExpiry(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	src := filepath.Join(t.TempDir(), "src")
	const original, updated = "original", "updated after expiry"
	if err := os.WriteFile(src, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	req := readReq(t, src)
	requireReadPayload(t, h, req, original)
	h.waitReadCallsEnded(req.GetReadId())

	gate, entered, release := newReadPreparationGate(t)
	defer release()
	h.srv.reads.removeFile = func(path string) error {
		gate()
		return os.Remove(path)
	}
	h.clock.Advance(OperationRetention)
	swept := make(chan struct{})
	t.Cleanup(func() { waitReadShutdownStep(t, swept, "expiry removal cleanup") })
	go func() {
		defer close(swept)
		h.srv.Sweep()
	}()
	waitReadShutdownStep(t, entered, "expiry removal entry")
	if _, _, got := h.readAll(req); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("read during expiry memory: %v, want not_found", got)
	}

	h.clock.Advance(ExpiredMemory)
	memorySwept := make(chan struct{})
	t.Cleanup(func() { waitReadShutdownStep(t, memorySwept, "expiry memory sweep cleanup") })
	go func() {
		defer close(memorySwept)
		h.srv.Sweep()
	}()
	waitReadShutdownStep(t, memorySwept, "expiry memory sweep with removal still active")
	if _, _, got := h.readAll(req); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_UNAVAILABLE {
		t.Fatalf("read after expiry memory with removal still active: %v, want unavailable", got)
	}
	if err := os.WriteFile(src, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	requireReadPayload(t, h, readReq(t, src), updated)

	release()
	waitReadShutdownStep(t, swept, "expiry removal completion")
	requireReadPayload(t, h, req, updated)
	h.waitReadCallsEnded(req.GetReadId())
	h.srv.Sweep()
	requireReadPayload(t, h, req, updated)
}

func TestPeriodicWriteSweepRunsWhileReadRemovalIsBlocked(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := newHarness(t, func(cfg *Config) { cfg.SweepInterval = 10 * time.Millisecond })
	src := filepath.Join(dir, "src")
	const payload = "read snapshot"
	if err := os.WriteFile(src, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	read := readReq(t, src)
	requireReadPayload(t, h, read, payload)
	h.waitReadCallsEnded(read.GetReadId())
	readDir := filepath.Join(h.srv.cfg.StateDir, "reads")
	files := filesUnder(t, readDir)
	if len(files) != 1 {
		t.Fatalf("found %d snapshots, want 1", len(files))
	}
	blockedSnapshot := files[0]
	gate, entered, release := newReadPreparationGate(t)
	defer release()
	h.srv.reads.removeFile = func(path string) error {
		if path == blockedSnapshot {
			gate()
		}
		return os.Remove(path)
	}
	h.clock.Advance(OperationRetention)
	waitReadShutdownStep(t, entered, "periodic read removal")

	// Start a new read and write after the first removal has stalled.
	nextRead := readReq(t, src)
	requireReadPayload(t, h, nextRead, payload)
	h.waitReadCallsEnded(nextRead.GetReadId())
	write := writePartialTo(t, h, filepath.Join(dir, "target"))
	requireWriteArtifacts(t, h.srv, write, true)
	h.clock.Advance(OperationRetention)

	waitForRemoval := func(path, what string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			_, err := os.Stat(path)
			if errors.Is(err, os.ErrNotExist) {
				return
			}
			// Windows answers "access denied" for a file that was removed
			// while another handle is still open. Wait until it is gone.
			if (err != nil && !atomicfile.IsTransientReplaceError(err)) || time.Now().After(deadline) {
				t.Fatalf("%s was not removed by the periodic sweep: %v", what, err)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitForRemoval(h.srv.writes.recordPath(write.GetWriteId()), "write recovery record")
	requireWriteArtifacts(t, h.srv, write, false)
	if _, got := h.write(write); got.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND || got.GetMessage() != "write expired" {
		t.Fatalf("write after expiry: %v, want not_found (write expired)", got)
	}
	files = filesUnder(t, readDir)
	if len(files) != 2 {
		t.Fatalf("found %d snapshots during blocked removal, want 2", len(files))
	}
	t.Log("periodic sweep removed the write artifacts and expired the write ID while both snapshots remained")

	release()
	for _, path := range files {
		waitForRemoval(path, "read snapshot")
	}
	t.Log("read cleanup resumed and a later sweep removed the second snapshot")
}

func waitReadShutdownStep(t *testing.T, done <-chan struct{}, step string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s", step)
	}
}

func requireReadPayload(t *testing.T, h *harness, req *ownsandv1.ReadFileRequest, want string) {
	t.Helper()
	data, size, got := h.readAll(req)
	if got != nil || string(data) != want || size != int64(len(want)) {
		t.Fatalf("read returned %q, size %d, error %v, want %q", data, size, got, want)
	}
}
