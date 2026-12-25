// SPDX-License-Identifier: FSL-1.1-ALv2

package github_test

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// hasLogRecord reports whether one record of a captured JSON log satisfies
// match. A record is a line that holds exactly one JSON object, with optional
// surrounding whitespace. Other lines are ignored, including a line with an
// object followed by trailing text or by a second JSON value. Numbers decode
// as json.Number, so a predicate compares exact values and never a textual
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
		// The first object must be the whole line: a second Decode must find
		// the end of the input, not trailing text or another value.
		if _, err := dec.Token(); !errors.Is(err, io.EOF) {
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
