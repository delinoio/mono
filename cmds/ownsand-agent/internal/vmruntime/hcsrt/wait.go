// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"errors"
	"fmt"
	"time"
)

var errBuildVMStoppedBeforeReady = errors.New("hcsrt: the build VM stopped before its guest helper answered")

func waitGuestResult(ready <-chan error, exited <-chan struct{}) error {
	return waitGuestResultWith(ready, exited, nil)
}

// waitGuestResultWith is waitGuestResult with a test seam. afterReady, when
// non-nil, runs after a successful readiness receive and before the exit
// recheck, so a test can confirm the exit at that exact point. Production
// callers pass nil through waitGuestResult.
func waitGuestResultWith(ready <-chan error, exited <-chan struct{}, afterReady func()) error {
	select {
	case err := <-ready:
		if err != nil {
			return fmt.Errorf("hcsrt: guest helper not ready: %w", err)
		}
		if afterReady != nil {
			afterReady()
		}
		select {
		case <-exited:
			return errors.New("hcsrt: the VM stopped during boot")
		default:
			return nil
		}
	case <-exited:
		return errors.New("hcsrt: the VM stopped during boot")
	}
}

// buildReadyResult turns a finished readiness probe into the result of
// BuildVM.WaitReady. A successful probe is rejected when the VM exit is
// already confirmed, because the helper answer then comes from a VM that is
// gone and provisioning must not start.
func buildReadyResult(version string, err error, exited <-chan struct{}, timeout time.Duration) (string, error) {
	if err != nil {
		return "", fmt.Errorf("hcsrt: the guest helper did not answer within %v: %w", timeout, err)
	}
	select {
	case <-exited:
		return "", errBuildVMStoppedBeforeReady
	default:
		return version, nil
	}
}
