// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// waitGuestResult returns when the guest helper reports readiness or the VM
// exits. Readiness and exit can both be pending, and select picks one of the
// ready cases at random, so a successful readiness is checked against the
// exit channel once more before it is reported.
func waitGuestResult(ready <-chan error, exited <-chan struct{}) error {
	return waitGuestResultWith(ready, exited, nil)
}

// waitGuestResultWith is waitGuestResult with a test seam. afterReady, when
// not nil, runs after the readiness result is received and before the exit
// recheck, so a test can make the VM exit in that window deterministically.
// Production code passes nil.
func waitGuestResultWith(ready <-chan error, exited <-chan struct{}, afterReady func()) error {
	select {
	case err := <-ready:
		if err != nil {
			return fmt.Errorf("vzrt: guest helper not ready: %w", err)
		}
		if afterReady != nil {
			afterReady()
		}
		select {
		case <-exited:
			return errors.New("vzrt: the VM stopped during boot")
		default:
		}
		return nil
	case <-exited:
		return errors.New("vzrt: the VM stopped during boot")
	}
}

// syncRestoreClock returns the create context error when it ends during the
// clock RPC. A clock failure alone does not invalidate a memory restore.
func syncRestoreClock(ctx context.Context, logger *slog.Logger, sandboxID string, setClock func(context.Context, time.Time) error) error {
	clockCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	clockErr := setClock(clockCtx, time.Now())
	cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if clockErr != nil {
		logger.Warn("set guest clock after memory restore failed", "sandbox_id", sandboxID, "error", clockErr)
	}
	return nil
}

// finishFailedRestore stops the restore attempt before either discarding it
// or allowing disk fallback. Check the create context after stop because a
// terminal notification can win the readiness wait, and stop can take time.
//
// restoreErr is the error that made the restore fail, or nil when the restore
// itself succeeded and only the create context ended. When the create context
// is still live and the stop fails, the result joins restoreErr with the stop
// error so the caller can find both with errors.Is. When the context has
// ended, the result keeps the cancellation and ErrVMMayRun diagnostics.
func finishFailedRestore(ctx context.Context, restoreErr error, stop func() error, discard func()) error {
	stopErr := stop()
	if stopErr != nil {
		stopErr = fmt.Errorf("vzrt: stop the VM of the failed memory-state restore: %w", stopErr)
		if err := ctx.Err(); err != nil {
			return errors.Join(err, fmt.Errorf("%w: %w", ErrVMMayRun, stopErr))
		}
		discard()
		return errors.Join(restoreErr, stopErr)
	}
	if err := ctx.Err(); err != nil {
		discard()
		return err
	}
	return nil
}

// checkRestoreMachineID rejects an empty machine identifier read from a
// snapshot. The native identifier constructors require a nonempty slice and
// can panic on an empty one, so the restore must fail with an ordinary error
// that reaches finishFailedRestore and the disk fallback instead.
func checkRestoreMachineID(id []byte, name string) error {
	if len(id) == 0 {
		return fmt.Errorf("vzrt: snapshot machine identifier %s is empty", name)
	}
	return nil
}
