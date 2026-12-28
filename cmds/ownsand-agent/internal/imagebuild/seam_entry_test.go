// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"errors"
	"fmt"
	"time"
)

// seamEntryTimeout bounds how long a cancellation fixture waits for the worker
// to enter a held native call seam.
const seamEntryTimeout = 5 * time.Second

// waitSeamEntered waits for and returns the entry signal from a held call seam. It
// returns an error, instead of blocking forever, when the worker returns
// before it enters the seam (for example a preflight failure whose result is
// already buffered in errc) or when the seam is not entered within timeout.
// A worker result consumed here is part of the returned error.
func waitSeamEntered[T any](started <-chan T, errc <-chan error, timeout time.Duration) (T, error) {
	// Prefer the readiness signal when both channels are ready.
	select {
	case entry := <-started:
		return entry, nil
	default:
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var zero T
	select {
	case entry := <-started:
		return entry, nil
	case err := <-errc:
		return zero, fmt.Errorf("the worker returned before it entered the held seam: %w", errorOrNilResult(err))
	case <-timer.C:
		return zero, fmt.Errorf("the worker did not enter the held seam within %s", timeout)
	}
}

// errorOrNilResult keeps a nil worker result visible in the failure message.
func errorOrNilResult(err error) error {
	if err == nil {
		return errors.New("worker result: <nil>")
	}
	return err
}
