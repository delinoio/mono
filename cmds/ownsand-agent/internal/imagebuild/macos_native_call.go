// SPDX-License-Identifier: FSL-1.1-ALv2

package imagebuild

import "context"

// awaitNativeCall runs call, a blocking native Virtualization.framework call
// that takes no context, and returns when it finishes or ctx ends.
//
// A native call cannot be interrupted. When ctx ends first, the call keeps
// running in its goroutine and keeps ownership of everything it uses (for
// example its C strings and completion handler); its result goes to a buffered
// channel, so the goroutine never blocks and ends by itself. The caller gets
// the context error and must not use the native result. When ctx has ended by
// the time the call returns, the context error takes precedence over the
// native result, so a canceled build never goes on to install or publish.
func awaitNativeCall[T any](ctx context.Context, call func() (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}
	done := make(chan result, 1)
	go func() {
		v, err := call()
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		if err := ctx.Err(); err != nil {
			var zero T
			return zero, context.Cause(ctx)
		}
		return r.value, r.err
	case <-ctx.Done():
		var zero T
		return zero, context.Cause(ctx)
	}
}
