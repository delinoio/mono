// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
	"github.com/delinoio/mono/protos/delino/ownsand/v1/ownsandv1connect"
)

func pauseWriteOperation(t *testing.T) (entered <-chan struct{}, wait func(), release func()) {
	t.Helper()
	started, proceed := make(chan struct{}), make(chan struct{})
	release = sync.OnceFunc(func() { close(proceed) })
	t.Cleanup(release)
	return started, func() {
		close(started)
		<-proceed
	}, release
}

// asyncWriteTimeout bounds how long a test waits for an asynchronous write.
// It is a fixture backstop, not a product timeout: a healthy write finishes in
// milliseconds, and a transport error arrives through the result at once.
const asyncWriteTimeout = 10 * time.Second

// writeResult is the outcome of one asynchronous write.
type writeResult struct {
	resp   *ownsandv1.WriteFileResponse
	detail *ownsandv1.ErrorDetail
	err    error // Transport error; the write produced no response.
}

// sendWriteAsync sends req on a new stream from a goroutine. The goroutine
// reports a transport error through the result and never calls t.Fatal, which
// would end it before it sends the result.
func sendWriteAsync(h *harness, req *ownsandv1.WriteFileRequest) <-chan writeResult {
	result := make(chan writeResult, 1)
	go func() {
		resp, detail, err := h.tryWrite(req)
		result <- writeResult{resp: resp, detail: detail, err: err}
	}()
	return result
}

// waitWrite waits for an asynchronous write within asyncWriteTimeout. It fails
// the test on a transport error or a timeout and returns the application error.
func waitWrite(t *testing.T, result <-chan writeResult) *ownsandv1.ErrorDetail {
	t.Helper()
	select {
	case r := <-result:
		if r.err != nil {
			t.Fatalf("asynchronous write: %v", r.err)
		}
		return r.detail
	case <-time.After(asyncWriteTimeout):
		t.Fatal("timed out waiting for the asynchronous write")
		return nil
	}
}

func TestSendWriteAsyncReportsStreamError(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	// An unreachable server makes the send or receive fail at the transport.
	h.client = ownsandv1connect.NewGuestServiceClient(&http.Client{Transport: failingTransport{}}, "http://guest")
	start := time.Now()
	select {
	case r := <-sendWriteAsync(h, &ownsandv1.WriteFileRequest{SandboxId: testSandbox, WriteId: newID(t)}):
		if r.err == nil || r.resp != nil || r.detail != nil {
			t.Fatalf("result = %+v, want a transport error only", r)
		}
	case <-time.After(asyncWriteTimeout):
		t.Fatal("a stream error did not end the wait")
	}
	if elapsed := time.Since(start); elapsed > asyncWriteTimeout/2 {
		t.Fatalf("stream error took %v to surface", elapsed)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("injected transport failure")
}

func TestWriteAdmissionDuringStagingSetup(t *testing.T) { //nolint:paralleltest // Replaces stageLink during a Connect request.
	for _, fail := range []bool{false, true} {
		name := "success"
		if fail {
			name = "failure"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			dir := t.TempDir()
			releaseOnCleanup(t, h)
			existing := writePartialTo(t, h, filepath.Join(dir, "existing"))
			blocked := newInterruptedWrite(t, h)
			fresh := newInterruptedWrite(t, h)
			stage := tempPath(blocked.GetPath(), blocked.GetWriteId())
			started, pause, release := pauseWriteOperation(t)
			var setups atomic.Int32
			original := stageLink
			stageLink = func(seed, staging string) error {
				if stage == staging && setups.Add(1) == 1 {
					pause()
					if fail {
						return errors.New("injected stage failure")
					}
				}
				return original(seed, staging)
			}
			// Register the teardown after every helper above: cleanups run
			// last-in first-out, so it runs before their handle release and
			// the removal of the target directories.
			t.Cleanup(func() {
				if !finishWrites(h, release, asyncWriteTimeout) {
					t.Error("an admitted write did not finish; its staging handles stay open")
					return
				}
				// Keep the hook installed until the admitted work ends: the
				// worker reads stageLink. After a timeout the worker may still
				// run, so the hook stays.
				stageLink = original
			})
			contended := make(chan struct{})
			var contendedOnce sync.Once
			h.srv.writes.entryContended = func(writeID string) {
				if writeID == blocked.GetWriteId() {
					contendedOnce.Do(func() { close(contended) })
				}
			}
			first := sendWriteAsync(h, blocked)
			waitStartedAs(t, started, stageLinkEntry)
			for _, req := range []*ownsandv1.WriteFileRequest{existing, fresh} {
				if _, err := h.write(req); err != nil {
					t.Fatal(err)
				}
			}
			if !fail {
				replay := sendWriteAsync(h, blocked)
				// The replay must wait on the entry lock while the first
				// request still sets up staging; releasing earlier would let the
				// first request finish before the replay reaches the entry.
				if !waitContended(contended, asyncWriteTimeout) {
					t.Fatal("the same-ID replay did not contend on the entry lock")
				}
				release()
				if err := waitWrite(t, replay); err != nil {
					t.Fatal(err)
				}
			}
			release()
			if err := waitWrite(t, first); (err != nil) != fail {
				t.Fatalf("first upload result = %v, expected failure = %v", err, fail)
			}
			if got := setups.Load(); got != 1 {
				t.Fatalf("first staging setups = %d, want 1", got)
			}
			if fail {
				if _, err := h.write(blocked); err != nil {
					t.Fatal(err)
				}
				if got := setups.Load(); got != 2 {
					t.Fatalf("staging setups after retry = %d, want 2", got)
				}
			}
		})
	}
}

