// SPDX-License-Identifier: FSL-1.1-ALv2

package telemetry

import (
	"log"
	"log/slog"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel"
)

// sdkErrors is the process-wide OpenTelemetry error handler of this package.
//
// Workaround for the SDK error handler: the first otel.SetErrorHandler call
// of a process makes the handler its default object forwards to, and that
// delegate can never change again (go.opentelemetry.io/otel v1.47.0,
// internal/errorhandler). Installing a new handler that captures the Stdout
// writer of one New call would therefore keep that writer reachable for the
// life of the process, even when New fails or a test restores the handler it
// saw before. Install this one forwarding handler instead and change only its
// target. Remove this workaround when the SDK lets the delegate be replaced
// or reset.
var sdkErrors = &errorRoute{}

// errorRoute is an otel.ErrorHandler that writes failure diagnostics to the
// target logger and, while no target is set, to the handler that was installed
// before it.
type errorRoute struct {
	// mu serializes use. Handle reads the atomic fields only.
	mu       sync.Mutex
	target   atomic.Pointer[slog.Logger]
	fallback atomic.Pointer[otel.ErrorHandler]
}

// forwardedError marks an error that the route has passed to the handler it
// replaced. When that handler is the SDK default object, the SDK forwards the
// error straight back to the route, because the route is its delegate. The
// marker stops that loop. Unwrap keeps errors.Is and errors.As working for a
// custom handler that receives the marked error.
type forwardedError struct{ err error }

func (e *forwardedError) Error() string { return e.err.Error() }
func (e *forwardedError) Unwrap() error { return e.err }

// Handle implements otel.ErrorHandler.
func (r *errorRoute) Handle(err error) {
	if forwarded, ok := err.(*forwardedError); ok {
		// The SDK default object delegated back to the route. Do what the
		// default object does when it has no delegate.
		log.Print(forwarded.err)
		return
	}
	if logger := r.target.Load(); logger != nil {
		logFailure(logger, "telemetry_export_failed", err)
		return
	}
	if next := r.fallback.Load(); next != nil {
		(*next).Handle(&forwardedError{err: err})
		return
	}
	log.Print(err)
}

// use routes the SDK failure diagnostics to logger and returns a function that
// undoes it. The undo function restores the previous target, and the previous
// global handler when use replaced it, unless another call to use or
// otel.SetErrorHandler has changed them since. Call it when New fails.
func (r *errorRoute) use(logger *slog.Logger) (undo func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var replaced otel.ErrorHandler
	if current := otel.GetErrorHandler(); current != otel.ErrorHandler(r) {
		replaced = current
		r.fallback.Store(&current)
		otel.SetErrorHandler(r)
	}
	previousTarget := r.target.Swap(logger)
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.target.CompareAndSwap(logger, previousTarget)
		if replaced != nil && otel.GetErrorHandler() == otel.ErrorHandler(r) {
			otel.SetErrorHandler(replaced)
		}
	}
}
