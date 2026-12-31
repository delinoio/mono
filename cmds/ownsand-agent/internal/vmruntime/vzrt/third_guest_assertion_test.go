// SPDX-License-Identifier: FSL-1.1-ALv2

package vzrt_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/delinoio/mono/cmds/ownsand-agent/internal/sandboxes"
	ownsandv1 "github.com/delinoio/mono/protos/delino/ownsand/v1"
)

const macOSGuestLimitMessage = "two macOS guests are already running"

func isMacOSGuestLimitError(entry *ownsandv1.SandboxStateEntry, err error) bool {
	var commandErr *sandboxes.CommandError
	return entry == nil && errors.As(err, &commandErr) &&
		commandErr.Code == ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED &&
		commandErr.Message == macOSGuestLimitMessage
}

func TestIsMacOSGuestLimitError(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		entry *ownsandv1.SandboxStateEntry
		err   error
		want  bool
	}{
		{name: "guest limit", err: &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: macOSGuestLimitMessage}, want: true},
		{name: "created guest", entry: &ownsandv1.SandboxStateEntry{}, want: false},
		{name: "nil error", want: false},
		{name: "generic error", err: errors.New(macOSGuestLimitMessage), want: false},
		{name: "different code", err: &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_FAILED_PRECONDITION, Message: macOSGuestLimitMessage}, want: false},
		{name: "same code different message", err: &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: "the state directory does not have enough free disk space for the sandbox disk"}, want: false},
		{name: "wrapped command error", err: fmt.Errorf("create macOS guest: %w", &sandboxes.CommandError{Code: ownsandv1.ErrorCode_ERROR_CODE_RESOURCE_EXHAUSTED, Message: macOSGuestLimitMessage}), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMacOSGuestLimitError(tc.entry, tc.err); got != tc.want {
				t.Fatalf("isMacOSGuestLimitError(%v, %v) = %t, want %t", tc.entry, tc.err, got, tc.want)
			}
		})
	}
}
