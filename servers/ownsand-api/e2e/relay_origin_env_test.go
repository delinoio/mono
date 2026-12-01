// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"slices"
	"testing"
)

func TestStartAPIIsolatesInheritedRelayOrigin(t *testing.T) { //nolint:paralleltest // Sets the inherited relay origin.
	// Not parallel: t.Setenv changes the environment for the whole test process.
	t.Setenv("RELAY_ORIGIN", "https://inherited.invalid")
	bins := t.TempDir()
	copyRestartStandIn(t, bins, "ownsand-api")

	for _, tc := range []struct {
		name   string
		origin string
	}{
		{name: "default"},
		{name: "override", origin: "http://127.0.0.1:41002"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &stack{t: t, logs: &logSink{}, bins: bins}
			env := []string{envRestartStandIn + "=serve"}
			want := "RELAY_ORIGIN=" + tc.origin
			if tc.origin != "" {
				env = append(env, want)
			}
			check := func() {
				if !slices.Contains(s.api.cmd.Environ(), want) {
					t.Errorf("%s: expected child setting %q", s.api.name, want)
				}
			}
			s.startAPI(env)
			check()
			s.killAPI(t)
			s.restartAPI(t)
			check()
		})
	}
}
