// SPDX-License-Identifier: FSL-1.1-ALv2

package e2e

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// lastEnvValue returns the value that a child process sees for name, with
// the same last-value-wins rule as os/exec.
func lastEnvValue(env []string, name string) (string, bool) {
	value, found := "", false
	for _, entry := range env {
		if v, ok := strings.CutPrefix(entry, name+"="); ok {
			value, found = v, true
		}
	}
	return value, found
}

func TestAgentBaseEnvIsolatesInheritedReleaseKeys(t *testing.T) { //nolint:paralleltest // Sets the inherited release public keys.
	// Not parallel: t.Setenv changes the environment for the whole test process.
	t.Setenv("OWNSAND_AGENT_RELEASE_PUBLIC_KEYS", "not-a-key")

	const stateDir = "/state/agent-0"
	const apiURL = "http://127.0.0.1:41000"
	for _, tc := range []struct {
		name       string
		runtimeEnv []string
		wantKeys   string
	}{
		{name: "default runtime", runtimeEnv: []string{"OWNSAND_AGENT_RUNTIME=process"}},
		{name: "no runtime"},
		{name: "fixture supplied", runtimeEnv: []string{"OWNSAND_AGENT_RELEASE_PUBLIC_KEYS=fixture-key"}, wantKeys: "fixture-key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := agentBaseEnv(stateDir, apiURL, tc.runtimeEnv)
			// The enroll, run and restart commands all start from the
			// inherited environment plus these overrides.
			cmd := exec.Command("true")
			cmd.Env = append(cmd.Environ(), env...)
			got, found := lastEnvValue(cmd.Environ(), "OWNSAND_AGENT_RELEASE_PUBLIC_KEYS")
			if !found || got != tc.wantKeys {
				t.Errorf("child OWNSAND_AGENT_RELEASE_PUBLIC_KEYS = %q (set %t), want %q", got, found, tc.wantKeys)
			}
			for _, want := range []string{
				"OWNSAND_AGENT_STATE_DIR=" + stateDir,
				"OWNSAND_AGENT_API_URL=" + apiURL,
			} {
				if !slices.Contains(env, want) {
					t.Errorf("agent environment %v lacks %q", env, want)
				}
			}
			if got, _ := lastEnvValue(env, "OWNSAND_AGENT_API_URL"); got != apiURL {
				t.Errorf("last OWNSAND_AGENT_API_URL = %q, want %q", got, apiURL)
			}
		})
	}
}
