// SPDX-License-Identifier: FSL-1.1-ALv2

package api_test

import (
	"strings"
	"testing"
)

// TestFixtureLogPredicates checks that the log predicates of the integration
// fixtures compare the top-level fields of one record and ignore the same
// text in other fields or other records.
func TestFixtureLogPredicates(t *testing.T) {
	t.Parallel()
	const (
		id    = "0197f2c6-7a3e-7c11-8c2b-1d6f4b9a0e55"
		other = "0197f2c6-7a3e-7c11-8c2b-1d6f4b9a0e66"
		sent  = `{"time":"t","level":"WARN","msg":"create_send_failed","sandbox_id":"` + id + `"}`
		fail  = `{"time":"t","level":"WARN","msg":"agent_command_send_failed","sandbox_id":"` + id + `","error":"context deadline exceeded"}`
	)
	lines := func(records ...string) string { return strings.Join(records, "\n") + "\n" }

	events := []struct {
		name string
		logs string
		want bool
	}{
		{"matching record", lines(sent), true},
		{"matching record among others", lines(`{"msg":"other","sandbox_id":"`+id+`"}`, sent), true},
		{"event in another field", lines(`{"msg":"other","sandbox_id":"` + id + `","detail":"create_send_failed"}`), false},
		{"sandbox in another field", lines(`{"msg":"create_send_failed","sandbox_id":"` + other + `","device_id":"` + id + `"}`), false},
		{"event as a prefix of the message", lines(`{"msg":"create_send_failed_again","sandbox_id":"` + id + `"}`), false},
		{"fields spread across records", lines(`{"msg":"create_send_failed","sandbox_id":"`+other+`"}`, `{"msg":"other","sandbox_id":"`+id+`"}`), false},
		{"incomplete record", `{"msg":"create_send_failed","sandbox_id":"` + id, false},
		{"no records", "", false},
	}
	for _, tc := range events {
		if got := logHasEvent(tc.logs, "create_send_failed", id); got != tc.want {
			t.Errorf("logHasEvent %s = %v, want %v", tc.name, got, tc.want)
		}
	}

	failures := []struct {
		name string
		logs string
		want bool
	}{
		{"matching record", lines(fail), true},
		{"matching record among others", lines(sent, fail), true},
		{"pgx timeout form of the deadline", lines(`{"msg":"agent_command_send_failed","sandbox_id":"` + id + `","error":"timeout: context deadline exceeded"}`), true},
		{"different error", lines(`{"msg":"agent_command_send_failed","sandbox_id":"` + id + `","error":"channel closed"}`), false},
		{"deadline in another field", lines(`{"msg":"agent_command_send_failed","sandbox_id":"` + id + `","error":"channel closed","detail":"context deadline exceeded"}`), false},
		{"wrapped deadline error", lines(`{"msg":"agent_command_send_failed","sandbox_id":"` + id + `","error":"send: context deadline exceeded"}`), false},
		{"another sandbox", lines(`{"msg":"agent_command_send_failed","sandbox_id":"` + other + `","error":"context deadline exceeded","device_id":"` + id + `"}`), false},
		{"another event", lines(`{"msg":"create_send_failed","sandbox_id":"` + id + `","error":"context deadline exceeded"}`), false},
		{"fields spread across records", lines(`{"msg":"agent_command_send_failed","sandbox_id":"`+id+`","error":"channel closed"}`, `{"msg":"other","sandbox_id":"`+id+`","error":"context deadline exceeded"}`), false},
		{"no records", "", false},
	}
	for _, tc := range failures {
		if got := logHasSendFailure(tc.logs, id); got != tc.want {
			t.Errorf("logHasSendFailure %s = %v, want %v", tc.name, got, tc.want)
		}
	}
}