// waitWritesDrained reports whether every admitted write, including a write
// whose handler already returned, has ended within timeout.
func waitWritesDrained(h *harness, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		h.srv.writeMu.Lock()
		active := h.srv.activeWrites
		h.srv.writeMu.Unlock()
		if active == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}

// finishWrites is the teardown of a test that holds a write worker at a gate.
// It opens the gate, waits for the admitted writes to end and only then closes
// the staging handles, so the release cannot miss or close a handle that a
// worker still opens. It returns false without touching any handle when a write
// is still admitted after timeout.
func finishWrites(h *harness, gate func(), timeout time.Duration) bool {
	gate()
	if !waitWritesDrained(h, timeout) {
		return false
	}
	releaseWriteFiles(h)
	return true
}

// openWriteFiles counts the staging handles that the server holds open.
func openWriteFiles(h *harness) int {
	h.srv.writes.mu.Lock()
	defer h.srv.writes.mu.Unlock()
	open := 0
	for _, e := range h.srv.writes.entries {
		if e.file != nil {
			open++
		}
	}
	return open
}

// TestWriteTeardownWaitsForStagedWrite covers the teardown of
// TestWriteAdmissionDuringStagingSetup when the test ends early: an unrelated
// write fails while the first write is held in staging setup.
func TestWriteTeardownWaitsForStagedWrite(t *testing.T) { //nolint:paralleltest // Replaces stageLink during a Connect request.
	h := newHarness(t, nil)
	dir := t.TempDir()
	releaseOnCleanup(t, h)
	writePartialTo(t, h, filepath.Join(dir, "existing"))
	blocked := newInterruptedWrite(t, h)
	stage := tempPath(blocked.GetPath(), blocked.GetWriteId())
	started, pause, release := pauseWriteOperation(t)
	var setups atomic.Int32
	original := stageLink
	stageLink = func(seed, staging string) error {
		if stage == staging && setups.Add(1) == 1 {
			pause()
		}
		return original(seed, staging)
	}
	defer func() { stageLink = original }()
	if got := openWriteFiles(h); got != 1 {
		t.Fatalf("open staging handles before the hold = %d, want 1", got)
	}
	first := sendWriteAsync(h, blocked)
	waitStarted(t, started)
	// An unrelated write that fails is the early exit of the staging test.
	_, detail := h.write(&ownsandv1.WriteFileRequest{
		SandboxId: testSandbox, WriteId: newID(t), Path: filepath.Join(dir, "negative"), BindingSalt: make([]byte, 32), Offset: -1,
	})
	if detail.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_INVALID_ARGUMENT {
		t.Fatalf("negative offset = %v, want an operation error", detail)
	}
	// The held worker keeps the teardown from closing handles: the wait times
	// out and the open handle of the earlier write stays open.
	if finishWrites(h, func() {}, 50*time.Millisecond) {
		t.Fatal("the teardown finished while a write was held in staging setup")
	}
	if got := openWriteFiles(h); got != 1 {
		t.Fatalf("open staging handles after the timed-out teardown = %d, want 1", got)
	}
	if !finishWrites(h, release, asyncWriteTimeout) {
		t.Fatal("the teardown did not finish after the gate opened")
	}
	if got := openWriteFiles(h); got != 0 {
		t.Fatalf("open staging handles after the teardown = %d, want 0", got)
	}
	if err := waitWrite(t, first); err != nil {
		t.Fatal(err)
	}
}

