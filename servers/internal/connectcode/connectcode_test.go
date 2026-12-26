// SPDX-License-Identifier: FSL-1.1-ALv2

package connectcode

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect"
)

func TestName(t *testing.T) {
	t.Parallel()
	wrapped := func(err error) error { return fmt.Errorf("relay: %w", err) }
	for _, test := range []struct {
		name string
		err  error
		want string
	}{
		{"success", nil, "ok"},
		{"bare canceled", context.Canceled, "canceled"},
		{"bare deadline", context.DeadlineExceeded, "deadline_exceeded"},
		{"wrapped canceled", wrapped(context.Canceled), "canceled"},
		{"wrapped deadline", wrapped(context.DeadlineExceeded), "deadline_exceeded"},
		{"plain error", errors.New("boom"), "unknown"},
		{"explicit code", connect.NewError(connect.CodeNotFound, errors.New("missing")), "not_found"},
		{"canceled wrapping deadline", connect.NewError(connect.CodeCanceled, context.DeadlineExceeded), "canceled"},
		{"deadline wrapping canceled", connect.NewError(connect.CodeDeadlineExceeded, context.Canceled), "deadline_exceeded"},
		{"unknown wrapping canceled", connect.NewError(connect.CodeUnknown, context.Canceled), "unknown"},
		{"unavailable wrapping deadline", connect.NewError(connect.CodeUnavailable, wrapped(context.DeadlineExceeded)), "unavailable"},
		{"unavailable wrapping canceled", connect.NewError(connect.CodeUnavailable, wrapped(context.Canceled)), "unavailable"},
		{"explicit code under a wrapper", wrapped(connect.NewError(connect.CodeInternal, context.Canceled)), "internal"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := Name(test.err); got != test.want {
				t.Fatalf("Name(%v) = %q, want %q", test.err, got, test.want)
			}
		})
	}
}
