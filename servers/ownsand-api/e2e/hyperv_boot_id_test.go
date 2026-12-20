// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"strings"
	"testing"
)

func TestParseBootID(t *testing.T) {
	t.Parallel()
	const id = "6f1c2d3e-0a1b-4c5d-8e9f-0123456789ab"
	for _, tc := range []struct {
		name       string
		stdout     string
		stderr     string
		exit       int64
		want       string
		wantErrHas []string
	}{
		{name: "trims the newline", stdout: id + "\n", want: id},
		{name: "nonzero exit", stdout: "", stderr: "cat: no such file", exit: 1, wantErrHas: []string{string(bootPhaseAfterReconnect), "exit 1", "no such file"}},
		{name: "unavailable exit", stdout: id, exit: -1, wantErrHas: []string{string(bootPhaseAfterReconnect), "exit -1"}},
		{name: "empty output", stdout: "", wantErrHas: []string{string(bootPhaseAfterReconnect), "empty output"}},
		{name: "blank output", stdout: " \n", wantErrHas: []string{string(bootPhaseAfterReconnect), "empty output"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseBootID(bootPhaseAfterReconnect, tc.stdout, tc.stderr, tc.exit)
			if len(tc.wantErrHas) == 0 {
				if err != nil || got != tc.want {
					t.Fatalf("parseBootID = %q, %v, want %q", got, err, tc.want)
				}
				return
			}
			if err == nil || got != "" {
				t.Fatalf("parseBootID = %q, %v, want an error", got, err)
			}
			for _, part := range tc.wantErrHas {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q does not contain %q", err, part)
				}
			}
		})
	}
}

func TestParseBootIDNamesTheBeforePhase(t *testing.T) {
	t.Parallel()
	_, err := parseBootID(bootPhaseBeforeRestart, "", "", 2)
	if err == nil || !strings.Contains(err.Error(), string(bootPhaseBeforeRestart)) {
		t.Fatalf("parseBootID error = %v, want it to name %q", err, bootPhaseBeforeRestart)
	}
}

func TestRequireSameBootID(t *testing.T) {
	t.Parallel()
	const a, b = "6f1c2d3e-0a1b-4c5d-8e9f-0123456789ab", "11111111-2222-4333-8444-555555555555"
	if err := requireSameBootID(a, a); err != nil {
		t.Fatalf("equal boot IDs = %v, want nil", err)
	}
	err := requireSameBootID(a, b)
	if err == nil {
		t.Fatal("different boot IDs passed")
	}
	for _, part := range []string{"boot ID changed", a, b, string(bootPhaseBeforeRestart), string(bootPhaseAfterReconnect)} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("error %q does not contain %q", err, part)
		}
	}
}