// waitContended reports whether the entry-lock probe fired within timeout.
func waitContended(contended <-chan struct{}, timeout time.Duration) bool {
	select {
	case <-contended:
		return true
	case <-time.After(timeout):
		return false
	}
}

// TestWriteContentionProbe is the negative control for the readiness wait in
// TestWriteAdmissionDuringStagingSetup: a replay that finds the entry free does
// not fire the probe, so the wait times out instead of passing.
func TestWriteContentionProbe(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	releaseOnCleanup(t, h)
	req := newInterruptedWrite(t, h)
	contended := make(chan struct{})
	var contendedOnce sync.Once
	h.srv.writes.entryContended = func(string) { contendedOnce.Do(func() { close(contended) }) }
	if _, err := h.write(req); err != nil {
		t.Fatal(err)
	}
	if _, err := h.write(req); err != nil {
		t.Fatal(err)
	}
	if waitContended(contended, 50*time.Millisecond) {
		t.Fatal("sequential writes reported contention on the entry lock")
	}
}

// Stage names that the write admission tests pass to waitStartedAs and
// waitClosedAs, so that a missing signal names the stage that did not happen.
const (
	stageLinkEntry       = "staging link entry"
	expiryRemovalEntry   = "expiry removal entry"
	firstSweepCompletion = "first sweep completion"
)

func TestWriteAdmissionDuringExpiryCleanup(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	dir := t.TempDir()
	releaseOnCleanup(t, h)
	expiring := writePartialTo(t, h, filepath.Join(dir, "expiring"))
	h.clock.Advance(OperationRetention)
	existing := writePartialTo(t, h, filepath.Join(dir, "existing"))
	fresh := newInterruptedWrite(t, h)
	stage := tempPath(expiring.GetPath(), expiring.GetWriteId())
	started, pause, release := pauseWriteOperation(t)
	defer release()
	var tries atomic.Int32
	h.srv.writes.removeFile = func(path string) error {
		if path == stage && tries.Add(1) == 1 {
			pause()
			return errors.New("injected cleanup failure")
		}
		return os.Remove(path)
	}
	contended := make(chan struct{})
	var contendedOnce sync.Once
	h.srv.writes.entryContended = func(writeID string) {
		if writeID == expiring.GetWriteId() {
			contendedOnce.Do(func() { close(contended) })
		}
	}
	swept := make(chan struct{})
	go func() {
		h.srv.Sweep()
		close(swept)
	}()
	waitStartedAs(t, started, expiryRemovalEntry)
	retry := sendWriteAsync(h, expiring)
	// The retry must wait on the entry lock while the sweep holds it for the
	// paused cleanup; a retry that reaches the entry after the sweep would pass
	// without covering the contention.
	if !waitContended(contended, asyncWriteTimeout) {
		t.Fatal("the same-ID retry did not contend on the entry lock during expiry cleanup")
	}
	for _, req := range []*ownsandv1.WriteFileRequest{existing, fresh} {
		if _, err := h.write(req); err != nil {
			t.Fatal(err)
		}
	}
	release()
	waitClosedAs(t, swept, firstSweepCompletion)
	if err := waitWrite(t, retry); err.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("retry during expiry = %v", err)
	}
	if !exists(t, stage) {
		t.Fatal("failed cleanup removed staging")
	}
	h.srv.Sweep()
	if exists(t, stage) || tries.Load() != 2 {
		t.Fatal("sweep did not retry cleanup")
	}
	assertWriteNotFound(t, h, expiring, "write expired")
}

