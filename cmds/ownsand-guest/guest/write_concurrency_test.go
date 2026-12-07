// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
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
			defer release()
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
			defer func() { stageLink = original }()
			contended := make(chan struct{})
			var contendedOnce sync.Once
			h.srv.writes.entryContended = func(writeID string) {
				if writeID == blocked.GetWriteId() {
					contendedOnce.Do(func() { close(contended) })
				}
			}
			first := sendWriteAsync(h, blocked)
			waitStarted(t, started)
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
	waitStarted(t, started)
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
	waitClosed(t, swept)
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
