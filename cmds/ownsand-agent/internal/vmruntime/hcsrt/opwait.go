// SPDX-License-Identifier: FSL-1.1-ALv2

package hcsrt

import (
	"context"
	"time"
)

// opWaitInterval is the length of one wait slice of a cancellation-aware HCS
// operation wait. HcsCancelOperation returns E_NOTIMPL, so the only way to
// stop waiting for an operation is to wait in short slices and check the
// context between them. A canceled wait therefore returns within one slice.
const opWaitInterval = time.Second

// opWaitResult is the outcome of one native wait slice. hr is the HRESULT of
// HcsWaitForOperationResult and doc is the result document that the call
// returned, already converted and freed by the caller of the native API.
type opWaitResult struct {
	doc string
	hr  uint32
}

// opWaiter waits at most timeout for an operation that the HCS accepted and
// returns the outcome of that one wait.
type opWaiter func(timeout time.Duration) opWaitResult

// waitOperationContext waits for one HCS operation in slices of at most
// interval until it finishes, ctx ends or budget has passed since the wait
// started. It checks ctx before each slice and limits each slice by the
// remaining budget and by the deadline of ctx.
//
// A finished operation, successful or not, is returned as its last
// opWaitResult with a nil error, so the caller classifies the HRESULT. When
// ctx ends it returns the context error, and the operation is unconfirmed;
// the caller still closes its handle once. When the budget passes with every
// slice reporting timeoutHR, it returns the last result, which carries the
// timeout HRESULT and any diagnostic document of the HCS.
func waitOperationContext(ctx context.Context, wait opWaiter, now func() time.Time, interval, budget time.Duration, timeoutHR uint32) (opWaitResult, error) {
	end := now().Add(budget)
	for {
		if err := ctx.Err(); err != nil {
			return opWaitResult{}, err
		}
		slice := min(interval, end.Sub(now()))
		if dl, ok := ctx.Deadline(); ok {
			// The context timer can lag behind the clock of the caller, so
			// compare the deadline with now instead of waiting for Err.
			until := dl.Sub(now())
			if until <= 0 {
				return opWaitResult{}, context.DeadlineExceeded
			}
			slice = min(slice, until)
		}
		if slice <= 0 {
			// The budget passed before a slice could start. Run one
			// zero-length wait so the caller still gets the HCS diagnostic of
			// the unfinished operation.
			return wait(0), nil
		}
		res := wait(slice)
		if int32(res.hr) >= 0 || res.hr != timeoutHR {
			return res, nil
		}
		// The slice timed out. Wait again while the budget permits; the
		// context is checked at the top of the loop.
		if !now().Before(end) {
			return res, nil
		}
	}
}
