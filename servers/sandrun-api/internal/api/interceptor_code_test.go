// SPDX-License-Identifier: FSL-1.1-ALv2

package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/delinoio/mono/servers/sandrun-api/internal/config"
)

// codeTestCases are shared by the classifier test and the interceptor test.
var codeTestCases = []struct {
	name string
	err  error
	want string
}{
	{name: "success", err: nil, want: "ok"},
	{name: "bare canceled", err: context.Canceled, want: "canceled"},
	{name: "bare deadline", err: context.DeadlineExceeded, want: "deadline_exceeded"},
	{name: "wrapped canceled", err: fmt.Errorf("lookup: %w", context.Canceled), want: "canceled"},
	{name: "wrapped deadline", err: fmt.Errorf("lookup: %w", context.DeadlineExceeded), want: "deadline_exceeded"},
	{name: "plain error", err: errors.New("boom"), want: "unknown"},
	{name: "explicit code", err: connect.NewError(connect.CodeNotFound, errors.New("missing")), want: "not_found"},
	{
		name: "unavailable wrapping deadline",
		err:  connect.NewError(connect.CodeUnavailable, fmt.Errorf("relay: %w", context.DeadlineExceeded)),
		want: "unavailable",
	},
	{
		name: "unavailable wrapping canceled",
		err:  connect.NewError(connect.CodeUnavailable, fmt.Errorf("relay: %w", context.Canceled)),
		want: "unavailable",
	},
	{
		name: "explicit code under a wrapper",
		err:  fmt.Errorf("outer: %w", connect.NewError(connect.CodeInternal, context.Canceled)),
		want: "internal",
	},
}

func TestCodeStringKeepsExplicitConnectCodes(t *testing.T) {
	t.Parallel()
	for _, test := range codeTestCases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := codeString(test.err); got != test.want {
				t.Fatalf("codeString(%v) = %q, want %q", test.err, got, test.want)
			}
		})
	}
}

// TestRPCLogCodeMatchesReturnedStatus checks that the rpc log record reports
// the code that the interceptor chain returns to the client.
func TestRPCLogCodeMatchesReturnedStatus(t *testing.T) {
	t.Parallel()
	for _, test := range codeTestCases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			l := &logInterceptor{
				logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
				now:         time.Now,
				addressMode: config.ClientAddressDirect,
			}
			next := func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) { return nil, test.err }
			_, err := l.WrapUnary(next)(t.Context(), connect.NewRequest(&struct{}{}))
			if !errors.Is(err, test.err) && err != test.err {
				t.Fatalf("interceptor changed the error: %v, want %v", err, test.err)
			}
			var record struct {
				Msg  string `json:"msg"`
				Code string `json:"code"`
			}
			if jsonErr := json.Unmarshal(logs.Bytes(), &record); jsonErr != nil {
				t.Fatalf("log record %q: %v", logs.String(), jsonErr)
			}
			if record.Msg != "rpc" || record.Code != test.want {
				t.Fatalf("log record = %+v, want rpc with code %q", record, test.want)
			}
			if test.want != "ok" && test.want != "unknown" && test.want != "canceled" && test.want != "deadline_exceeded" {
				if got := connect.CodeOf(err).String(); got != test.want {
					t.Fatalf("returned status = %q, want %q", got, test.want)
				}
			}
		})
	}
}
