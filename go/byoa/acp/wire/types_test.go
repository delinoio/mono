// SPDX-License-Identifier: Apache-2.0

package wire

import (
	"encoding/json"
	"testing"
)

func TestPermissionOutcomeJSON(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		outcome PermissionOutcome
		want    string
	}{
		{"selected empty ID", PermissionOutcome{Outcome: OutcomeSelected}, `{"outcome":"selected","optionId":""}`},
		{"selected non-empty ID", PermissionOutcome{Outcome: OutcomeSelected, OptionID: "allow-once"}, `{"outcome":"selected","optionId":"allow-once"}`},
		{"cancelled", PermissionOutcome{Outcome: OutcomeCancelled}, `{"outcome":"cancelled"}`},
		{"cancelled with ID", PermissionOutcome{Outcome: OutcomeCancelled, OptionID: "allow-once"}, `{"outcome":"cancelled"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.outcome)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Fatalf("marshal = %s, want %s", got, tt.want)
			}
		})
	}
}
