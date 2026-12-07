// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// hasLogRecord reports whether one record of a captured JSON log satisfies
// match. Lines that are not JSON objects are ignored. Numbers decode as
// json.Number, so a predicate compares exact values and never a textual
// prefix of a longer number.
func hasLogRecord(logs string, match func(record map[string]any) bool) bool {
	for line := range strings.Lines(logs) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		var record map[string]any
		if dec.Decode(&record) != nil {
			continue
		}
		if match(record) {
			return true
		}
	}
	return false
}

// logRecordHas reports whether record holds the string value at key.
func logRecordHas(record map[string]any, key, want string) bool {
	got, ok := record[key].(string)
	return ok && got == want
}

// logRecordHasInt reports whether record holds the integer value at key.
func logRecordHasInt(record map[string]any, key string, want int64) bool {
	got, ok := record[key].(json.Number)
	if !ok {
		return false
	}
	n, err := got.Int64()
	return err == nil && n == want
}

// hasDeliveryLog reports whether one github_webhook_delivery record carries
// both the job ID and the delivery ID.
func hasDeliveryLog(logs string, jobID int64, deliveryID string) bool {
	return hasLogRecord(logs, func(r map[string]any) bool {
		return logRecordHas(r, "msg", "github_webhook_delivery") &&
			logRecordHasInt(r, "github_job_id", jobID) && logRecordHas(r, "delivery_id", deliveryID)
	})
}

// hasRemovalRefusedLog reports whether one github_runner_removal_refused
// record names the runner.
func hasRemovalRefusedLog(logs, runnerID string) bool {
	return hasLogRecord(logs, func(r map[string]any) bool {
		return logRecordHas(r, "msg", "github_runner_removal_refused") && logRecordHas(r, "runner_id", runnerID)
	})
}

func TestDeliveryLogMatchesOneRecord(t *testing.T) {
	t.Parallel()
	const exact = `{"msg":"github_webhook_delivery","github_job_id":9001,"delivery_id":"expected"}`
	for _, tc := range []struct {
		name string
		logs string
		want bool
	}{
		{"empty log", "", false},
		{"job prefix and unrelated delivery", `{"msg":"github_webhook_delivery","github_job_id":90010,"delivery_id":"other"}` + "\n" +
			`{"msg":"github_webhook_delivery","github_job_id":42,"delivery_id":"expected"}` + "\n", false},
		{"job prefix with the expected delivery", `{"msg":"github_webhook_delivery","github_job_id":90010,"delivery_id":"expected"}` + "\n", false},
		{"exact pair under another event", `{"msg":"different_event","github_job_id":9001,"delivery_id":"expected"}` + "\n", false},
		{"job ID as a string", `{"msg":"github_webhook_delivery","github_job_id":"9001","delivery_id":"expected"}` + "\n", false},
		{"delivery ID prefix", `{"msg":"github_webhook_delivery","github_job_id":9001,"delivery_id":"expected-2"}` + "\n", false},
		{"exact record", exact + "\n", true},
		{"exact record among unrelated and non-JSON lines", "not json\n" +
			`{"msg":"github_webhook_delivery","github_job_id":90010,"delivery_id":"other"}` + "\n" + exact + "\n" + "{broken", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := hasDeliveryLog(tc.logs, 9001, "expected"); got != tc.want {
				t.Fatalf("hasDeliveryLog = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRemovalRefusedLogMatchesTargetRunner(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		logs string
		want bool
	}{
		{"empty log", "", false},
		{"refusal text under another event", `{"msg":"different_event","runner_id":"fixture-runner","error":"github_runner_removal_refused"}` + "\n", false},
		{"refusal for another runner", `{"msg":"github_runner_removal_refused","runner_id":"other-runner"}` + "\n", false},
		{"runner ID prefix", `{"msg":"github_runner_removal_refused","runner_id":"fixture-runner-2"}` + "\n", false},
		{"both synthetic records", `{"msg":"different_event","runner_id":"fixture-runner","error":"github_runner_removal_refused"}` + "\n" +
			`{"msg":"github_runner_removal_refused","runner_id":"other-runner"}` + "\n", false},
		{"refusal for the target runner", `{"msg":"github_runner_removal_refused","runner_id":"fixture-runner"}` + "\n", true},
		{"refusal for the target runner after unrelated records", `{"msg":"github_runner_removal_refused","runner_id":"other-runner"}` + "\n" +
			`{"msg":"github_runner_removal_refused","runner_id":"fixture-runner"}` + "\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := hasRemovalRefusedLog(tc.logs, "fixture-runner"); got != tc.want {
				t.Fatalf("hasRemovalRefusedLog = %v, want %v", got, tc.want)
			}
		})
	}
}
