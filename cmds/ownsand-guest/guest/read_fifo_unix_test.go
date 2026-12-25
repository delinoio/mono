// SPDX-License-Identifier: FSL-1.1-ALv2

//go:build unix

package guest

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fifoOpenTimeout bounds how long a test waits for a snapshot of a swapped
// source. The base behavior blocks forever in open(2) on a FIFO without a
// writer, so a failure of the fix shows as this timeout and not as a hang of
// the whole test binary.
const fifoOpenTimeout = 5 * time.Second

// errFIFOTimeout reports that the awaited operation did not finish within the
// wait bound and that the fixture itself reported no setup error.
var errFIFOTimeout = errors.New("timed out")

// swapForFIFO returns an openHook that replaces the regular file at path with
// a FIFO once, between the first stat and the open of the source, and the
// channel that receives its setup error.
//
// The hook runs on the goroutine that executes the snapshot or the prepare
// worker, which can outlive the test, so it must never call testing.T: a late
// call panics with "Fail in goroutine after <test> has completed" and a setup
// error would be masked behind the snapshot result. The hook sends at most one
// error to the buffered channel without blocking. The test goroutine reads it
// through awaitFIFO. Create a fresh hook, and so a fresh channel, for each
// snapshot attempt.
func swapForFIFO(path string) (func(), <-chan error) {
	setupErrs := make(chan error, 1)
	swapped := false
	return func() {
		if swapped {
			return
		}
		swapped = true
		report := func(err error) {
			select {
			case setupErrs <- err:
			default:
			}
		}
		if err := os.Remove(path); err != nil {
			report(fmt.Errorf("remove source %q: %w", path, err))
			return
		}
		if err := syscall.Mkfifo(path, 0o644); err != nil {
			report(fmt.Errorf("mkfifo %q: %w", path, err))
		}
	}, setupErrs
}

// pendingFIFOSetupError returns the setup error the fixture reported, or nil,
// without blocking.
func pendingFIFOSetupError(setupErrs <-chan error) error {
	select {
	case err := <-setupErrs:
		return err
	default:
		return nil
	}
}

// awaitFIFO waits up to timeout for result and returns it. A setup error of the
// fixture wins over a result that is ready at the same time, because the
// result of a swap that did not happen proves nothing. The hook runs before
// the operation publishes its result, so a result that is ready has its setup
// error already in the channel. A stalled operation returns errFIFOTimeout.
func awaitFIFO[T any](setupErrs <-chan error, result <-chan T, timeout time.Duration) (T, error) {
	var zero T
	if err := pendingFIFOSetupError(setupErrs); err != nil {
		return zero, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case v := <-result:
		if err := pendingFIFOSetupError(setupErrs); err != nil {
			return zero, err
		}
		return v, nil
	case err := <-setupErrs:
		return zero, err
	case <-timer.C:
		if err := pendingFIFOSetupError(setupErrs); err != nil {
			return zero, err
		}
		return zero, errFIFOTimeout
	}
}

// A regular file that is replaced by a FIFO between the stat and the open must
// not block the open: the snapshot fails with the abort error instead.
func TestMakeSnapshotAbortsWhenPathSwappedForFIFO(t *testing.T) {
	t.Parallel()
	m, err := newReadManager(filepath.Join(t.TempDir(), "reads"), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "f")
	for _, forceCopy := range []bool{true, false} {
		if err := os.WriteFile(path, []byte("aaaa"), 0o644); err != nil {
			t.Fatal(err)
		}
		m.forceCopy = forceCopy
		hook, setupErrs := swapForFIFO(path)
		m.openHook = hook
		done := make(chan error, 1)
		go func() {
			_, _, _, err := m.makeSnapshot(path, filepath.Join(m.dir, "snap"))
			done <- err
		}()
		err, waitErr := awaitFIFO(setupErrs, done, fifoOpenTimeout)
		if errors.Is(waitErr, errFIFOTimeout) {
			t.Fatalf("forceCopy=%v: makeSnapshot blocked on the FIFO", forceCopy)
		}
		if waitErr != nil {
			t.Fatalf("forceCopy=%v: FIFO fixture setup failed: %v", forceCopy, waitErr)
		}
		if err == nil || !strings.Contains(err.Error(), "file changed during the snapshot copy") {
			t.Fatalf("forceCopy=%v: expected abort, got %v", forceCopy, err)
		}
		if _, err := os.Lstat(filepath.Join(m.dir, "snap")); err == nil {
			t.Fatalf("forceCopy=%v: a snapshot file was created for the FIFO", forceCopy)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// The prepare worker must publish the failure, so that ready is closed and a
// retry of the read_id snapshots again, when the source became a FIFO.
func TestReadPrepareClosesReadyWhenPathSwappedForFIFO(t *testing.T) {
	t.Parallel()
	m, err := newReadManager(filepath.Join(t.TempDir(), "reads"), time.Now, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.close(time.Second) })
	m.forceCopy = true
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("aaaa"), 0o644); err != nil {
		t.Fatal(err)
	}
	hook, setupErrs := swapForFIFO(path)
	m.openHook = hook
	e, err := m.begin("r1", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, waitErr := awaitFIFO(setupErrs, e.ready, fifoOpenTimeout); errors.Is(waitErr, errFIFOTimeout) {
		t.Fatal("prepare did not close ready for a source swapped for a FIFO")
	} else if waitErr != nil {
		t.Fatalf("FIFO fixture setup failed: %v", waitErr)
	}
	if e.err == nil || !strings.Contains(e.err.Error(), "file changed during the snapshot copy") {
		t.Fatalf("expected abort, got %v", e.err)
	}
	m.end("r1", e)
	m.mu.Lock()
	_, kept := m.entries["r1"]
	m.mu.Unlock()
	if kept {
		t.Fatal("the failed entry was not dropped")
	}
}
