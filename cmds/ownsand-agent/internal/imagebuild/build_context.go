// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import (
	"context"
	"time"

	"connectrpc.com/connect"
)

// buildDeadlineSkew bounds how far a build deadline may still be in the
// future when a call that carried it already reports a deadline error.
//
// A Connect client sends the time that is left on its context to the guest
// as a whole number of milliseconds, and the guest ends the call when that
// time has passed on its own clock. The guest can therefore answer
// deadline_exceeded up to a millisecond before the timer of the build context
// fires. The bound only has to cover that rounding and scheduling delays; a
// deadline that is further away than this cannot have caused the error.
const buildDeadlineSkew = time.Second

// endedBuildContextError returns the error of the build context ctx when the
// build ended, so that a caller reports an interrupted build and not the
// failure of the call that the end of the build caused. err is the error
// that the call returned.
//
// ctx.Err() alone is not enough: when the guest reports deadline_exceeded for
// the deadline of ctx before the timer of ctx has fired, ctx.Err() is still
// nil (see buildDeadlineSkew). In that case, and only when the deadline of ctx
// is at most buildDeadlineSkew away, this waits for ctx to end, which takes
// at most buildDeadlineSkew. It returns nil when the build has not ended and
// err has another cause, for example the per-command timeout.
func endedBuildContextError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err == nil || connect.CodeOf(err) != connect.CodeDeadlineExceeded {
		return nil
	}
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > buildDeadlineSkew {
		return nil
	}
	<-ctx.Done()
	return ctx.Err()
}
