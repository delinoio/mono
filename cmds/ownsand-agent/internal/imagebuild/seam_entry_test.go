// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// seamEntryTimeout bounds how long a cancellation fixture waits for the worker
// to enter a held native call seam.
const seamEntryTimeout = 5 * time.Second

// waitSeamEntered waits until a held native call seam signals started. It
// returns an error, instead of blocking forever, when the worker returns
// before it enters the seam (for example a preflight failure whose result is
// already buffered in errc) or when the seam is not entered within timeout.
// A worker result consumed here is part of the returned error.
func waitSeamEntered(started <-chan struct{}, errc <-chan error, timeout time.Duration) error {
	// Prefer the readiness signal when both channels are ready.
	select {
	case <-started:
		return nil
	default:
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-started:
		return nil
	case err := <-errc:
		return fmt.Errorf("the worker returned before it entered the native seam: %w", errorOrNilResult(err))
	case <-timer.C:
		return fmt.Errorf("the worker did not enter the native seam within %s", timeout)
	}
}

// errorOrNilResult keeps a nil worker result visible in the failure message.
func errorOrNilResult(err error) error {
	if err == nil {
		return errors.New("worker result: <nil>")
	}
	return err
}

func TestWaitSeamEntered(t *testing.T) {
	t.Parallel()
	workerErr := errors.New("preflight failed")

	t.Run("seam entered", func(t *testing.T) {
		t.Parallel()
		started := make(chan struct{}, 1)
		started <- struct{}{}
		if err := waitSeamEntered(started, make(chan error, 1), time.Second); err != nil {
			t.Fatalf("err = %v; want nil", err)
		}
	})

	t.Run("seam entered while the worker result is also ready", func(t *testing.T) {
		t.Parallel()
		started := make(chan struct{}, 1)
		started <- struct{}{}
		errc := make(chan error, 1)
		errc <- workerErr
		if err := waitSeamEntered(started, errc, time.Second); err != nil {
			t.Fatalf("err = %v; want nil", err)
		}
	})

	t.Run("early worker error fails promptly with the worker result", func(t *testing.T) {
		t.Parallel()
		errc := make(chan error, 1)
		errc <- workerErr
		begin := time.Now()
		err := waitSeamEntered(make(chan struct{}, 1), errc, time.Minute)
		if !errors.Is(err, workerErr) {
			t.Fatalf("err = %v; want the worker error", err)
		}
		if elapsed := time.Since(begin); elapsed > 10*time.Second {
			t.Fatalf("the wait took %s; want a prompt failure", elapsed)
		}
	})

	t.Run("early nil worker result fails", func(t *testing.T) {
		t.Parallel()
		errc := make(chan error, 1)
		errc <- nil
		if err := waitSeamEntered(make(chan struct{}, 1), errc, time.Minute); err == nil {
			t.Fatal("err = nil; want a failure for a worker that returned without entering the seam")
		}
	})

	t.Run("seam never entered times out", func(t *testing.T) {
		t.Parallel()
		if err := waitSeamEntered(make(chan struct{}, 1), make(chan error, 1), 20*time.Millisecond); err == nil {
			t.Fatal("err = nil; want a timeout")
		}
	})
}
