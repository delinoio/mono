// SPDX-License-Identifier: FSL-1.1-ALv2

package accountstest

import (
	"errors"
	"math"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	accountsv1 "github.com/delinoio/mono/protos/delino/accounts/v1"
)

// The messages are those of docs/protos-delino-accounts-api-contract.md, which
// accounts-api returns.
func TestReportUsageWindowStartMessages(t *testing.T) {
	t.Parallel()
	const (
		missing = "reports[1]: window_start is required"
		invalid = "reports[1]: window_start must be a valid timestamp"
	)
	now := time.Date(2026, time.March, 31, 23, 30, 0, 0, time.UTC)
	f := New(t, func() time.Time { return now })
	client := f.Client()
	valid := &accountsv1.UsageReport{
		Service: accountsv1.ServiceId_SERVICE_ID_OWNSAND, OrganizationId: "org-1",
		Meter: accountsv1.Meter_METER_OWNSAND_CLASS_A_RPC, WindowStart: timestamppb.New(now.Add(-time.Hour)),
	}
	for name, tc := range map[string]struct {
		window *timestamppb.Timestamp
		want   string
	}{
		"nil":                   {nil, missing},
		"year 0":                {timestamppb.New(time.Date(0, time.December, 31, 0, 0, 0, 0, time.UTC)), invalid},
		"seconds below minimum": {&timestamppb.Timestamp{Seconds: -62135596801}, invalid},
		"seconds above maximum": {&timestamppb.Timestamp{Seconds: 253402300800}, invalid},
		"minimum int64 seconds": {&timestamppb.Timestamp{Seconds: math.MinInt64}, invalid},
		"negative nanos":        {&timestamppb.Timestamp{Seconds: valid.WindowStart.Seconds, Nanos: -1}, invalid},
		"nanos above maximum":   {&timestamppb.Timestamp{Seconds: valid.WindowStart.Seconds, Nanos: 1_000_000_000}, invalid},
		"unaligned": {
			&timestamppb.Timestamp{Seconds: valid.WindowStart.Seconds + 1},
			"reports[1]: window_start must be aligned to 5 minutes",
		},
		"future window": {
			timestamppb.New(now),
			"reports[1]: the window must not end more than 1 minute after the server time",
		},
	} {
		t.Run(name, func(t *testing.T) {
			bad := proto.CloneOf(valid)
			bad.WindowStart = tc.window
			_, err := client.ReportUsage(t.Context(), connect.NewRequest(&accountsv1.ReportUsageRequest{
				Reports: []*accountsv1.UsageReport{valid, bad, {}},
			}))
			var connectErr *connect.Error
			if !errors.As(err, &connectErr) || connectErr.Code() != connect.CodeInvalidArgument || connectErr.Message() != tc.want {
				t.Fatalf("ReportUsage error = %v, want invalid_argument: %s", err, tc.want)
			}
		})
	}
}
