// SPDX-License-Identifier: FSL-1.1-ALv2

// Package connectcode classifies the error of an RPC into the Connect code
// that logs and metrics record.
package connectcode

import (
	"context"
	"errors"

	"connectrpc.com/connect"
)

// Of returns the Connect code of a failed call. An explicit *connect.Error,
// including one that wraps a context error or one that carries the unknown
// code, decides the code first because it is the status that the peer
// receives. A call that ends because its caller went away returns the bare
// context error, which connect.CodeOf reports as unknown, so the context
// errors map to canceled and deadline_exceeded only after that check.
func Of(err error) connect.Code {
	var connectErr *connect.Error
	switch {
	case errors.As(err, &connectErr):
		return connectErr.Code()
	case errors.Is(err, context.Canceled):
		return connect.CodeCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return connect.CodeDeadlineExceeded
	}
	return connect.CodeUnknown
}

// Name returns the log and metric value of a call result: "ok" for nil,
// otherwise the name of the code that Of returns.
func Name(err error) string {
	if err == nil {
		return "ok"
	}
	return Of(err).String()
}
