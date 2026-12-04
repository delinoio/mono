// SPDX-License-Identifier: FSL-1.1-ALv2

package guest

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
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

func sendWriteAsync(h *harness, req *ownsandv1.WriteFileRequest) <-chan *ownsandv1.ErrorDetail {
	result := make(chan *ownsandv1.ErrorDetail, 1)
	go func() {
		_, err := h.write(req)
		result <- err
	}()
	return result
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
			first := sendWriteAsync(h, blocked)
			waitStarted(t, started)
			for _, req := range []*ownsandv1.WriteFileRequest{existing, fresh} {
				if _, err := h.write(req); err != nil {
					t.Fatal(err)
				}
			}
			if !fail {
				replay := sendWriteAsync(h, blocked)
				release()
				if err := <-replay; err != nil {
					t.Fatal(err)
				}
			}
			release()
			if err := <-first; (err != nil) != fail {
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
	swept := make(chan struct{})
	go func() {
		h.srv.Sweep()
		close(swept)
	}()
	waitStarted(t, started)
	retry := sendWriteAsync(h, expiring)
	for _, req := range []*ownsandv1.WriteFileRequest{existing, fresh} {
		if _, err := h.write(req); err != nil {
			t.Fatal(err)
		}
	}
	release()
	waitClosed(t, swept)
	if err := <-retry; err.GetCode() != ownsandv1.ErrorCode_ERROR_CODE_NOT_FOUND {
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
