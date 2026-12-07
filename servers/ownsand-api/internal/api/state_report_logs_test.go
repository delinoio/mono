// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseStateReportLogs(t *testing.T) {
	t.Parallel()
	const device = "dev-1"
	logs := strings.Join([]string{
		`not json agent_state_report`,
		`{"level":"INFO","msg":"agent_state_report","device_id":"dev-1","recovered_copies":2}`,
		// The event name appears in another field or message only.
		`{"level":"INFO","msg":"other_event","event":"agent_state_report","device_id":"dev-1","recovered_copies":9}`,
		`{"level":"INFO","msg":"agent_state_report_failed","device_id":"dev-1","recovered_copies":8}`,
		`{"level":"INFO","msg":"other_event","device_id":"dev-1","note":"agent_state_report","recovered_copies":7}`,
		// Another device's report is skipped, even without recovered_copies.
		`{"level":"INFO","msg":"agent_state_report","device_id":"dev-2"}`,
		`{"level":"INFO","msg":"agent_state_report","device_id":"dev-1","recovered_copies":0}`,
		``,
	}, "\n")
	got, err := parseStateReportLogs(logs, device)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int{2, 0}; !reflect.DeepEqual(got, want) {
		t.Fatalf("parseStateReportLogs = %v, want %v", got, want)
	}
}

func TestParseStateReportLogsRequiresRecoveredCopies(t *testing.T) {
	t.Parallel()
	_, err := parseStateReportLogs(`{"msg":"agent_state_report","device_id":"dev-1"}`, "dev-1")
	if err == nil || !strings.Contains(err.Error(), "without recovered_copies") {
		t.Fatalf("err = %v, want missing recovered_copies error", err)
	}
}