// TestWriteExpiryRetryContentionProbe is the negative control for the
// contention wait in TestWriteAdmissionDuringExpiryCleanup: a retry that
// reaches the entry after the sweep does not fire the probe for the expiring
// write, so the wait times out instead of passing.
func TestWriteExpiryRetryContentionProbe(t *testing.T) {
	t.Parallel()
	h := newHarness(t, nil)
	dir := t.TempDir()
	releaseOnCleanup(t, h)
	expiring := writePartialTo(t, h, filepath.Join(dir, "expiring"))
	h.clock.Advance(OperationRetention)
	contended := make(chan struct{})
	var contendedOnce sync.Once
	h.srv.writes.entryContended = func(writeID string) {
		if writeID == expiring.GetWriteId() {
			contendedOnce.Do(func() { close(contended) })
		}
	}
	h.srv.Sweep()
	if detail := waitWrite(t, sendWriteAsync(h, expiring)); detail.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
		t.Fatalf("retry after expiry = %v", detail)
	}
	if waitContended(contended, 50*time.Millisecond) {
		t.Fatal("a retry after the sweep reported contention on the entry lock")
	}
}

// recordingReporter records the message of the first Fatal call and stops the
// caller like testing.T.Fatal does.
type recordingReporter struct {
	message string
	failed  bool
}

type recordedFatal struct{}

func (r *recordingReporter) Helper() {}

func (r *recordingReporter) Fatal(args ...any) {
	r.failed = true
	r.message = fmt.Sprint(args...)
	panic(recordedFatal{})
}

// waitSignalOutcome runs waitSignal against a fake reporter and returns what
// the reporter recorded.
func waitSignalOutcome(ch <-chan struct{}, limit time.Duration, what string) (r recordingReporter) {
	defer func() {
		if p := recover(); p != nil {
			if _, ok := p.(recordedFatal); !ok {
				panic(p)
			}
		}
	}()
	waitSignal(&r, ch, limit, what)
	return r
}

// TestWriteStageWaitNamesTheMissingSignal withholds each stage signal of the
// write admission tests and checks that the fatal message names the stage,
// while the shared helpers keep the snapshot message.
func TestWriteStageWaitNamesTheMissingSignal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ stage, want string }{
		{stageLinkEntry, "timed out waiting for staging link entry"},
		{expiryRemovalEntry, "timed out waiting for expiry removal entry"},
		{firstSweepCompletion, "timed out waiting for first sweep completion"},
		{"the snapshot", "timed out waiting for the snapshot"},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			t.Parallel()
			got := waitSignalOutcome(make(chan struct{}), time.Millisecond, tc.stage)
			if !got.failed || got.message != tc.want {
				t.Fatalf("withheld signal reported failed=%v message=%q, want %q", got.failed, got.message, tc.want)
			}
		})
	}
	closed := make(chan struct{})
	close(closed)
	if got := waitSignalOutcome(closed, time.Millisecond, stageLinkEntry); got.failed {
		t.Fatalf("closed channel reported %q", got.message)
	}
}
