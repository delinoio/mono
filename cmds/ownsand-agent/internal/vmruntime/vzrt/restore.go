// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

// errRestoreVMExited reports a VM exit confirmed after the memory-restore
// clock update. The create stops the VM and boots the snapshot disk cold
// while its context stays active.
var errRestoreVMExited = errors.New("vzrt: the VM stopped during the memory-state restore clock update")

// syncRestoreClock returns the create context error when it ends during the
// clock RPC. A clock failure alone does not invalidate a memory restore. The
// call's own timeout is a clock failure also when setClock then succeeds.
func syncRestoreClock(ctx context.Context, logger *slog.Logger, sandboxID string, setClock func(context.Context, time.Time) error) error {
	clockCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	clockErr := setClock(clockCtx, time.Now())
	// Read the deadline outcome before cancel, so that it shows whether the
	// timeout ended before setClock returned.
	if deadlineErr := clockCtx.Err(); clockErr == nil && errors.Is(deadlineErr, context.DeadlineExceeded) {
		clockErr = deadlineErr
	}
	cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if clockErr != nil {
		logger.Warn("set guest clock after memory restore failed", "sandbox_id", sandboxID, "error", clockErr)
	}
	return nil
}

// finishRestoreClock adds a VM exit confirmed after the restore clock update
// to the restore result. syncRestoreClock returns nil also when only the clock
// update failed on a live VM, so the exit recheck here keeps an exited VM
// from publishing memory-state success. A restore error that already ended
// the restore stays the result.
func finishRestoreClock(restoreErr error, exited <-chan struct{}) error {
	if restoreErr != nil {
		return restoreErr
	}
	select {
	case <-exited:
		return errRestoreVMExited
	default:
		return nil
	}
}

// finishFailedRestore stops the restore attempt before either discarding it
// or allowing disk fallback. Check the create context after stop because a
// terminal notification can win the readiness wait, and stop can take time.
//
// restoreErr is the error that made the restore fail, or nil when the restore
// itself succeeded and only the create context ended. The stop gets one
// window. When it is unconfirmed, the VM may still run and use the disk, so
// the result never discards the VM and never allows disk fallback: it joins
// restoreErr, the stop error, ErrVMMayRun and, when the create context ended
// (also during the stop), the context error. The caller keeps the tracked VM
// handle, watcher and files, so Running, Close and the next agent start
// retry the stop. A confirmed stop discards the VM when the context ended and
// returns nil otherwise, so the caller boots cold.
func finishFailedRestore(ctx context.Context, restoreErr error, stop func() error, discard func()) error {
	stopErr := stop()
	if stopErr != nil {
		stopErr = fmt.Errorf("vzrt: stop the VM of the failed memory-state restore: %w", stopErr)
		return errors.Join(restoreErr, ctx.Err(), fmt.Errorf("%w: %w", ErrVMMayRun, stopErr))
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
