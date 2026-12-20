// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import "context"

// awaitPendingConnect waits for a native connect operation that the caller
// already started and aborts it when ctx ends.
//
// wait blocks until the operation completed, successfully or not, and returns
// its result. abort asks the system to cancel the pending operation; the
// canceled operation must then complete, so that wait returns. abort may run
// at any point after awaitPendingConnect started and may find the operation
// already completed, which it must tolerate.
//
// awaitPendingConnect never returns before the operation completed and abort
// has returned: after it returns, nothing uses the native handles of the
// operation, and the caller can close them. A connect that completed
// successfully while ctx ended is reported as the ctx error, so that the
// caller closes the connected socket instead of using it.
func awaitPendingConnect(ctx context.Context, abort func(), wait func() error) error {
	abortDone := make(chan struct{})
	// AfterFunc runs abort at once when ctx has already ended, so a
	// cancellation between the start of the operation and this call is not
	// lost.
	stop := context.AfterFunc(ctx, func() {
		defer close(abortDone)
		abort()
	})
	err := wait()
	if !stop() {
		<-abortDone
	}
	if err != nil {
		return err
	}
	return ctx.Err()
}
