// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"strings"
	"testing"

	"github.com/delinoio/mono/servers/ownsand-api/internal/config"
)

// childLookup resolves a setting from the effective environment of the
// control plane child. exec.Cmd.Environ keeps the last value of a duplicate
// key, as the child process sees it.
func childLookup(environ []string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		for _, kv := range environ {
			if v, ok := strings.CutPrefix(kv, name+"="); ok {
				return v, true
			}
		}
		return "", false
	}
}

func TestStartAPIIsolatesInheritedDirectDatabaseURL(t *testing.T) { //nolint:paralleltest // Sets the inherited database variables.
	// Not parallel: t.Setenv changes the environment for the whole test process.
	const (
		fixtureURL   = "postgres://fixture.invalid:5432/fixture"
		inheritedURL = "postgres://inherited-request.invalid:6432/inherited"
		directURL    = "postgres://inherited-direct.invalid:5432/inherited"
	)
	bins := t.TempDir()
	copyRestartStandIn(t, bins, "ownsand-api")

	for _, tc := range []struct {
		name            string
		inheritedDirect bool
	}{
		{name: "inherited direct URL", inheritedDirect: true},
		{name: "no inherited direct URL"},
	} {
		t.Run(tc.name, func(t *testing.T) { //nolint:paralleltest // Sets the inherited database variables.
			t.Setenv("DATABASE_URL", inheritedURL)
			if tc.inheritedDirect {
				t.Setenv("DIRECT_DATABASE_URL", directURL)
			} else {
				t.Setenv("DIRECT_DATABASE_URL", "")
			}
			s := &stack{t: t, logs: &logSink{}, bins: bins}
			env := []string{
				envRestartStandIn + "=serve",
				"DATABASE_URL=" + fixtureURL,
				"LOGTO_ISSUER=https://logto.invalid/oidc",
			}
			check := func() {
				cfg, err := config.Load(childLookup(s.api.cmd.Environ()))
				if err != nil {
					t.Fatalf("%s: load configuration: %v", s.api.name, err)
				}
				if cfg.DatabaseURL != fixtureURL {
					t.Errorf("%s: DatabaseURL = %q, want the fixture URL", s.api.name, cfg.DatabaseURL)
				}
				if cfg.DirectDatabaseURL != "" {
					t.Errorf("%s: DirectDatabaseURL = %q, want empty", s.api.name, cfg.DirectDatabaseURL)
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
