// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"slices"
	"strings"
	"testing"
)

func TestAPIChildEnvironDropsInheritedOTelVariables(t *testing.T) {
	t.Parallel()
	parent := []string{
		"PATH=/usr/bin",
		"OTEL_RESOURCE_ATTRIBUTES=fixture=%invalid",
		"OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:4318",
		"OTEL_SDK_DISABLED=",
		"NOT_OTEL_X=kept",
		"OTELX=kept",
		"=C:=C:\\",
	}
	got := apiChildEnviron(parent, []string{"ADDR=127.0.0.1:1", "OTEL_RESOURCE_ATTRIBUTES=fixture=owned"})
	want := []string{
		"PATH=/usr/bin",
		"NOT_OTEL_X=kept",
		"OTELX=kept",
		"=C:=C:\\",
		"ADDR=127.0.0.1:1",
		"OTEL_RESOURCE_ATTRIBUTES=fixture=owned",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("apiChildEnviron = %q, want %q", got, want)
	}
	if len(parent) != 7 || parent[1] != "OTEL_RESOURCE_ATTRIBUTES=fixture=%invalid" {
		t.Fatalf("apiChildEnviron changed its parent argument: %q", parent)
	}
}

// TestStartAndRestartAPIIsolateInheritedOTelVariables runs the offline
// restart stand-in as the control plane: the first start, the restart and the
// start after a crash must not see the OTEL_* variables of the test run, and
// the fixture's own settings must reach every launch.
func TestStartAndRestartAPIIsolateInheritedOTelVariables(t *testing.T) { //nolint:paralleltest // Sets the inherited telemetry variables.
	// Not parallel: t.Setenv changes the environment for the whole test process.
	bins := t.TempDir()
	copyRestartStandIn(t, bins, "ownsand-api")

	const sentinel = "ownsand-e2e-otel-test-sentinel"
	for _, tc := range []struct {
		name string
		// fixture holds the fixture's own settings.
		fixture []string
		// want is the effective value of each OTEL_ variable; a name that
		// is not in want must be absent from the child environment.
		want map[string]string
	}{
		{
			name: "no fixture settings",
			want: map[string]string{},
		},
		{
			name:    "explicit fixture settings",
			fixture: []string{"OTEL_RESOURCE_ATTRIBUTES=fixture=owned"},
			want:    map[string]string{"OTEL_RESOURCE_ATTRIBUTES": "fixture=owned"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) { //nolint:paralleltest // Sets the inherited telemetry variables.
			t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "fixture=%invalid")
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
			t.Setenv("OTEL_SDK_DISABLED", "false")
			t.Setenv("METRICS_ADDR", "127.0.0.1:1")
			t.Setenv("OWNSAND_E2E_OTEL_SENTINEL", sentinel)

			s := &stack{t: t, logs: &logSink{}, bins: bins}
			check := func() {
				t.Helper()
				environ := s.api.cmd.Environ()
				lookup := childLookup(environ)
				for _, kv := range environ {
					name, _, _ := strings.Cut(kv, "=")
					if !strings.HasPrefix(name, "OTEL_") {
						continue
					}
					v, _ := lookup(name)
					if wantV, ok := tc.want[name]; !ok || v != wantV {
						t.Errorf("%s: %s=%q reached the child, want %q (present: %t)", s.api.name, name, v, wantV, ok)
					}
				}
				for name, wantV := range tc.want {
					if v, ok := lookup(name); !ok || v != wantV {
						t.Errorf("%s: %s = %q (set: %t), want %q", s.api.name, name, v, ok, wantV)
					}
				}
				if v, ok := lookup("METRICS_ADDR"); !ok || v != "" {
					t.Errorf("%s: METRICS_ADDR = %q (set: %t), want empty", s.api.name, v, ok)
				}
				if v, _ := lookup("OWNSAND_E2E_OTEL_SENTINEL"); v != sentinel {
					t.Errorf("%s: the unrelated parent variable = %q, want %q", s.api.name, v, sentinel)
				}
			}
			env := append([]string{envRestartStandIn + "=serve"}, tc.fixture...)
			s.startAPI(env)
			check()
			s.killAPI(t)
			s.restartAPI(t)
			check()
		})
	}
}
