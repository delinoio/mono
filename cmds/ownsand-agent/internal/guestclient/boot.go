// SPDX-License-Identifier: FSL-1.1-ALv2

package guestclient

import (
	"context"
	"fmt"
	"time"
)

// bootPollInterval is the pause between the readiness probes of WaitBoot.
const bootPollInterval = 100 * time.Millisecond

// BootErrors holds the errors of a boot wait in the words of the runtime that
// waits.
type BootErrors struct {
	// NotReady is the message in front of the error of a failed probe.
	NotReady string
	// Exited reports that the VM or the helper process ended during the boot.
	Exited error
}

// WaitBoot waits until the guest helper that dial reaches answers CheckReady,
// at most timeout, and fails when exited closes before readiness is accepted.
func WaitBoot(ctx context.Context, dial Dialer, exited <-chan struct{}, timeout time.Duration, errs BootErrors) error {
	rctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := New(dial)
	defer client.Close()
	done := make(chan error, 1)
	go func() {
		_, err := client.WaitReady(rctx, bootPollInterval)
		done <- err
	}()
	return BootResult(done, exited, errs)
}

// BootResult returns when the readiness probe sends its result on ready or
// when exited closes. Both can be pending, and select picks one of the ready
// cases at random, so a successful readiness is checked against exited once
// more before it is reported.
func BootResult(ready <-chan error, exited <-chan struct{}, errs BootErrors) error {
	return bootResult(ready, exited, errs, nil)
}

// bootResult is BootResult with a test seam. afterReady, when not nil, runs
// after a successful readiness result and before the exit recheck, so a test
// can close exited at exactly that point and make the recheck the only way to
// observe the exit. BootResult passes nil.
func bootResult(ready <-chan error, exited <-chan struct{}, errs BootErrors, afterReady func()) error {
	select {
	case err := <-ready:
		if err != nil {
			return fmt.Errorf("%s: %w", errs.NotReady, err)
		}
		if afterReady != nil {
			afterReady()
		}
		return CheckExit(exited, errs.Exited)
	case <-exited:
		return errs.Exited
	}
}

// CheckExit returns errExited when exited is closed, and nil otherwise.
func CheckExit(exited <-chan struct{}, errExited error) error {
	select {
	case <-exited:
		return errExited
	default:
		return nil
	}
}
